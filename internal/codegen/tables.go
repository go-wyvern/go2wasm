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
	data []byte
	skip int
}

// Recognize only complete, dense initializers immediately following a fresh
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
	if !ok || t.Len() < 2 || t.Len() > int64(len(rest)/2) {
		return 0
	}
	size := abi.Size(t)
	// Bound temporary storage by the number of SSA instructions, even for
	// sparse literals of arrays with very large nested fields.
	if size <= 0 || int64(size) > 8*int64(len(rest)) {
		return 0
	}
	data := make([]byte, size)
	r := tableReader{rest}
	if !r.aggregate(a, data, false) {
		return 0
	}
	if e.tables == nil {
		e.tables = make(map[*ssa.Alloc]tableInit)
	}
	n := len(rest) - len(r.rest)
	e.tables[a] = tableInit{data, n}
	return n
}

func (e *emitter) copyTable(a *ssa.Alloc) int {
	t, ok := e.tables[a]
	if !ok {
		return 0
	}
	e.local(wasm.LocalGet, e.locals[a])
	e.address(e.literal(t.data))
	e.i32(len(t.data))
	e.Code.Copy()
	return t.skip
}

// No side effect, branch or other instruction may intervene. Any mismatch
// leaves the SSA untouched and falls back to ordinary instruction lowering.
type tableReader struct {
	rest []ssa.Instruction
}

func (r *tableReader) next() ssa.Instruction {
	if len(r.rest) == 0 {
		return nil
	}
	i := r.rest[0]
	r.rest = r.rest[1:]
	return i
}

func (r *tableReader) aggregate(a *ssa.Alloc, dst []byte, temporary bool) bool {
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
	// For nested values, all uses must be the n component addresses below
	// plus the final load into the enclosing store. Only the outermost
	// allocation survives and can have additional users.
	if n == 0 || temporary && (a.Heap || len(*a.Referrers()) != n+1) {
		return false
	}
	for i := range n {
		var addr ssa.Value
		var off, size int
		switch u := t.(type) {
		case *types.Array:
			x, ok := r.next().(*ssa.IndexAddr)
			if !ok || x.X != a {
				return false
			}
			idx, ok := x.Index.(*ssa.Const)
			if !ok || idx.Int64() != int64(i) {
				return false
			}
			size = abi.Size(u.Elem())
			addr, off = x, i*size
		case *types.Struct:
			x, ok := r.next().(*ssa.FieldAddr)
			if !ok || x.X != a || x.Field != i {
				return false
			}
			addr, off, size = x, abi.FieldOffset(u, i), abi.Size(u.Field(i).Type())
		}
		if len(*addr.Referrers()) != 1 || size <= 0 || !r.store(addr, dst[off:off+size]) {
			return false
		}
	}
	return true
}

func (r *tableReader) store(addr ssa.Value, dst []byte) bool {
	switch x := r.next().(type) {
	case *ssa.Store:
		c, ok := x.Val.(*ssa.Const)
		if x.Addr != addr || !ok || c.Value == nil {
			return false
		}
		var bits uint64
		switch c.Value.Kind() {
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
		for i := range dst {
			dst[i] = byte(bits)
			bits >>= 8
		}
		return true
	case *ssa.Alloc:
		// A struct or array literal is initialized in a temporary allocation,
		// then loaded once and stored as a whole. Account for ABI padding.
		if !types.Identical(x.Type(), addr.Type()) || !r.aggregate(x, dst, true) {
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
