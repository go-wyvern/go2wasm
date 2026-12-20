package runtime

// Only profiled heaps need space to remember the sample until sweep.
// The footer points outside the heap and never keeps the object alive.
func profileFooter() uint32 {
	if load(profileBase) != 0 {
		return 4
	}
	return 0
}

// Sample a size class with probability 1-exp(-size/rate). Repeated
// squaring approximates exp without linking the math package into alloc.
// A fixed seed makes profiles reproducible within a module.
func profileSample(size, rate uint32) bool {
	if rate == 0 || int32(rate) < 0 {
		return false
	}
	if rate == 1 || uint64(size) >= uint64(rate)*20 {
		return true
	}
	x := load(profileSeed)
	if x == 0 {
		x = 0x7a0b5c31
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	store(profileSeed, x)
	q := 1 + float64(size)/(float64(rate)*65536)
	for i := 0; i < 16; i++ {
		q *= q
	}
	return float64(x)*q >= 4294967296
}

func sampleAlloc(footer, size uint32) {
	// Use the minimum block size for tiny objects. Larger samples
	// record the requested size independently of allocator overhead.
	if size < heapMinBlock {
		size = heapMinBlock
	}
	if !profileSample(size, load(profileRate)) {
		return
	}
	top := load(traceHead)
	hash := size
	for f, i := top, 0; f != 0 && i < 32; i++ {
		hash = hash*16777619 ^ load(f+4)
		f = load(f)
	}
	// Keep one record per distinct size and stack. Avoid any allocation
	// or recursion inside the allocator. Skip new sites on saturation.
	for probe := uint32(0); probe < profileSlots; probe++ {
		slot := load(profileBase) + ((hash+probe)&(profileSlots-1))*profileStride
		key := load(slot + 160)
		if key != 0 && key != size {
			continue
		}
		f := top
		match := true
		for i := uint32(0); i < 32; i++ {
			pc := uint32(0)
			if f != 0 {
				pc = load(f+4) + 1
				f = load(f)
			}
			entry := slot + 32 + 4*i
			if key == 0 {
				store(entry, pc)
			} else if load(entry) != pc {
				match = false
				break
			}
			if pc == 0 {
				break
			}
		}
		if match {
			store(slot+160, size)
			addCounter(slot, size)
			addCounter(slot+16, 1)
			store(footer, slot)
			return
		}
	}
}

func sampleFree(footer uint32) {
	if slot := load(footer); slot != 0 {
		addCounter(slot+8, load(slot+160))
		addCounter(slot+24, 1)
	}
}
