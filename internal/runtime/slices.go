package runtime

// Runtime helpers are compiled with scalar operands. User code keeps input
// pointers rooted for the entire call. Never hold a new, unrooted allocation
// across a second allocation in these helpers.
func shadowEnd() uint32 { return load(heapBase) - load(shadowCapacity) + load(shadowLimit) }

func enterFrame(size uint32) uint32 {
	base := load(heapShadow)
	limit := shadowEnd()
	if base > limit || size > limit-base {
		trap()
	}
	zero(base, size)
	store(heapShadow, base+size)
	return base
}

func nonnull(p uint32) uint32 {
	if p == 0 {
		trap()
	}
	return p
}

func index(base, length, i, stride uint32) uint32 {
	if i >= length {
		store(fault, faultBounds)
		return 0
	}
	return base + i*stride
}

func snapshot(p, size uint32) uint32 {
	dst := alloc(size)
	move(dst, p, size)
	return dst
}

// A slice value in memory is three wasm32 words. A nil slice may use
// address zero, whose first three words are reserved and always zero.
func header(p, base, length, capacity uint32) uint32 {
	store(p, base)
	store(p+4, length)
	store(p+8, capacity)
	return p
}

func makeSlice(length, capacity, stride uint32) uint32 {
	limit := uint32(0x7fffffff)
	if stride != 0 {
		limit = (heapMax - heapHeader - 16) / stride
	}
	if length > limit {
		store(fault, faultMakeSlice)
		return 0
	}
	if length > capacity || capacity > limit {
		store(fault, faultMakeSliceCap)
		return 0
	}
	// Allocate the header and storage together. Keep the data 8-byte aligned
	// and return an interior pointer even for make([]T, 0).
	size := capacity * stride
	if size == 0 {
		size = 8
	}
	p := alloc(16 + size)
	return header(p, p+16, length, capacity)
}

func subSlice(base, capacity, lo, hi, max, stride uint32) uint32 {
	if lo > hi || hi > max || max > capacity {
		store(fault, faultSlice)
		return 0
	}
	if base == 0 {
		return 0
	}
	if lo != max {
		base += lo * stride
	}
	return header(alloc(12), base, hi-lo, max-lo)
}

func asArray(s, length uint32) uint32 {
	if load(s+4) < length {
		store(fault, faultSlice)
		return 0
	}
	return load(s)
}

func copySlice(dst, src, stride uint32) uint32 {
	n := load(dst + 4)
	if load(src+4) < n {
		n = load(src + 4)
	}
	move(load(dst), load(src), n*stride)
	return n
}

func clearSlice(dst, stride uint32) {
	zero(load(dst), load(dst+4)*stride)
}

func appendSlice(dst, src, stride uint32) uint32 {
	n := load(dst + 4)
	add := load(src + 4)
	if add == 0 {
		return dst
	}
	if n+add > 0x7fffffff {
		store(fault, faultMakeSlice)
		return 0
	}
	capacity := load(dst + 8)
	var out uint32
	if n+add <= capacity {
		out = header(alloc(12), load(dst), n+add, capacity)
	} else {
		capacity *= 2
		if capacity < n+add || capacity > 0x7fffffff {
			capacity = n + add
		}
		out = makeSlice(n+add, capacity, stride)
		if out == 0 {
			return 0
		}
		move(load(out), load(dst), n*stride)
	}
	// memory.copy preserves Go's overlapping append semantics.
	move(load(out)+n*stride, load(src), add*stride)
	return out
}
