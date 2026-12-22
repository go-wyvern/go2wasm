package runtime

// Strings are immutable byte spans. The first two words of a slice use
// exactly the same layout, so copying to and from []byte needs one helper.
func compareString(a, b uint32) int32 {
	n, m := load(a+valueLenOffset), load(b+valueLenOffset)
	p, q := load(a), load(b)
	if p == q {
		return int32(n) - int32(m)
	}
	end := n
	if m < end {
		end = m
	}
	i := uint32(0)
	// Skip identical words, then compare the first unequal byte in
	// lexicographic order. Neither load crosses a string boundary.
	for end-i >= 8 && load64(p+i) == load64(q+i) {
		i += 8
	}
	for ; i < end; i++ {
		if x, y := loadByte(p+i), loadByte(q+i); x != y {
			return int32(x) - int32(y)
		}
	}
	return int32(n) - int32(m)
}

// A newly built string needs only its two-word header and immutable
// bytes. Its sole pointer addresses this same block. Skipping the scan
// prevents arbitrary byte sequences from retaining unrelated objects.
func makeString(size uint32) uint32 {
	if size == 0 {
		return 0
	}
	if size > heapMax-heapHeader-valueStringBytes {
		store(fault, faultMakeSlice)
		return 0
	}
	p := allocRaw(valueStringBytes + size)
	store(p, p+valueStringBytes)
	store(p+valueLenOffset, size)
	return p
}

func concatString(a, b uint32) uint32 {
	n, m := load(a+valueLenOffset), load(b+valueLenOffset)
	if n == 0 {
		return b
	}
	if m == 0 {
		return a
	}
	out := makeString(n + m)
	if out == 0 {
		return 0
	}
	move(load(out), load(a), n)
	move(load(out)+n, load(b), m)
	return out
}

func cloneBytes(s uint32) uint32 {
	n := load(s + valueLenOffset)
	out := makeSlice(n, n, 1)
	if out == 0 {
		return 0
	}
	move(load(out), load(s), n)
	return out
}

func subString(s, lo, hi uint32) uint32 {
	if lo > hi || hi > load(s+valueLenOffset) {
		store(fault, faultSlice)
		return 0
	}
	if lo == 0 && hi == load(s+valueLenOffset) {
		return s
	}
	n := hi - lo
	if n == 0 {
		// An empty suffix must not point one byte past the allocation.
		// Retain the input base, as for a zero-capacity subslice.
		lo = 0
	}
	out := alloc(valueStringBytes)
	store(out, load(s)+lo)
	store(out+valueLenOffset, n)
	return out
}

const runeError = 0xfffd

// A malformed sequence consumes exactly one byte, including overlong
// encodings, truncated sequences, surrogates and out-of-range code points.
func decodeRune(p, left uint32) (uint32, uint32) {
	b := loadByte(p)
	if b < 0x80 {
		return b, 1
	}
	var n, r, low uint32
	switch {
	case b < 0xc2 || b > 0xf4:
		return runeError, 1
	case b < 0xe0:
		n, r, low = 2, b&31, 0x80
	case b < 0xf0:
		n, r, low = 3, b&15, 0x800
	default:
		n, r, low = 4, b&7, 0x10000
	}
	if left < n {
		return runeError, 1
	}
	for i := uint32(1); i < n; i++ {
		c := loadByte(p + i)
		if c&0xc0 != 0x80 {
			return runeError, 1
		}
		r = r<<6 | c&63
	}
	if r < low || r > 0x10ffff || r >= 0xd800 && r <= 0xdfff {
		return runeError, 1
	}
	return r, n
}

func stringRange(s uint32) uint32 {
	it := alloc(valueStringIterBytes)
	move(it, s, valueStringBytes)
	return it
}

func stringNext(it uint32) (bool, uint32, uint32) {
	i, n := load(it+valueStringIterOffset), load(it+valueLenOffset)
	if i >= n {
		return false, 0, 0
	}
	r, w := decodeRune(load(it)+i, n-i)
	store(it+valueStringIterOffset, i+w)
	return true, i, r
}

func runesFromString(s uint32) uint32 {
	p, n := load(s), load(s+valueLenOffset)
	// ASCII needs no sizing pass. Retain the exact rune count and
	// replacement semantics for non-ASCII and malformed UTF-8.
	var count uint32
	for count < n && loadByte(p+count) < 0x80 {
		count++
	}
	ascii := count
	for i := count; i < n; count++ {
		_, w := decodeRune(p+i, n-i)
		i += w
	}
	out := makeSlice(count, count, 4)
	if out == 0 {
		return 0
	}
	q := load(out)
	for i := uint32(0); i < ascii; i++ {
		store(q, loadByte(p+i))
		q += 4
	}
	for i := ascii; i < n; {
		r, w := decodeRune(p+i, n-i)
		store(q, r)
		q += 4
		i += w
	}
	return out
}

func encodeRune(p, r uint32) uint32 {
	if r > 0x10ffff || r >= 0xd800 && r <= 0xdfff {
		r = runeError
	}
	if r < 0x80 {
		storeByte(p, r)
		return 1
	}
	if r < 0x800 {
		storeByte(p, 0xc0|r>>6)
		storeByte(p+1, 0x80|r&63)
		return 2
	}
	if r < 0x10000 {
		storeByte(p, 0xe0|r>>12)
		storeByte(p+1, 0x80|(r>>6)&63)
		storeByte(p+2, 0x80|r&63)
		return 3
	}
	storeByte(p, 0xf0|r>>18)
	storeByte(p+1, 0x80|(r>>12)&63)
	storeByte(p+2, 0x80|(r>>6)&63)
	storeByte(p+3, 0x80|r&63)
	return 4
}

func stringFromRunes(s uint32) uint32 {
	p, n := load(s), load(s+valueLenOffset)
	if n > (heapMax-heapHeader-valueStringBytes)/4 {
		store(fault, faultMakeSliceCap)
		return 0
	}
	out := makeString(4 * n)
	if out == 0 {
		return 0
	}
	q := load(out)
	var size uint32
	for i := uint32(0); i < n; i++ {
		size += encodeRune(q+size, load(p+4*i))
	}
	store(out+valueLenOffset, size)
	return out
}

func runeString(r uint32) uint32 {
	out := makeString(4)
	store(out+valueLenOffset, encodeRune(load(out), r))
	return out
}
