package codegen

import (
	"go/constant"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Keep the original allocation: Go tables are mutable and their addresses
// must remain distinct even if two initializers share an interned literal.
type tableInit struct {
	data    []byte
	strings []tableString
	skip    int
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
	size := abi.Size(t)
	// Bound temporary storage by the number of SSA instructions, even for
	// sparse literals of arrays with very large nested fields.
	if size <= 0 || int64(size) > 8*int64(len(rest)) {
		return 0
	}
	data := make([]byte, size)
	r := tableReader{rest: rest, data: data}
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
	e.tables[a] = tableInit{data, r.strings, n}
	return n
}

func (e *emitter) copyTable(a *ssa.Alloc) int {
	t, ok := e.tables[a]
	if !ok {
		return 0
	}
	var off int
	if len(t.strings) == 0 {
		off = e.literal(t.data)
	} else {
		// Never intern an unrelocated template. Equal lengths and scalar
		// values do not imply equal strings, and raw literals cannot be patched.
		off = e.typeStorage(len(t.data))
		copy(e.module.Data[^off:], t.data)
		for _, field := range t.strings {
			e.metaString(off-field.off, field.text)
		}
	}
	e.local(wasm.LocalGet, e.locals[a])
	e.address(off)
	e.i32(len(t.data))
	e.Code.Copy()
	return t.skip
}

// No side effect, branch or other instruction may intervene. Any mismatch
// leaves the SSA untouched and falls back to ordinary instruction lowering.
type tableReader struct {
	rest    []ssa.Instruction
	data    []byte
	strings []tableString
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
			size = abi.Size(u.Elem())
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
			addr, off, size = x, abi.FieldOffset(u, i), abi.Size(u.Field(i).Type())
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
	case *ssa.Store:
		c, ok := x.Val.(*ssa.Const)
		if x.Addr != addr || !ok || c.Value == nil {
			return false
		}
		var bits uint64
		switch c.Value.Kind() {
		case constant.String:
			if size != 8 || !isString(c.Type()) {
				return false
			}
			if s := constant.StringVal(c.Value); s != "" {
				r.strings = append(r.strings, tableString{off, s})
			}
			return true
		case constant.Int:
			if unsigned(c.Type()) {
				bits = c.Uint64()
			} else {
				bits = uint64(c.Int64())
			}
		case constant.Bool:
			if constant.BoolVal(c.Value) {
				bits = 1
			}
		default:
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
