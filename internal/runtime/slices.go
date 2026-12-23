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
	// Multiplying two uint32 values and adding a uint32 fits in 64 bits.
	at := uint64(base) + uint64(i)*uint64(stride)
	if i >= length || at > heapMax {
		store(fault, faultBounds)
		return 0
	}
	return uint32(at)
}

func snapshot(p, size uint32) uint32 {
	dst := alloc(size)
	// Inline the immutable interface, string and slice headers.
	if size == 8 || size == 16 || size == 24 {
		store64(dst, load64(p))
		if size >= 16 {
			store64(dst+8, load64(p+8))
		}
		if size == 24 {
			store64(dst+16, load64(p+16))
		}
	} else {
		move(dst, p, size)
	}
	return dst
}

// A slice value in memory is three wasm32 words. A nil slice may use
// address zero, whose first three words are reserved and always zero.
func header(p, base, length, capacity uint32) uint32 {
	store(p, base)
	store(p+valueLenOffset, length)
	store(p+valueCapOffset, capacity)
	return p
}

func makeSlice(length, capacity, stride uint32) uint32 {
	limit := uint32(0x7fffffff)
	if stride != 0 {
		limit = (heapMax - heapHeader - valueSliceData) / stride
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
	// An element smaller than a Wasm pointer cannot hold a Go reference.
	// The header points only into this same block. In particular, scanning
	// arbitrary file bytes as addresses can retain unrelated allocations.
	var p uint32
	if stride < 4 {
		p = allocRaw(valueSliceData + size)
	} else {
		p = alloc(valueSliceData + size)
	}
	return header(p, p+valueSliceData, length, capacity)
}

func subSlice(base, capacity, lo, hi, max, stride uint32) uint32 {
	return subSliceInto(base, capacity, lo, hi, max, stride, 0)
}

// A caller with a confined result can supply a zeroed shadow-frame header.
// The backing storage still follows the ordinary heap and aliasing rules.
func subSliceInto(base, capacity, lo, hi, max, stride, slot uint32) uint32 {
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
	if slot == 0 {
		slot = alloc(valueSliceBytes)
	}
	return header(slot, base, hi-lo, max-lo)
}

func asArray(s, length uint32) uint32 {
	if load(s+valueLenOffset) < length {
		store(fault, faultSlice)
		return 0
	}
	return load(s)
}

func copySlice(dst, src, stride uint32) uint32 {
	n := load(dst + valueLenOffset)
	if load(src+valueLenOffset) < n {
		n = load(src + valueLenOffset)
	}
	move(load(dst), load(src), n*stride)
	return n
}

func clearSlice(dst, stride uint32) {
	zero(load(dst), load(dst+valueLenOffset)*stride)
}

func appendSlice(dst, src, stride uint32) uint32 {
	return appendSliceInto(dst, src, stride, 0)
}

// A caller with a confined result can supply a zeroed shadow-frame header.
// The backing storage still follows the ordinary heap and aliasing rules.
func appendSliceInto(dst, src, stride, slot uint32) uint32 {
	return appendData(dst, load(src), load(src+valueLenOffset), stride, slot)
}

// A freshly materialized argument array already has an address and a
// constant length. The source remains rooted in the caller through growth.
func appendData(dst, base, add, stride, slot uint32) uint32 {
	n := load(dst + valueLenOffset)
	if add == 0 {
		return dst
	}
	if n+add > 0x7fffffff {
		store(fault, faultMakeSlice)
		return 0
	}
	capacity := load(dst + valueCapOffset)
	var out uint32
	if n+add <= capacity {
		if slot == 0 {
			slot = alloc(valueSliceBytes)
		}
		out = header(slot, load(dst), n+add, capacity)
	} else {
		capacity *= 2
		if capacity < n+add || capacity > 0x7fffffff {
			capacity = n + add
		}
		out = makeSlice(n+add, capacity, stride)
		if out == 0 {
			return 0
		}
		if n != 0 {
			move(load(out), load(dst), n*stride)
		}
	}
	// memory.copy preserves Go's overlapping append semantics.
	move(load(out)+n*stride, base, add*stride)
	return out
}

// A normal boxed interface is built as [payload address, descriptor, payload].
// Assigning an interface copies just the first two words. Recover that original
// immutable header when reading a copy, even after its container is overwritten.
// Reflection can build headers with a separate payload. Keep copying those.
func snapshotInterface(p uint32) uint32 {
	h := load64(p)
	if h == 0 {
		return 0
	}
	slot := uint32(h)
	if slot >= 8 && slot <= heapMax && load64(slot-8) == h {
		return slot - 8
	}
	return snapshot(p, 8)
}
