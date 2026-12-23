package codegen

import (
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Keep the original allocation: Go tables are mutable and their addresses
// must remain distinct even if two initializers share an interned literal.
type tableInit struct {
	data    []byte
	strings []tableString
	boxes   []tableBox
	skip    int
}

type tableBox struct {
	off   int
	value *ssa.Const
}

// Each nonempty string needs its address fixed up after the loader
// chooses the module's literal base. Empty strings stay zero-initialized.
type tableString struct {
	off  int
	text string
}

// Recognize constant initializers immediately following a fresh
// array allocation. Match before assigning locals so that temporary addresses
// and aggregate snapshots don't add a shadow-stack root per table entry.
func (e *emitter) matchTable(a *ssa.Alloc, rest []ssa.Instruction) int {
	if e.intrinsics || len(rest) < 4 {
		return 0 // the cached runtime library doesn't carry a literal pool
	}
	first, ok := rest[0].(*ssa.IndexAddr)
	if !ok || first.X != a {
		return 0
	}
	t, ok := a.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array)
	if !ok || t.Len() < 2 {
		return 0
	}
	size := e.layout.Size(t)
	// Bound temporary storage by the number of SSA instructions, even for
	// sparse literals of arrays with very large nested fields.
	if size <= 0 || int64(size) > 8*int64(len(rest)) {
		return 0
	}
	data := make([]byte, size)
	r := tableReader{layout: e.layout, rest: rest, data: data}
	if !r.aggregate(a, 0, false) {
		return 0
	}
	n := len(rest) - len(r.rest)
	// Do not expand very sparse literals into huge passive segments.
	if n < 4 || int64(size) > 8*int64(n) {
		return 0
	}
	if e.tables == nil {
		e.tables = make(map[*ssa.Alloc]tableInit)
	}
	e.tables[a] = tableInit{data: data, strings: r.strings, boxes: r.boxes, skip: n}
	return n
}

func (e *emitter) copyTable(a *ssa.Alloc) (int, error) {
	t, ok := e.tables[a]
	if !ok {
		return 0, nil
	}
	var off int
	if len(t.strings) == 0 && len(t.boxes) == 0 {
		off = e.literal(t.data)
	} else {
		// Never intern an unrelocated template. Equal lengths and scalar
		// values do not imply equal strings, and raw literals cannot be patched.
		off = e.typeStorage(len(t.data))
		copy(e.module.Data[^off:], t.data)
		for _, field := range t.strings {
			e.metaString(off-field.off, field.text)
		}
		// Each box relocates at least its payload pointer.
		if e.guest && len(t.boxes) != 0 {
			e.metadataRefs = slices.Grow(e.metadataRefs, len(t.boxes))
		}
		// Consecutive boxes of the same type share a reflection descriptor.
		var lastType types.Type
		var descriptor int
		for _, field := range t.boxes {
			box, err := e.constantInterface(field.value)
			if err != nil {
				return 0, err
			}
			if e.reflection == nil {
				descriptor = box - 16
			} else if lastType != field.value.Type() {
				lastType = field.value.Type()
				record, err := e.reflectType(field.value.Type(), true)
				if err != nil {
					return 0, err
				}
				descriptor = record.desc
			}
			e.metaRef(off-field.off, box-8)
			e.metaRef(off-field.off-4, descriptor)
		}
	}
	e.local(wasm.LocalGet, e.locals[a])
	e.address(off)
	e.i32(len(t.data))
	e.Code.Copy()
	return t.skip, nil
}

// No side effect, branch or other instruction may intervene. Any mismatch
// leaves the SSA untouched and falls back to ordinary instruction lowering.
type tableReader struct {
	layout abi.Model

	rest    []ssa.Instruction
	data    []byte
	strings []tableString
	boxes   []tableBox
}

func (r *tableReader) next() ssa.Instruction {
	if len(r.rest) == 0 {
		return nil
	}
	i := r.rest[0]
	r.rest = r.rest[1:]
	return i
}

func (r *tableReader) aggregate(a *ssa.Alloc, base int, temporary bool) bool {
	t := a.Type().Underlying().(*types.Pointer).Elem().Underlying()
	var n int
	switch u := t.(type) {
	case *types.Array:
		n = int(u.Len())
	case *types.Struct:
		n = u.NumFields()
	default:
		return false
	}
	// Only the outer allocation may have additional uses. Keyed literals
	// may leave zero-filled holes, including in nested structs. Consume
	// strictly increasing component addresses and their single stores.
	if n == 0 || temporary && a.Heap {
		return false
	}
	previous := -1
	for count := 0; ; count++ {
		if temporary && count == len(*a.Referrers())-1 {
			return true
		}
		if len(r.rest) == 0 {
			return !temporary
		}
		var i int
		var addr ssa.Value
		var off, size int
		switch u := t.(type) {
		case *types.Array:
			x, ok := r.rest[0].(*ssa.IndexAddr)
			if !ok || x.X != a {
				return !temporary
			}
			idx, ok := x.Index.(*ssa.Const)
			if !ok || idx.Int64() <= int64(previous) || idx.Int64() >= int64(n) {
				return false
			}
			i = int(idx.Int64())
			size = r.layout.Size(u.Elem())
			addr, off = x, i*size
		case *types.Struct:
			x, ok := r.rest[0].(*ssa.FieldAddr)
			if !ok || x.X != a {
				return !temporary
			}
			i = x.Field
			if i <= previous || i >= n {
				return false
			}
			addr, off, size = x, r.layout.FieldOffset(u, i), r.layout.Size(u.Field(i).Type())
		}
		previous = i
		r.next()
		if len(*addr.Referrers()) != 1 || size <= 0 || !r.store(addr, base+off, size) {
			return false
		}
	}
}

func (r *tableReader) store(addr ssa.Value, off, size int) bool {
	switch x := r.next().(type) {
	case *ssa.MakeInterface:
		value, ok := x.X.(*ssa.Const)
		if !ok || value.Value == nil || size != 8 || len(*x.Referrers()) != 1 {
			return false
		}
		store, ok := r.next().(*ssa.Store)
		if !ok || store.Addr != addr || store.Val != x {
			return false
		}
		r.boxes = append(r.boxes, tableBox{off, value})
		return true
	case *ssa.Store:
		c, ok := x.Val.(*ssa.Const)
		if x.Addr != addr || !ok || c.Value == nil {
			return false
		}
		if c.Value.Kind() == constant.String {
			if size != r.layout.StringSize() || !isString(c.Type()) {
				return false
			}
			if s := constant.StringVal(c.Value); s != "" {
				r.strings = append(r.strings, tableString{off, s})
			}
			return true
		}
		bits, ok := literalBits(c)
		if !ok || size > 8 {
			return false
		}
		for i := range size {
			r.data[off+i] = byte(bits)
			bits >>= 8
		}
		return true
	case *ssa.Alloc:
		// A struct or array literal is initialized in a temporary allocation,
		// then loaded once and stored as a whole. Account for ABI padding.
		if !types.Identical(x.Type(), addr.Type()) || !r.aggregate(x, off, true) {
			return false
		}
		load, ok := r.next().(*ssa.UnOp)
		if !ok || load.Op != token.MUL || load.X != x || len(*load.Referrers()) != 1 {
			return false
		}
		store, ok := r.next().(*ssa.Store)
		return ok && store.Addr == addr && store.Val == load
	}
	return false
}

// literalBits stores the rounded value with the same precision as the
// emitted Wasm constant. In particular float32 must not round via float64.
func literalBits(c *ssa.Const) (uint64, bool) {
	b, ok := c.Type().Underlying().(*types.Basic)
	if !ok {
		return 0, false
	}
	switch b.Kind() {
	case types.Float32:
		v, _ := constant.Float32Val(c.Value)
		return uint64(math.Float32bits(v)), true
	case types.Float64:
		return math.Float64bits(c.Float64()), true
	case types.Bool:
		if constant.BoolVal(c.Value) {
			return 1, true
		}
		return 0, true
	default:
		if b.Info()&types.IsInteger == 0 || c.Value.Kind() != constant.Int {
			return 0, false
		}
		if b.Info()&types.IsUnsigned != 0 {
			return c.Uint64(), true
		}
		return uint64(c.Int64()), true
	}
}
