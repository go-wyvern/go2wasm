package codegen

import (
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// The ordinary entry keeps the public and function-table ABI. A private entry
// accepts one extra destination pointer for direct calls with confined results.
// Both entries return the resulting address, including the normal fault path.
type resultCellPlan struct {
	index  int
	size   int
	allocs map[*ssa.Alloc]bool
	loads  map[*ssa.UnOp]bool
	copies map[*ssa.UnOp]bool
	tails  map[*ssa.Call]*ssa.Function
}

type resultFrameCell struct {
	offset, size int
}

func resultFunctionSuspends(fn *ssa.Function) bool {
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if blocksTask(inst) {
				return true
			}
			call, ok := inst.(*ssa.Call)
			if !ok {
				continue
			}
			callee := call.Call.StaticCallee()
			if callee == nil || runtimeHelperName(callee) == "gosched" ||
				callee.Blocks == nil && !serviceFunc(callee, "time", "wallNow") {
				return true
			}
		}
	}
	return false
}

func afterAllocation(a *ssa.Alloc) []ssa.Instruction {
	for i, inst := range a.Block().Instrs {
		if inst == a {
			return a.Block().Instrs[i+1:]
		}
	}
	return nil
}

// uintptr fields must not become conservative roots merely because their
// enclosing value now uses frame storage. Pointees keep their own layouts.
func resultFrameType(t types.Type) bool {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return u.Kind() != types.Uintptr
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if !resultFrameType(u.Field(i).Type()) {
				return false
			}
		}
	case *types.Array:
		return resultFrameType(u.Elem())
	}
	return true
}

func (p *program) prepareResultCells(funcs []*ssa.Function) {
	if p.intrinsics {
		return
	}
	candidates := make(map[*ssa.Function]*resultCellPlan)
	for _, fn := range funcs {
		if p.suspends[fn] || resultFunctionSuspends(fn) || len(fn.FreeVars) != 0 || fn.Recover != nil || fn.Signature.Results().Len() != 1 {
			continue
		}
		t := fn.Signature.Results().At(0).Type()
		if !aggregate(t) || !resultFrameType(t) {
			continue
		}
		n := p.layout.Size(t)
		if n <= 0 || n > maxTempBytes {
			continue
		}
		plan := &resultCellPlan{size: n, allocs: make(map[*ssa.Alloc]bool), loads: make(map[*ssa.UnOp]bool), tails: make(map[*ssa.Call]*ssa.Function)}
		valid, returns := true, 0
		for _, block := range fn.Blocks {
			for _, inst := range block.Instrs {
				if _, deferCall := inst.(*ssa.Defer); deferCall {
					valid = false
				}
				r, ok := inst.(*ssa.Return)
				if !ok {
					continue
				}
				returns++
				v := r.Results[0]
				if refs := v.Referrers(); refs == nil || len(*refs) != 1 {
					valid = false
					continue
				}
				switch x := v.(type) {
				case *ssa.UnOp:
					// A struct or array read via an arbitrary address is
					// a snapshot too. Copy it directly into the result cell.
					if _, local := x.X.(*ssa.Alloc); !local && x.Op == token.MUL && pointerFree(t) {
						switch t.Underlying().(type) {
						case *types.Struct, *types.Array:
							if plan.copies == nil {
								plan.copies = make(map[*ssa.UnOp]bool)
							}
							plan.copies[x] = true
							continue
						}
					}
					a, ok := x.X.(*ssa.Alloc)
					if !ok || x.Op != token.MUL || a.Heap {
						valid = false
						continue
					}
					tail := afterAllocation(a)
					load := initializedStruct(a, tail)
					if load != x {
						valid = false
						continue
					}
					if p.wrapperInit(a, tail) != nil {
						valid = false
						continue
					}
					plan.allocs[a], plan.loads[x] = true, true
				case *ssa.Call:
					target := x.Call.StaticCallee()
					if target == nil || !types.Identical(target.Signature.Results().At(0).Type(), t) {
						valid = false
						continue
					}
					plan.tails[x] = target
				default:
					valid = false
				}
			}
		}
		if valid && returns > 0 {
			candidates[fn] = plan
		}
	}
	// A tail cycle without a materializing constructor is not a useful seed.
	available := make(map[*ssa.Function]*resultCellPlan)
	for changed := true; changed; {
		changed = false
		for _, fn := range funcs {
			plan := candidates[fn]
			if plan == nil || available[fn] != nil {
				continue
			}
			ready := true
			for _, target := range plan.tails {
				if available[target] == nil {
					ready = false
					break
				}
			}
			if ready {
				available[fn] = plan
				changed = true
			}
		}
	}
	used := make(map[*ssa.Function]bool)
	for _, fn := range funcs {
		if p.suspends[fn] {
			continue
		}
		for _, block := range fn.Blocks {
			for _, inst := range block.Instrs {
				call, ok := inst.(*ssa.Call)
				if !ok || available[call.Call.StaticCallee()] == nil {
					continue
				}
				budget := 96
				if confinedSnapshot(call, &budget, make(map[ssa.Value]bool)) {
					used[call.Call.StaticCallee()] = true
				}
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for fn := range used {
			for _, target := range available[fn].tails {
				if !used[target] {
					used[target] = true
					changed = true
				}
			}
		}
	}
	p.resultCells = make(map[*ssa.Function]*resultCellPlan)
	for _, fn := range funcs {
		if used[fn] {
			p.resultCells[fn] = available[fn]
			p.resultCellOrder = append(p.resultCellOrder, fn)
		}
	}
}

func (e *emitter) matchResultCall(call *ssa.Call) {
	if e.intrinsics || e.resultPlan != nil && e.resultPlan.tails[call] != nil {
		return
	}
	plan := e.resultCells[call.Call.StaticCallee()]
	if plan == nil || plan.size > maxTempBytes-e.frameBytes {
		return
	}
	budget := 96
	if !confinedSnapshot(call, &budget, make(map[ssa.Value]bool)) {
		return
	}
	if e.resultCalls == nil {
		e.resultCalls = make(map[*ssa.Call]resultFrameCell)
	}
	e.frameBytes += (plan.size + 3) &^ 3
	e.resultCalls[call] = resultFrameCell{e.frameBytes, plan.size}
}

func (e *emitter) resultCellWrapper(fn *ssa.Function, plan *resultCellPlan) error {
	e.fn = fn
	if e.guest {
		e.Code.Op(wasm.GlobalGet, dataBase)
		e.helper("nonnull")
		e.Code.Op(wasm.Drop)
	}
	for _, param := range fn.Params {
		t, err := e.localRepresentation(param.Type())
		if err != nil {
			return err
		}
		id := len(e.Params)
		e.addRoot(id, param.Type())
		e.Params = append(e.Params, t)
	}
	e.Results = []byte{wasm.I32}
	if e.roots.bytes > 0 {
		e.frame = e.scratch()
		e.enterFrame(e.roots.bytes)
	}
	if e.guest {
		e.caller = e.scratch()
		e.i32(runtime.Owner)
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.local(wasm.LocalSet, e.caller)
		e.i32(runtime.Owner)
		e.Code.Op(wasm.GlobalGet, dataBase)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
	for i, param := range fn.Params {
		if reference(param.Type()) || isFunc(param.Type()) || narrow(param.Type()) {
			e.local(wasm.LocalGet, i)
			e.normalize(param.Type())
			e.set(i)
		}
	}
	e.drainGoexit()
	e.i32(plan.size)
	e.helper("alloc")
	out := e.scratch()
	e.local(wasm.LocalSet, out)
	for i := range fn.Params {
		e.local(wasm.LocalGet, i)
	}
	e.local(wasm.LocalGet, out)
	e.Code.Op(wasm.Call)
	e.Code.Index(plan.index)
	if e.roots.bytes > 0 {
		e.i32(runtime.ShadowTop)
		e.local(wasm.LocalGet, e.frame)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
	if e.guest {
		e.i32(runtime.Owner)
		e.local(wasm.LocalGet, e.caller)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
	// The private entry handles its own faults; a successful call leaves the
	// destination pointer on the stack for the wrapper's return.
	e.Code.Op(wasm.End)
	return nil
}

func (e *emitter) dropRoot(id int) {
	if slot, ok := e.resultRootSlots[id]; ok {
		e.tempAddress(-slot.offset)
		e.i32(0)
		e.i32(slot.size)
		e.Code.Fill()
	}
	// Clear the register as well as its shadow slot. Suspension can
	// spill the register to a heap frame before it is written again.
	e.local(wasm.LocalGet, e.frame)
	e.i32(0)
	e.local(wasm.LocalTee, id)
	e.Code.Mem(wasm.I32Store, 2, e.roots.offset(id))
}
