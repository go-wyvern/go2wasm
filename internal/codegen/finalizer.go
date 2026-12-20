package codegen

import (
	"fmt"
	"go/types"
	"maps"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Both pointer and callback have i32 representation. Check their concrete
// Go signatures before reusing the func(unsafe.Pointer) task trampoline.
func (e *emitter) bindFinalizer(c *ssa.CallCommon, fn *ssa.Function) error {
	x, ok := c.Args[0].(*ssa.MakeInterface)
	if !ok {
		return fmt.Errorf("runtime.SetFinalizer requires a concrete pointer")
	}
	if _, ok := x.X.Type().Underlying().(*types.Pointer); !ok {
		return fmt.Errorf("runtime.SetFinalizer requires a pointer")
	}
	if err := e.load(c.Args[0]); err != nil {
		return err
	}
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.Code.Mem(wasm.I32Load, 2, 0)
	if n, ok := c.Args[1].(*ssa.Const); ok && n.IsNil() {
		e.i32(0)
	} else {
		f, ok := c.Args[1].(*ssa.MakeInterface)
		if !ok {
			return fmt.Errorf("runtime.SetFinalizer requires a concrete function")
		}
		sig, ok := f.X.Type().Underlying().(*types.Signature)
		if !ok || sig.Params().Len() != 1 || sig.Results().Len() != 0 || !types.Identical(sig.Params().At(0).Type(), x.X.Type()) {
			return fmt.Errorf("runtime.SetFinalizer requires func(%s)", x.X.Type())
		}
		if err := e.load(c.Args[1]); err != nil {
			return err
		}
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.Code.Mem(wasm.I32Load, 2, 0)
	}
	e.Code.Op(wasm.Call)
	e.Code.Index(e.indices[fn.Pkg.Func("bindFinalizer")])
	return nil
}

// Normally the conservative stack keeps references until function return.
// When heap lifetimes are observable, clear dead reference registers after
// their last use. Include all Phi inputs at merge points, which keeps them
// live across loop back edges. A recover block has implicit predecessors,
// so conservatively retain roots for functions containing defer.
func (e *emitter) deadRoots(fn *ssa.Function) map[ssa.Instruction][]int {
	if (e.finalize == nil && !e.observeHeap) || fn.Recover != nil || len(e.roots) == 0 || fn.Pkg != nil && fn.Pkg.Pkg.Path() == "runtime" {
		return nil
	}
	refs := map[ssa.Value][]int{}
	for v, id := range e.locals {
		if _, ok := e.roots[id]; ok {
			refs[v] = []int{id}
		}
	}
	for v, ids := range e.tuples {
		for _, id := range ids {
			if _, ok := e.roots[id]; ok {
				refs[v] = append(refs[v], id)
			}
		}
	}
	// Keep pointer operands of uintptr conversions pinned in this frame.
	// They can represent the storage behind a later unsafe call argument.
	for _, b := range fn.Blocks {
		for _, ins := range b.Instrs {
			if c, ok := ins.(*ssa.Convert); ok && c.Type().Underlying() == types.Typ[types.Uintptr] {
				delete(refs, c.X)
			}
		}
	}
	type set map[ssa.Value]bool
	liveIn := make([]set, len(fn.Blocks))
	dead := map[ssa.Instruction][]int{}
	for record := false; ; {
		changed := false
		for bi := len(fn.Blocks) - 1; bi >= 0; bi-- {
			b := fn.Blocks[bi]
			live := set{}
			for _, succ := range b.Succs {
				maps.Copy(live, liveIn[succ.Index])
			}
			for i := len(b.Instrs) - 1; i >= 0; i-- {
				ins := b.Instrs[i]
				if v, ok := ins.(ssa.Value); ok {
					if record && len(refs[v]) > 0 && !live[v] {
						dead[ins] = append(dead[ins], refs[v]...)
					}
					delete(live, v)
				}
				var ops [6]*ssa.Value
				for _, op := range ins.Operands(ops[:0]) {
					// Omitted operands (for example, the high index of
					// a slice expression) have no register or shadow root.
					if op == nil || *op == nil {
						continue
					}
					v := *op
					if len(refs[v]) == 0 || live[v] {
						continue
					}
					if _, phi := ins.(*ssa.Phi); record && !phi {
						dead[ins] = append(dead[ins], refs[v]...)
					}
					live[v] = true
				}
			}
			if !maps.Equal(live, liveIn[bi]) {
				liveIn[bi] = live
				changed = true
			}
		}
		if record {
			return dead
		}
		record = !changed
	}
}
