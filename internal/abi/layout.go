// Package abi defines the data layout shared by type checking and code generation.
package abi

import "go/types"

// Sizes uses Go's 32-bit word, 8-byte maximum alignment layout. Go's "wasm"
// target has 64-bit words and StdSizes omits trailing struct padding.
var Sizes = types.SizesFor("gc", "amd64p32")

// MaxBytes is the standalone address space limit. Individual allocations
// must also leave space for runtime metadata and other live objects.
const MaxBytes = 256 << 20

// Size returns the byte size of a concrete type, including all padding,
// or -1 when it is invalid or cannot fit in the standalone address space.
// For arrays this makes Size(elem) the stride between successive elements.
func Size(t types.Type) int {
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
	case *types.Array:
		if u.Len() < 0 {
			return -1
		}
		if u.Len() == 0 {
			return 0
		}
		stride := Size(u.Elem())
		if stride < 0 || stride > 0 && u.Len() > MaxBytes/int64(stride) {
			return -1
		}
		return int(u.Len()) * stride
	case *types.Struct:
		// Reject oversized fields before go/types adds their sizes. Even
		// individually valid array lengths can overflow an int64 in aggregate.
		for i := range u.NumFields() {
			if Size(u.Field(i).Type()) < 0 {
				return -1
			}
		}
	case *types.Union, *types.Tuple:
		return -1
	}
	n := Sizes.Sizeof(t)
	if n < 0 || n > MaxBytes {
		return -1
	}
	return int(n)
}

// FieldOffset returns the byte offset of the indexed field, or -1 for an
// invalid index or a struct outside the address space.
func FieldOffset(s *types.Struct, index int) int {
	if s == nil || index < 0 || index >= s.NumFields() || Size(s) < 0 {
		return -1
	}
	fields := make([]*types.Var, index+1)
	for i := range fields {
		fields[i] = s.Field(i)
	}
	return int(Sizes.Offsetsof(fields)[index])
}
