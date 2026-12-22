package wasm

import (
	"cmp"
	"encoding/binary"
	"errors"
	"math/bits"
	"slices"
	"unicode/utf8"
)

// Buf collects the binary instruction or section stream.
type Buf []byte

func (b *Buf) Op(bytes ...byte) { *b = append(*b, bytes...) }

// Index writes an unsigned LEB128 index or length.
func (b *Buf) Index(n int) {
	if uint(n) < 128 {
		*b = append(*b, byte(n))
		return
	}
	*b = binary.AppendUvarint(*b, uint64(n))
}

// indexSize is the number of bytes written by Index, including for zero.
func indexSize(n int) int { return max(1, (bits.Len(uint(n))+6)/7) }

// Int writes a signed LEB128 immediate. Go's signed varint uses zig-zag.
func (b *Buf) Int(n int64) {
	for {
		x := byte(n) & 0x7f
		n >>= 7
		if (n == 0 && x&0x40 == 0) || (n == -1 && x&0x40 != 0) {
			*b = append(*b, x)
			return
		}
		*b = append(*b, x|0x80)
	}
}

// Mem emits a load or store with a power-of-two alignment exponent
// and a static byte offset.
func (b *Buf) Mem(op byte, align, offset int) {
	if uint(align|offset) < 128 {
		*b = append(*b, op, byte(align), byte(offset))
		return
	}
	*b = append(*b, op)
	b.Index(align)
	b.Index(offset)
}

// Init copies bytes from the passive literal segment into memory zero.
func (b *Buf) Init() { b.Op(0xfc, 8, 0, 0) }

// Copy emits memory.copy, including both memory indices.
func (b *Buf) Copy() { b.Op(0xfc, 10, 0, 0) }

// Fill emits memory.fill for memory zero.
func (b *Buf) Fill() { b.Op(0xfc, 11, 0) }

// TableInit copies from passive element segment zero to the shared table.
func (b *Buf) TableInit() { b.Op(0xfc, 12, 0, 0) }

// TableFill overwrites a range of the shared table.
func (b *Buf) TableFill() { b.Op(0xfc, 17, 0) }

func (b *Buf) vector(v []byte) {
	b.Index(len(v))
	b.Op(v...)
}

const moduleHeader = "\x00asm\x01\x00\x00\x00"

func (b *Buf) signature(fn Function) {
	b.Op(0x60)
	b.vector(fn.Params)
	b.vector(fn.Results)
}

func (b *Buf) limits(minimum, maximum int) {
	b.Op(1) // explicit maximum
	b.Index(minimum)
	b.Index(maximum)
}

// Encode emits imports and definitions in the same index order used by
// callers, table entries, exports and the optional start function.
func Encode(m Module) []byte {
	var types, imports, functions, names Buf
	types.Index(len(m.Imports) + len(m.Functions) + len(m.Types))
	functions.Index(len(m.Functions))
	guest := m.ImportFrom != ""
	maximum := MaxMemoryPages
	if len(m.Contract) != 0 {
		maximum = LinkedMemoryPages
	}
	if m.MaxMemoryPages != 0 {
		maximum = m.MaxMemoryPages
	}
	count := len(m.Imports)
	if guest {
		count++ // memory
		if m.TableSize > 0 {
			count++
		}
	}
	imports.Index(count)
	exports := 0
	for i, fn := range m.Imports {
		types.signature(fn)
		imports.vector([]byte(cmp.Or(fn.Module, m.ImportFrom)))
		imports.vector([]byte(fn.Export))
		imports.Op(0)
		imports.Index(i)
		if fn.ReExport {
			exports++
			names.vector([]byte(cmp.Or(fn.ReExportName, fn.Export)))
			names.Op(0)
			names.Index(i)
		}
	}
	if guest {
		imports.vector([]byte(m.ImportFrom))
		imports.vector([]byte(MemoryName))
		imports.Op(2)
		imports.limits(max(1, m.MemoryPages), maximum)
		if m.TableSize > 0 {
			imports.vector([]byte(m.ImportFrom))
			imports.vector([]byte(TableName))
			imports.Op(1, FuncRef)
			imports.limits(m.TableSize, m.TableSize)
		}
	}

	// Encode just the local declarations while computing the final code
	// section length. Instruction streams can then be copied straight to
	// the module without allocating a body buffer for every function.
	var declarations Buf
	offsets := make([]int, len(m.Functions)+1)
	codeSize := indexSize(len(m.Functions))
	for i, fn := range m.Functions {
		index := i + len(m.Imports)
		if m.Tail > 0 && i >= len(m.Functions)-m.Tail {
			functions.Index(index + len(m.Types))
		} else {
			types.signature(fn)
			functions.Index(index)
		}
		if fn.Export != "" {
			exports++
			names.vector([]byte(fn.Export))
			names.Op(0)
			names.Index(index)
		}
		declarations.locals(fn.Locals)
		offsets[i+1] = len(declarations)
		size := len(declarations) - offsets[i] + len(fn.Code)
		codeSize += indexSize(size) + size
	}
	for _, fn := range m.Types {
		types.signature(fn)
	}
	if m.Tail > 0 {
		for _, fn := range m.Functions[len(m.Functions)-m.Tail:] {
			types.signature(fn)
		}
	}
	mod := Buf(moduleHeader)
	mod.section(1, types)
	if count != 0 {
		mod.section(2, imports)
	}
	mod.section(3, functions)
	if m.TableSize > 0 {
		if !guest {
			table := Buf{1, FuncRef}
			table.limits(m.TableSize, m.TableSize)
			mod.section(4, table)
		}
		names.vector([]byte(TableName))
		names.Op(1, 0)
		exports++
	}
	if guest || m.MemoryPages > 0 {
		if !guest {
			memory := Buf{1}
			memory.limits(m.MemoryPages, maximum)
			mod.section(5, memory)
		}
		names.vector([]byte(MemoryName))
		names.Op(2, 0)
		exports++
	}
	if m.Globals > 0 {
		var globals Buf
		globals.Index(m.Globals)
		for i := range m.Globals {
			globals.Op(I32, 1, I32Const, 0, End)
			if name := m.GlobalExports[i]; name != "" {
				names.vector([]byte(name))
				names.Op(3)
				names.Index(i)
				exports++
			}
		}
		mod.section(6, globals)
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
	if len(m.Declared) > 0 {
		// A guest installs a passive segment after its host assigns a
		// contiguous range. Other modules only need ref.func declarations.
		elements := Buf{1, 3, 0}
		if m.ImportFrom != "" {
			elements[1] = 1
		}
		elements.Index(len(m.Declared))
		for _, index := range m.Declared {
			elements.Index(index)
		}
		mod.section(9, elements)
	}
	if len(m.Data) > 0 {
		// The data count must precede code containing memory.init.
		mod.section(12, Buf{1})
	}
	// Reserve the large tail once, allowing for its three section headers,
	// data vector and custom section name.
	mod = slices.Grow(mod, codeSize+len(m.Data)+len(m.Contract)+64)
	mod.Op(10)
	mod.Index(codeSize)
	mod.Index(len(m.Functions))
	for i := range m.Functions {
		decl := declarations[offsets[i]:offsets[i+1]]
		code := m.Functions[i].Code
		mod.Index(len(decl) + len(code))
		mod.Op(decl...)
		mod.Op(code...)
	}
	if len(m.Data) > 0 {
		mod.Op(11)
		mod.Index(2 + indexSize(len(m.Data)) + len(m.Data))
		mod.Op(1, 1) // one passive segment
		mod.vector(m.Data)
	}
	if len(m.Contract) > 0 {
		mod.Op(0)
		mod.Index(indexSize(len(ContractName)) + len(ContractName) + len(m.Contract))
		mod.vector([]byte(ContractName))
		mod.Op(m.Contract...)
	}
	return mod
}

// ReadContract returns the unique link section payload as a slice of module.
// The Wasm engine validates instructions and the linker checks the payload.
func ReadContract(module []byte) ([]byte, error) {
	if len(module) < len(moduleHeader) || string(module[:len(moduleHeader)]) != moduleHeader {
		return nil, errors.New("wasm: invalid module header")
	}
	var contract []byte
	for rest := module[len(moduleHeader):]; len(rest) > 0; {
		kind := rest[0]
		rest = rest[1:]
		section, ok := readVector(&rest)
		if !ok {
			return nil, errors.New("wasm: invalid section size")
		}
		if kind != 0 {
			continue
		}
		name, ok := readVector(&section)
		if !ok || !utf8.Valid(name) {
			return nil, errors.New("wasm: invalid custom section name")
		}
		if string(name) != ContractName {
			continue
		}
		if contract != nil {
			return nil, errors.New("wasm: duplicate link contract")
		}
		if len(section) == 0 {
			return nil, errors.New("wasm: empty link contract")
		}
		contract = section
	}
	if contract == nil {
		return nil, errors.New("wasm: missing link contract")
	}
	return contract, nil
}

// Wasm lengths are unsigned LEB128 u32 values. Check the length against
// the remaining input before converting to an index on 32-bit hosts.
func readVector(data *[]byte) ([]byte, bool) {
	n, k := binary.Uvarint(*data)
	if k <= 0 || k > 5 || n > 1<<32-1 || n > uint64(len(*data)-k) {
		return nil, false
	}
	block := (*data)[k : k+int(n)]
	*data = (*data)[k+int(n):]
	return block, true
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

// DeferStart removes the start section from a guest without modifying
// the input. This lets the SDK resolve all imports before invoking the
// same exported initializer. A link error cannot run any guest code.
func DeferStart(module []byte) ([]byte, error) {
	if len(module) < len(moduleHeader) || string(module[:len(moduleHeader)]) != moduleHeader {
		return nil, errors.New("wasm: invalid module header")
	}
	start, end := 0, 0
	for rest := module[len(moduleHeader):]; len(rest) > 0; {
		offset := len(module) - len(rest)
		kind := rest[0]
		rest = rest[1:]
		data, ok := readVector(&rest)
		if !ok {
			return nil, errors.New("wasm: invalid section size")
		}
		if kind == 8 {
			_, n := binary.Uvarint(data)
			if start != 0 || n <= 0 || n > 5 || n != len(data) {
				return nil, errors.New("wasm: invalid start section")
			}
			start, end = offset, len(module)-len(rest)
		}
	}
	if start == 0 {
		return nil, errors.New("wasm: missing guest start")
	}
	return append(module[:start:start], module[end:]...), nil
}
