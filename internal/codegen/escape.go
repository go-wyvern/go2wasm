package codegen

import (
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// readOnlyAddress follows the actual parameter uses of direct callees. SSA's
// Heap bit is intentionally conservative about calls, so it cannot by itself
// decide whether a value receiver needs another mutable copy. A read may copy
// a scalar or aggregate out; an address must never be returned or captured.
func readOnlyAddress(v ssa.Value, init *ssa.Store, budget *int, seen map[ssa.Value]bool) bool {
	if seen[v] {
		return true
	}
	seen[v] = true
	refs := v.Referrers()
	if refs == nil {
		return false
	}
	for _, use := range *refs {
		if use == init {
			continue
		}
		*budget--
		if *budget < 0 {
			return false
		}
		switch x := use.(type) {
		case *ssa.Convert:
			// A pure load through a layout-compatible pointer conversion
			// cannot expose the source address. Reject field pointers and
			// every other consumer of the intermediate unsafe.Pointer.
			if !readOnlyStructCast(x) {
				return false
			}
		case *ssa.FieldAddr, *ssa.IndexAddr:
			if !readOnlyAddress(use.(ssa.Value), nil, budget, seen) {
				return false
			}
		case *ssa.UnOp:
			if x.Op != token.MUL {
				return false
			}
			// A borrowed aggregate load can reuse an enclosing immutable
			// parameter. Keep that optimization from returning an interior
			// address of storage whose lifetime is only the current call.
			if aggregate(x.Type()) && !confinedSnapshot(x, budget, make(map[ssa.Value]bool)) {
				return false
			}
		case *ssa.Call:
			fn, ok := x.Call.Value.(*ssa.Function)
			if !ok || len(fn.Blocks) == 0 || len(fn.Params) != len(x.Call.Args) {
				return false
			}
			for i, arg := range x.Call.Args {
				if arg == v && !readOnlyAddress(fn.Params[i], nil, budget, seen) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// confinedSnapshot proves that the address used to represent an immutable SSA
// aggregate never escapes. Storing its value copies the bytes. Extracted scalar
// fields are independent values; extracted aggregates need the same proof.
func confinedSnapshot(v ssa.Value, budget *int, seen map[ssa.Value]bool) bool {
	if seen[v] {
		return true
	}
	seen[v] = true
	refs := v.Referrers()
	if refs == nil {
		return false
	}
	for _, use := range *refs {
		*budget--
		if *budget < 0 {
			return false
		}
		switch x := use.(type) {
		case *ssa.Field:
			if aggregate(x.Type()) && !confinedSnapshot(x, budget, seen) {
				return false
			}
		case *ssa.Index:
			if aggregate(x.Type()) && !confinedSnapshot(x, budget, seen) {
				return false
			}
		case *ssa.IndexAddr, *ssa.Slice:
			// The address is in the backing array, not in the slice header.
			if _, ok := v.Type().Underlying().(*types.Slice); !ok {
				return false
			}
		case *ssa.Convert:
			// The caller keeps a parameter alive for the whole call. For
			// a local header, however, dropRoot clears its frame slot at
			// the last use. Only allow a materialized string here, never a
			// borrowed string view that could still be reading that slot.
			if !byteSlice(v.Type()) || !isString(x.Type()) {
				return false
			}
			if _, param := v.(*ssa.Parameter); !param {
				if len(*x.Referrers()) != 1 {
					return false
				}
				call, ok := (*x.Referrers())[0].(*ssa.Call)
				if !ok || call.Call.StaticCallee() == nil {
					return false
				}
			}
		case *ssa.BinOp:
			if x.Op != token.EQL && x.Op != token.NEQ {
				return false
			}
		case *ssa.TypeAssert:
			// A concrete assertion reads the box payload. An interface
			// assertion can forward the original header to its caller.
			if types.IsInterface(x.AssertedType) {
				return false
			}
		case *ssa.Store:
			if x.Val != v {
				return false
			}
			if _, parameter := v.(*ssa.Parameter); parameter {
				// The strong forwarding rule already requires confined loads.
				// Its old heap-only header rule needs the stronger check when
				// the incoming snapshot may instead live in a caller's frame.
				if local, ok := x.Addr.(*ssa.Alloc); ok && !local.Heap && !rawCell(v.Type(), true) && readOnlyAfter(local, x) {
					if !readOnlyAddress(local, x, budget, make(map[ssa.Value]bool)) {
						return false
					}
				}
				// A one-field wrapper can forward the parameter's address in
				// place of copying it. Follow its result before trusting a store
				// as a materialization boundary.
				if field, ok := x.Addr.(*ssa.FieldAddr); ok && field.Field == 0 {
					if local, ok := field.X.(*ssa.Alloc); ok && !local.Heap && len(*local.Referrers()) == 2 {
						st, ok := local.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Struct)
						if ok && st.NumFields() == 1 && st.Field(0).Name() != "_" {
							if load := initializedStruct(local, afterAllocation(local)); load != nil && !confinedSnapshot(load, budget, seen) {
								return false
							}
						}
					}
				}
			}
		case *ssa.Call:
			if b, ok := x.Call.Value.(*ssa.Builtin); ok {
				if b.Name() == "append" && len(x.Call.Args) == 2 && x.Call.Args[1] == v && x.Call.Args[0] != v {
					continue
				}
				if b.Name() == "len" || b.Name() == "cap" || b.Name() == "copy" || b.Name() == "clear" {
					continue
				}
				return false
			}
			fn, ok := x.Call.Value.(*ssa.Function)
			if !ok || len(fn.Blocks) == 0 || len(fn.Params) != len(x.Call.Args) {
				return false
			}
			for i, arg := range x.Call.Args {
				if arg == v && !confinedSnapshot(fn.Params[i], budget, seen) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func (e *emitter) matchSnapshot(v ssa.Value) {
	if e.intrinsics || e.frameBytes >= maxTempBytes {
		return
	}
	switch x := v.(type) {
	case *ssa.UnOp:
		if x.Op != token.MUL || e.borrowed[x] {
			return
		}
	case *ssa.Slice:
		// Keep the existing linked helper ABI for separately built guests.
		if e.guest || e.truncations[x] || isString(x.X.Type()) {
			return
		}
	case *ssa.Call:
		builtin, ok := x.Call.Value.(*ssa.Builtin)
		if e.guest || !ok || (builtin.Name() != "append" && builtin.Name() != "Slice") {
			return
		}
	case *ssa.Field, *ssa.Index:
	default:
		return
	}
	if !aggregate(v.Type()) || !resultFrameType(v.Type()) {
		return
	}
	n := e.layout.Size(v.Type())
	if n <= 0 || n > maxTempBytes-e.frameBytes {
		return
	}
	budget := 96
	if !confinedSnapshot(v, &budget, make(map[ssa.Value]bool)) {
		return
	}
	if e.stackSnapshots == nil {
		e.stackSnapshots = make(map[ssa.Value]int)
	}
	e.frameBytes += (n + 3) &^ 3
	e.stackSnapshots[v] = e.frameBytes
}

func readonlyParameter(a *ssa.Alloc, after []ssa.Instruction) *ssa.Store {
	if len(after) == 0 {
		return nil
	}
	store, ok := after[0].(*ssa.Store)
	if !ok || store.Addr != a {
		return nil
	}
	if _, ok := store.Val.(*ssa.Parameter); !ok {
		return nil
	}
	switch t := store.Val.Type().Underlying().(type) {
	case *types.Struct:
	case *types.Array:
		if !rawCell(t, true) || t.Len() == 0 {
			return nil
		}
	default:
		return nil
	}
	// Pointer-bearing snapshots cannot use frame storage. Preserve forwarding
	// their read-only fields from the existing heap snapshot, including a
	// single interface or slice header returned by a value receiver.
	if !a.Heap && !rawCell(store.Val.Type(), true) && readOnlyAfter(a, store) {
		return store
	}
	budget := 96
	if !readOnlyAddress(a, store, &budget, make(map[ssa.Value]bool)) {
		return nil
	}
	return store
}

// A pure direct consumer can read an aggregate from its original storage.
// Allow only scalar/address calculations and equally pure calls between the
// load and its sole consumer. The result proof prevents forwarding a borrowed
// header back to code that could outlive or mutate the original storage.
func (e *emitter) borrowReadOnlyAggregate(x *ssa.UnOp, tail []ssa.Instruction) bool {
	return e.borrowAggregateAfter(x, tail, 16)
}

func (e *emitter) borrowAggregateAfter(x *ssa.UnOp, tail []ssa.Instruction, remaining int) bool {
	if x.Op != token.MUL || len(*x.Referrers()) != 1 {
		return false
	}
	switch x.Type().Underlying().(type) {
	case *types.Struct, *types.Array:
	default:
		return false
	}
	consumer, ok := (*x.Referrers())[0].(*ssa.Call)
	if !ok {
		return false
	}
	budget := 96
	if !confinedSnapshot(x, &budget, make(map[ssa.Value]bool)) {
		return false
	}
	for i, inst := range tail {
		if i >= remaining {
			return false
		}
		switch v := inst.(type) {
		case *ssa.Call:
			if !e.readOnlySnapshotCall(v, &budget) {
				return false
			}
			if v == consumer {
				return true
			}
		case *ssa.UnOp:
			if v.Op == token.MUL && aggregate(v.Type()) {
				if !e.borrowAggregateAfter(v, tail[i+1:], remaining-i-1) {
					return false
				}
				if e.borrowed == nil {
					e.borrowed = make(map[*ssa.UnOp]bool)
				}
				e.borrowed[v] = true
			} else if !e.rootSafeInstruction(v) {
				return false
			}
		case *ssa.Field, *ssa.FieldAddr, *ssa.Index, *ssa.IndexAddr,
			*ssa.BinOp, *ssa.Convert, *ssa.ChangeType, *ssa.Extract:
			if !e.rootSafeInstruction(v) {
				return false
			}
		default:
			return false
		}
	}
	return false
}

// Unlike a copied snapshot, borrowed mutable storage must not be observed
// after an allocation or scheduler safe point. Check the actual successful
// lowering paths, including parameter cells whose copies are eliminated.
func (e *emitter) readOnlySnapshotCall(call *ssa.Call, budget *int) bool {
	fn := call.Call.StaticCallee()
	if fn == nil || len(fn.Blocks) == 0 || e.callSuspends(&call.Call) {
		return false
	}
	// A typed import can replace a Go fallback body with host services.
	// Its original body alone cannot prove the imported operation pure.
	if id, ok := e.indices[fn]; ok && id < len(e.module.Imports) {
		return false
	}
	for _, block := range fn.Blocks {
		for i, inst := range block.Instrs {
			*budget--
			if *budget < 0 {
				return false
			}
			switch x := inst.(type) {
			case *ssa.Alloc:
				if !scalarCell(x) && readonlyParameter(x, block.Instrs[i+1:]) == nil {
					return false
				}
			case *ssa.Store:
				if _, local := x.Addr.(*ssa.Alloc); !local || !e.rootSafeInstruction(x) {
					return false
				}
			case *ssa.Call:
				if !e.readOnlySnapshotCall(x, budget) {
					return false
				}
			case *ssa.If, *ssa.Jump, *ssa.Phi, *ssa.Return:
			default:
				if !e.rootSafeInstruction(inst) {
					return false
				}
			}
		}
	}
	return true
}

func readOnlyStructCast(x *ssa.Convert) bool {
	if x.Type() != types.Typ[types.UnsafePointer] || x.Referrers() == nil || len(*x.Referrers()) != 1 {
		return false
	}
	src, ok := x.X.Type().Underlying().(*types.Pointer)
	if !ok {
		return false
	}
	y, ok := (*x.Referrers())[0].(*ssa.Convert)
	if !ok || y.X != x || len(*y.Referrers()) != 1 {
		return false
	}
	u, ok := (*y.Referrers())[0].(*ssa.UnOp)
	if !ok || u.Op != token.MUL || u.X != y {
		return false
	}
	a, b := src.Elem().Underlying(), u.Type().Underlying()
	if !rawCell(a, true) || !rawCell(b, true) {
		return false
	}
	if _, ok := a.(*types.Array); ok {
		a, b = b, a
	}
	st, ok := a.(*types.Struct)
	if !ok || st.NumFields() == 0 {
		return false
	}
	ar, ok := b.(*types.Array)
	if !ok || int64(st.NumFields()) != ar.Len() {
		return false
	}
	elem, ok := ar.Elem().Underlying().(*types.Basic)
	if !ok || elem.Info()&types.IsNumeric == 0 {
		return false
	}
	for i := 0; i < st.NumFields(); i++ {
		if !types.Identical(st.Field(i).Type().Underlying(), elem) {
			return false
		}
	}
	return true
}
