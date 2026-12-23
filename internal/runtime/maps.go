package runtime

// Keys and values use the same eight-byte SSA slots as captured variables.
// Aggregates are pointers to immutable snapshots. Every reference, including
// the links between entries, is in scanned memory.
const (
	MapKeyOffset   = 16
	MapValueOffset = 24
)

const (
	MapLookup = iota
	MapUpdate
	MapDelete
)

const (
	MapByte = iota
	MapShort
	MapWord
	MapWide
	MapF32
	MapF64
	MapString
	MapComplex64
	MapComplex128
	MapInterface
	// Larger kinds are pointers to static comparison layouts.
	MapComposite = heapStatic
)

// A map header contains length, bucket count, bucket array and iteration
// head. Start with embedded buckets so creation requires only one allocation.
func makeMap(hint uint32) uint32 {
	n := uint32(8)
	// A hint may be negative or too large for the linear heap.
	if hint <= heapMax/32 {
		for n < hint {
			n *= 2
		}
	}
	m := alloc(16 + 4*n)
	store(m+4, n)
	store(m+8, m+16)
	return m
}

func mapBucket(m, hash uint32) uint32 {
	return load(m+8) + 4*(hash&(load(m+4)-1))
}

// An entry stores bucket-next, hash, iteration-next, the address of the
// incoming iteration link, key and value. Rehashing leaves iterators intact.
func mapGrow(m uint32) {
	n := load(m + 4)
	buckets := alloc(8 * n)
	// The original embedded buckets would otherwise keep dead entries alive.
	zero(load(m+8), 4*n)
	store(m+4, 2*n)
	store(m+8, buckets)
	for p := load(m + 12); p != 0; p = load(p + 8) {
		link := mapBucket(m, load(p+4))
		store(p, load(link))
		store(link, p)
	}
}

func mapPayload(kind, slot uint32) uint32 {
	if kind >= MapString {
		return load(slot)
	}
	return slot
}

// mapSlot returns the live entry, or zero on a miss, deletion or fault.
// Lookups and deletes still validate interface keys on an empty or nil map.
func mapSlot(m, key, kind, op uint32) uint32 {
	if m == 0 && op == MapUpdate {
		store(fault, faultNilMap)
		return 0
	}
	a := mapPayload(kind, key)
	// Pointer keys and interfaces holding a pointer dominate many graphs.
	// Keep their common path out of the recursive composite-key walker.
	var hash uint32
	var wordKey, wideKey bool
	if kind == MapWord {
		hash = mapMix(0, load(a))
	} else if kind == MapWide {
		hash = mapMix(mapMix(0, load(a)), load(a+4))
	} else if kind == MapInterface && load(a+4) != 0 && load(load(a+4)+8) == 0x7e {
		wideKey = true
		desc := load(a + 4)
		p := load(a)
		hash = mapMix(mapMix(mapMix(mapMix(0, load(p)), load(p+4)), load(desc)), load(desc+4))
	} else if kind == MapInterface && load(a+4) != 0 && load(load(a+4)+8) == 0x7f {
		wordKey = true
		desc := load(a + 4)
		hash = mapMix(mapMix(mapMix(0, load(load(a))), load(desc)), load(desc+4))
	} else {
		hash, _ = mapWalk(kind, a, a, true)
	}
	if load(fault) != 0 || m == 0 {
		return 0
	}
	// Entries contain pointers, so the conservative collector also sees
	// this cached hash. Keep it outside linear memory and the JS handle
	// range. Buckets use only low bits and hits still compare the keys.
	hash = (hash ^ (hash >> 16)) | 1<<31
	link := mapBucket(m, hash)
	for load(link) != 0 {
		p := load(link)
		if load(p+4) == hash {
			b := mapPayload(kind, p+MapKeyOffset)
			var equal bool
			if kind == MapWord {
				equal = load(a) == load(b)
			} else if kind == MapWide {
				equal = load64(a) == load64(b)
			} else if wideKey {
				equal = load(b+4) != 0 && load64(load(a+4)) == load64(load(b+4)) && load64(load(a)) == load64(load(b))
			} else if wordKey {
				equal = load(b+4) != 0 && load64(load(a+4)) == load64(load(b+4)) && load(load(a)) == load(load(b))
			} else {
				_, equal = mapWalk(kind, a, b, false)
			}
			if load(fault) != 0 {
				return 0
			}
			if equal {
				if op == MapDelete {
					store(link, load(p))
					next, prev := load(p+8), load(p+12)
					store(prev, next)
					if next != 0 {
						store(next+12, prev)
					}
					store(m, load(m)-1)
					// A suspended iterator may still point at p.
					zero(p, 32)
					store(p+8, next)
					return 0
				}
				if op == MapUpdate {
					move(p+MapKeyOffset, key, 8)
				}
				return p
			}
		}
		link = p
	}
	if op != MapUpdate {
		return 0
	}
	if load(m) == load(m+4) {
		mapGrow(m)
	}
	// mapGrow published its buckets in the rooted header before this alloc.
	p := alloc(32)
	link = mapBucket(m, hash)
	store(p, load(link))
	store(link, p)
	store(p+4, hash)
	head := load(m + 12)
	store(p+8, head)
	store(p+12, m+12)
	if head != 0 {
		store(head+12, p+8)
	}
	store(m+12, p)
	store(m, load(m)+1)
	move(p+MapKeyOffset, key, 8)
	return p
}

func clearMap(m uint32) {
	if m == 0 || load(m) == 0 {
		return
	}
	for p := load(m + 12); p != 0; {
		next := load(p + 8)
		zero(p, 32)
		p = next
	}
	zero(load(m+8), 4*load(m+4))
	store(m+12, 0)
	store(m, 0)
}

func mapRange(m uint32) uint32 {
	it := alloc(4)
	store(it, load(m+12))
	return it
}

func mapNext(it uint32) uint32 {
	p := load(it)
	for p != 0 && load(p+12) == 0 {
		p = load(p + 8)
	}
	if p != 0 {
		store(it, load(p+8))
	}
	return p
}

// Floating point keys treat both zero signs as equal and all NaNs as
// unequal, even to themselves. Normalise only the bits used for hashing.
func mapFloatBits(kind, addr uint32) (uint32, uint32, bool) {
	lo := load(addr)
	if kind == MapF32 {
		magnitude := lo & 0x7fffffff
		if magnitude == 0 {
			lo = 0
		}
		return lo, 0, magnitude <= 0x7f800000
	}
	hi := load(addr + 4)
	magnitude := hi & 0x7fffffff
	if magnitude == 0 && lo == 0 {
		hi = 0
	}
	return lo, hi, magnitude < 0x7ff00000 || magnitude == 0x7ff00000 && lo == 0
}

func mapMix(h, word uint32) uint32 {
	return (h ^ word) * 16777619
}

// Both hashing and equality walk the same typed layout. Equality stops at
// the first unequal field. Hashing visits every field so an unhashable
// interface after a NaN still reports a fault.
func mapWalk(kind, a, b uint32, hashing bool) (uint32, bool) {
	if kind == MapByte {
		x := loadByte(a)
		return mapMix(0, x), x == loadByte(b)
	}
	if kind == MapShort {
		x := loadByte(a) | loadByte(a+1)<<8
		return mapMix(0, x), x == loadByte(b)|loadByte(b+1)<<8
	}
	if kind == MapWord {
		x := load(a)
		return mapMix(0, x), x == load(b)
	}
	if kind == MapWide {
		x, y := load(a), load(a+4)
		return mapMix(mapMix(0, x), y), x == load(b) && y == load(b+4)
	}
	if kind == MapF32 || kind == MapF64 {
		x, y, valid := mapFloatBits(kind, a)
		u, v, _ := mapFloatBits(kind, b)
		return mapMix(mapMix(0, x), y), valid && x == u && y == v
	}
	if kind == MapString {
		if !hashing {
			return 0, compareString(a, b) == 0
		}
		h := uint32(2166136261)
		p, n := load(a), load(a+valueLenOffset)
		i := uint32(0)
		for ; n-i >= 4; i += 4 {
			h = mapMix(h, load(p+i))
		}
		for ; i < n; i++ {
			h = mapMix(h, loadByte(p+i))
		}
		return h, true
	}
	if kind == MapComplex64 || kind == MapComplex128 {
		part, stride := uint32(MapF32), uint32(4)
		if kind == MapComplex128 {
			part, stride = MapF64, 8
		}
		x, first := mapWalk(part, a, b, hashing)
		y, second := mapWalk(part, a+stride, b+stride, hashing)
		return mapMix(x, y), first && second
	}
	if kind == MapInterface {
		return mapInterface(a, b, hashing)
	}
	// Composite descriptor: field count, then (offset, repeat, stride,
	// kind) for each non-blank field. An array needs only one record.
	h := uint32(2166136261)
	for i := uint32(0); i < load(kind); i++ {
		field := kind + 4 + 16*i
		offset, n := load(field), load(field+4)
		stride, sub := load(field+8), load(field+12)
		if sub >= MapComposite {
			sub = kind + (sub - MapComposite)
		}
		for j := uint32(0); j < n; j++ {
			word, equal := mapWalk(sub, a+offset, b+offset, hashing)
			if !equal && (!hashing || load(fault) != 0) {
				return 0, false
			}
			h = mapMix(h, word)
			offset += stride
		}
	}
	return h, true
}

// The descriptor follows the layout in codegen.makeInterface. Concrete
// identity must match even when the two values have identical storage.
func mapInterface(a, b uint32, hashing bool) (uint32, bool) {
	da, db := load(a+4), load(b+4)
	if da == 0 || db == 0 {
		return 0, da == db
	}
	if load(da) != load(db) || load(da+4) != load(db+4) {
		return 0, false
	}
	flags := load(da + 8)
	kind := uint32(MapWord)
	switch flags >> 8 {
	case 1:
		store(faultName, load(da+16+16*load(da+12)))
		if hashing {
			store(fault, faultUnhashable)
		} else {
			store(fault, faultCompare)
		}
		return 0, false
	case 2:
		kind = MapString
	case 3:
		kind = MapComplex64
	case 4:
		kind = MapComplex128
	case 5:
		kind = load(da + 16 + 16*load(da+12))
	default:
		switch flags {
		case 0x7e: // i64
			kind = MapWide
		case 0x7d: // f32
			kind = MapF32
		case 0x7c: // f64
			kind = MapF64
		}
	}
	// Most interface keys contain a pointer. Their payload is already
	// a word, so avoid the recursive layout walk in this case.
	if kind == MapWord {
		x := load(load(a))
		if !hashing {
			return 0, x == load(load(b))
		}
		return mapMix(mapMix(mapMix(0, x), load(da)), load(da+4)), true
	}
	h, eq := mapWalk(kind, mapPayload(kind, load(a)), mapPayload(kind, load(b)), hashing)
	return mapMix(mapMix(h, load(da)), load(da+4)), eq
}

func interfaceEqual(a, b uint32) bool {
	_, equal := mapInterface(a, b, false)
	return equal
}
