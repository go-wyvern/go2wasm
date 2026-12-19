package wasm

import "encoding/binary"

// Buf collects the binary instruction or section stream.
type Buf []byte

func (b *Buf) Op(bytes ...byte) { *b = append(*b, bytes...) }

// Index writes an unsigned LEB128 index or length.
func (b *Buf) Index(n int) { *b = binary.AppendUvarint(*b, uint64(n)) }

// Int writes a signed LEB128 immediate. Go's signed varint uses zig-zag.
func (b *Buf) Int(n int64) {
	for {
		x := byte(n) & 0x7f
		n >>= 7
		if (n == 0 && x&0x40 == 0) || (n == -1 && x&0x40 != 0) {
			b.Op(x)
			return
		}
		b.Op(x | 0x80)
	}
}

// Mem emits a load or store with a power-of-two alignment exponent
// and a static byte offset.
func (b *Buf) Mem(op byte, align, offset int) {
	b.Op(op)
	b.Index(align)
	b.Index(offset)
}

// Copy emits memory.copy, including both memory indices.
func (b *Buf) Copy() { b.Op(0xfc, 10, 0, 0) }

// Fill emits memory.fill for memory zero.
func (b *Buf) Fill() { b.Op(0xfc, 11, 0) }

func (b *Buf) vector(v []byte) {
	b.Index(len(v))
	b.Op(v...)
}

// Encode writes an import-free module with function indices in slice order.
func Encode(m Module) []byte {
	funcs := m.Functions
	var types, functions, names, bodies Buf
	types.Index(len(funcs))
	functions.Index(len(funcs))
	bodies.Index(len(funcs))
	exports := 0
	for i, fn := range funcs {
		types.Op(0x60)
		types.vector(fn.Params)
		types.vector(fn.Results)
		functions.Index(i)
		if fn.Export != "" {
			exports++
			names.vector([]byte(fn.Export))
			names.Op(0) // function
			names.Index(i)
		}
		var body Buf
		body.locals(fn.Locals)
		body.Op(fn.Code...)
		bodies.vector(body)
	}
	mod := Buf{0, 'a', 's', 'm', 1, 0, 0, 0}
	mod.section(1, types)
	mod.section(3, functions)
	if m.MemoryPages > 0 {
		memory := Buf{1, 1} // one memory, explicit minimum and maximum
		memory.Index(m.MemoryPages)
		memory.Index(MaxMemoryPages)
		mod.section(5, memory)
		names.vector([]byte("memory"))
		names.Op(2, 0) // memory index zero
		exports++
	}
	var exported Buf
	exported.Index(exports)
	exported.Op(names...)
	mod.section(7, exported)
	if m.Start != nil {
		var start Buf
		start.Index(*m.Start)
		mod.section(8, start)
	}
	mod.section(10, bodies)
	return mod
}

func (b *Buf) section(id byte, data Buf) {
	b.Op(id)
	b.vector(data)
}

// Wasm groups adjacent locals of the same type into one declaration.
func (b *Buf) locals(types []byte) {
	groups := 0
	for i, t := range types {
		if i == 0 || types[i-1] != t {
			groups++
		}
	}
	b.Index(groups)
	for len(types) != 0 {
		n := 1
		for n < len(types) && types[n] == types[0] {
			n++
		}
		b.Index(n)
		b.Op(types[0])
		types = types[n:]
	}
}
