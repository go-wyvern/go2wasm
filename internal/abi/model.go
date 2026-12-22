package abi

import (
	"go/types"
	"math"
)

// Model selects Go integer semantics independently of physical Wasm addresses.
// Zero selects the original 32-bit model. Both models use 32-bit pointers.
type Model struct{ IntBits int }

func (m Model) Wide() bool { return m.IntBits == 64 }
func (m Model) Sizes() types.Sizes {
	if m.Wide() {
		return wideSizes{}
	}
	return Sizes
}
func (m Model) IntSize() int {
	if m.Wide() {
		return 8
	}
	return 4
}
func (m Model) LenOffset() int       { return m.IntSize() }
func (m Model) CapOffset() int       { return 2 * m.IntSize() }
func (m Model) StringSize() int      { return 2 * m.IntSize() }
func (m Model) SliceSize() int       { return 3 * m.IntSize() }
func (m Model) SliceDataOffset() int { return (m.SliceSize() + 7) &^ 7 }

// LayoutSize describes a type even when no value can fit in linear memory.
func (m Model) LayoutSize(t types.Type) (size int64) {
	// go/types' gc Sizes implementation intentionally panics for type
	// parameters, unions, and a few internal incomplete types.  Frontend
	// packages can still expose those types while building ordinary Go
	// code (for example through generic helpers), so a layout query must not
	// bring down the compiler.  The caller treats a failed layout as an
	// unsupported representation and reports it with the source type.
	defer func() {
		if recover() != nil {
			size = -1
		}
	}()
	if t == nil {
		return -1
	}
	if _, ok := types.Unalias(t).(*types.TypeParam); ok {
		return -1
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		if u.Kind() == types.Invalid || u.Info()&types.IsUntyped != 0 {
			return -1
		}
	case *types.Union, *types.Tuple:
		return -1
	}
	return m.Sizes().Sizeof(t)
}
func (m Model) Size(t types.Type) int {
	n := m.LayoutSize(t)
	if n < 0 || n > MaxBytes {
		return -1
	}
	return int(n)
}
func (m Model) FieldOffset(t *types.Struct, i int) (offset int) {
	defer func() {
		if recover() != nil {
			offset = -1
		}
	}()
	if t == nil || i < 0 || i >= t.NumFields() || m.Size(t) < 0 {
		return -1
	}
	fields := make([]*types.Var, i+1)
	for j := range fields {
		fields[j] = t.Field(j)
	}
	offsets := m.Offsetsof(fields)
	if i >= len(offsets) || offsets[i] < 0 || offsets[i] > math.MaxInt {
		return -1
	}
	return int(offsets[i])
}

// Offsetsof reports an invalid offset for a field whose layout is not
// concrete. A generic origin has no ABI until its type arguments are known.
func (m Model) Offsetsof(fields []*types.Var) (offsets []int64) {
	defer func() {
		if recover() != nil {
			offsets = make([]int64, len(fields))
			for i := range offsets {
				offsets[i] = -1
			}
		}
	}()
	return m.Sizes().Offsetsof(fields)
}

// Alignof reports -1 when a type has no concrete layout.
func (m Model) Alignof(t types.Type) (align int64) {
	defer func() {
		if recover() != nil {
			align = -1
		}
	}()
	return m.Sizes().Alignof(t)
}

type wideSizes struct{}

func align64(n, a int64) int64 {
	if n < 0 || a <= 0 || n > math.MaxInt64-a+1 {
		return -1
	}
	return (n + a - 1) &^ (a - 1)
}
func (s wideSizes) Alignof(t types.Type) int64 {
	switch u := t.Underlying().(type) {
	case *types.Array:
		return s.Alignof(u.Elem())
	case *types.Struct:
		a := int64(1)
		for i := 0; i < u.NumFields(); i++ {
			a = max(a, s.Alignof(u.Field(i).Type()))
		}
		return a
	case *types.Basic:
		switch u.Kind() {
		case types.Bool, types.Int8, types.Uint8:
			return 1
		case types.Int16, types.Uint16:
			return 2
		case types.Int32, types.Uint32, types.Uintptr, types.Float32, types.Complex64, types.UnsafePointer:
			return 4
		case types.Int, types.Uint, types.Int64, types.Uint64, types.Float64, types.Complex128, types.String:
			return 8
		}
	case *types.Pointer, *types.Map, *types.Chan, *types.Signature:
		return 4
	case *types.Slice:
		return 8
	}
	return Sizes.Alignof(t)
}
func (s wideSizes) Offsetsof(fields []*types.Var) []int64 {
	out := make([]int64, len(fields))
	off := int64(0)
	for i, f := range fields {
		off = align64(off, s.Alignof(f.Type()))
		out[i] = off
		n := s.Sizeof(f.Type())
		if n < 0 || off < 0 || off > math.MaxInt64-n {
			off = -1
		} else {
			off += n
		}
	}
	return out
}
func (s wideSizes) Sizeof(t types.Type) int64 {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Bool, types.Int8, types.Uint8:
			return 1
		case types.Int16, types.Uint16:
			return 2
		case types.Int32, types.Uint32, types.Uintptr, types.Float32, types.UnsafePointer:
			return 4
		case types.Int, types.Uint, types.Int64, types.Uint64, types.Float64, types.Complex64:
			return 8
		case types.String, types.Complex128:
			return 16
		}
	case *types.Pointer, *types.Map, *types.Chan, *types.Signature:
		return 4
	case *types.Slice:
		return 24
	case *types.Array:
		if u.Len() < 0 {
			return -1
		}
		if u.Len() == 0 {
			return 0
		}
		n := s.Sizeof(u.Elem())
		if n < 0 || n > 0 && u.Len() > math.MaxInt64/n {
			return -1
		}
		return n * u.Len()
	case *types.Struct:
		// Compute offsets once, without allocating a field list or
		// recursively sizing the final field multiple times.
		off, alignment := int64(0), int64(1)
		for i := 0; i < u.NumFields(); i++ {
			field := u.Field(i).Type()
			a := s.Alignof(field)
			alignment = max(alignment, a)
			off = align64(off, a)
			n := s.Sizeof(field)
			if n < 0 || off < 0 || off > math.MaxInt64-n {
				return -1
			}
			if i+1 == u.NumFields() && off > 0 && n == 0 {
				if off == math.MaxInt64 {
					return -1
				}
				n = 1
			}
			off += n
		}
		return align64(off, alignment)
	}
	return Sizes.Sizeof(t)
}
