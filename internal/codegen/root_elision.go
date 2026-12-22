package codegen

import (
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// A reference used entirely between GC safe points needs no linear-memory
// mirror. Keep parameters, captures, mutable register cells and every value
// live after a call, allocation, suspension or control-flow edge rooted.
// Faulting scalar/address operations cannot reach a later ordinary use; any
// references needed by recovery have uses outside this uninterrupted region.
func (e *emitter) elideTemporaryRoots(fn *ssa.Function) {
	if e.intrinsics || len(e.roots) == 0 {
		return
	}
	aliases := make([]int, len(e.Params)+len(e.Locals))
	for _, id := range e.locals {
		aliases[id]++
	}
	for _, block := range fn.Blocks {
		regions := make(map[ssa.Instruction]int, len(block.Instrs))
		transfers := make(map[ssa.Instruction]int)
		region := 0
		for _, ins := range block.Instrs {
			if !e.rootSafeInstruction(ins) {
				if call, ok := ins.(*ssa.Call); ok && e.rootTransferCall(call) {
					transfers[ins] = region + 1
				}
				region++
				continue
			}
			regions[ins] = region + 1 // zero denotes a safe-point instruction
		}
		region = 1
		for _, ins := range block.Instrs {
			if regions[ins] == 0 {
				region++
			}
			v, ok := ins.(ssa.Value)
			if !ok || v.Referrers() == nil {
				continue
			}
			switch ins.(type) {
			case *ssa.Alloc, *ssa.Phi:
				// Alloc locals may represent mutable scalar cells instead of
				// the allocation address. Phi inputs are assigned on edges.
				continue
			}
			// The result of a multi-value operation is read only via
			// extracts. A tuple consumed before the next safe point
			// needs no roots of its own. Its extracts are rooted normally.
			if ids := e.tuples[v]; len(ids) != 0 {
				immediate := true
				for _, use := range *v.Referrers() {
					if _, ok := use.(*ssa.Extract); !ok || regions[use] != region {
						immediate = false
						break
					}
				}
				if immediate {
					for _, id := range ids {
						delete(e.roots, id)
					}
				}
				continue
			}
			id, ok := e.locals[v]
			if !ok || aliases[id] != 1 {
				continue
			}
			if _, rooted := e.roots[id]; !rooted {
				continue
			}
			if _, result := e.resultRootSlots[id]; result {
				// This local also owns a pointer-bearing caller result
				// region whose contents need liveness-based clearing.
				continue
			}
			confined := true
			for _, use := range *v.Referrers() {
				if regions[use] != region && transfers[use] != region {
					confined = false
					break
				}
				if c, ok := use.(*ssa.Convert); ok && c.Type().Underlying() == types.Typ[types.Uintptr] {
					// Go pins a pointer converted to uintptr in a call
					// expression until that call has completed.
					confined = false
					break
				}
			}
			if confined {
				delete(e.roots, id)
			}
		}
	}
	offset := 0
	for id := range aliases {
		if _, ok := e.roots[id]; ok {
			e.roots[id] = offset
			offset += 4
		}
	}
}

// A direct Go callee mirrors reference parameters before its first allocation.
// As in transferRoots, a final-use argument can transfer ownership at that
// boundary. Every operand must already be materialized: a function literal
// would allocate its closure while the caller still owns the other arguments.
// Foreign services and indirect calls provide no such rooting guarantee.
func (e *emitter) rootTransferCall(call *ssa.Call) bool {
	fn, direct := call.Call.Value.(*ssa.Function)
	if !direct {
		return false
	}
	index, found := e.indices[fn]
	owned := len(fn.Blocks) != 0 && index >= len(e.module.Imports)
	if !found || !owned && !(e.guest && e.sharedFunction(fn)) {
		return false
	}
	for _, argument := range call.Call.Args {
		if _, function := argument.(*ssa.Function); function {
			return false
		}
	}
	return true
}

// Restrict the proof to lowering paths that never allocate on successful
// execution. In particular, aggregate reads normally allocate snapshots,
// while raw scalar loads and aggregate stores only access existing memory.
func (e *emitter) rootSafeInstruction(ins ssa.Instruction) bool {
	switch x := ins.(type) {
	case *ssa.TypeAssert:
		return x.CommaOk && !types.IsInterface(x.AssertedType)
	case *ssa.Call:
		if b, ok := x.Call.Value.(*ssa.Builtin); ok {
			return b.Name() == "len" || b.Name() == "cap"
		}
		return e.identityWrapper(x) || e.scalarWrapper(x)
	case *ssa.FieldAddr, *ssa.IndexAddr, *ssa.Extract, *ssa.ChangeInterface, *ssa.SliceToArrayPointer:
		return true
	case *ssa.ChangeType:
		_, function := x.X.(*ssa.Function)
		return !function
	case *ssa.Store:
		_, function := x.Val.(*ssa.Function)
		return !function
	case *ssa.Convert:
		if _, function := x.X.(*ssa.Function); function {
			return false
		}
		return !isString(x.X.Type()) && !isString(x.Type()) && !isComplex(x.X.Type()) && !isComplex(x.Type())
	case *ssa.BinOp:
		return !aggregate(x.X.Type()) && !isFunc(x.X.Type())
	case *ssa.UnOp:
		if x.Op == token.ARROW {
			return false
		}
		if x.Op != token.MUL {
			return !isComplex(x.X.Type())
		}
		return !aggregate(x.Type()) || e.borrowed[x] || e.stackSnapshots[x] != 0
	case *ssa.Field:
		return !aggregate(x.Type()) || e.stackSnapshots[x] != 0
	case *ssa.Index:
		return !aggregate(x.Type()) || e.stackSnapshots[x] != 0
	}
	return false
}
