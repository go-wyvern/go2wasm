package codegen

import (
	"fmt"
	"go/types"
	"maps"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Go ignores a finalizer's results, but Wasm indirect calls require an
// exact signature. Reserve one adapter per distinct return shape before
// assigning indices to any user functions.
func (p *program) reserveFinalizer(c *ssa.CallCommon) error {
	f, ok := c.Args[1].(*ssa.MakeInterface)
	if !ok {
		return nil
	}
	sig, ok := f.X.Type().Underlying().(*types.Signature)
	if !ok || sig.Results().Len() == 0 || sig.Params().Len() != 1 {
		return nil
	}
	typ, err := p.signature(sig)
	if err != nil {
		return err
	}
	if p.finalizerShapes == nil {
		p.finalizerShapes = make(map[string]wasm.Function)
	}
	p.finalizerShapes[reflectShape(typ)] = typ
	return nil
}

func (p *program) prepareFinalizers() {
	if len(p.finalizerShapes) == 0 {
		return
	}
	p.finalizerAdapters = make(map[string]int)
	for _, key := range slices.Sorted(maps.Keys(p.finalizerShapes)) {
		typ := p.finalizerShapes[key]
		e := emitter{program: p}
		e.Params = []byte{wasm.I32}
		e.local(wasm.LocalGet, 0)
		// The environment captures the callback's interface, keeping a
		// closure and any captures alive until its final invocation.
		e.word(runtime.Environment)
		e.Code.Mem(wasm.I32Load, 2, 8)
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.reflectIndirect(typ)
		for range typ.Results {
			e.Code.Op(wasm.Drop)
		}
		e.Code.Op(wasm.End)
		p.finalizerAdapters[key] = len(p.module.Imports) + len(p.module.Functions)
		p.module.Functions = append(p.module.Functions, e.Function)
	}
}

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
		if !ok || sig.Params().Len() != 1 || !types.Identical(sig.Params().At(0).Type(), x.X.Type()) {
			return fmt.Errorf("runtime.SetFinalizer requires func(%s)", x.X.Type())
		}
		if err := e.load(c.Args[1]); err != nil {
			return err
		}
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.Code.Mem(wasm.I32Load, 2, 0)
		if sig.Results().Len() != 0 {
			typ, err := e.signature(sig)
			if err != nil {
				return err
			}
			id, ok := e.finalizerAdapters[reflectShape(typ)]
			if !ok {
				return fmt.Errorf("missing finalizer adapter for %s", sig)
			}
			e.Code.Op(wasm.If, wasm.I32)
			if err := e.environment(c.Args[1:], func() error { return e.tableHandle(id) }); err != nil {
				return err
			}
			e.Code.Op(wasm.Else)
			e.i32(0)
			e.Code.Op(wasm.End)
		}
	}
	e.Code.Op(wasm.Call)
	e.Code.Index(e.indices[fn.Pkg.Func("bindFinalizer")])
	return nil
}

// Normally the conservative stack keeps references until function return.
// When heap lifetimes are observable, clear dead reference registers after
// their last use. Phi inputs remain live until the parallel edge copies.
// A recover block has implicit predecessors, so keep references used in
// that block pinned even on instructions without explicit panic edges.
func (e *emitter) deadRoots(fn *ssa.Function) map[ssa.Instruction][]int {
	if (e.finalize == nil && !e.observeHeap) || len(e.roots) == 0 || fn.Pkg != nil && fn.Pkg.Pkg.Path() == "runtime" {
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
	if fn.Recover != nil {
		for _, ins := range fn.Recover.Instrs {
			for _, op := range ins.Operands(nil) {
				if op != nil && *op != nil {
					delete(refs, *op)
				}
			}
		}
	}
	// A pointer converted to uintptr in a call expression must survive
	// through the call. Other uses (pointer arithmetic, assembly helpers)
	// still conservatively pin the operand for the whole frame.
	pins := map[ssa.Instruction][]ssa.Value{}
	for _, b := range fn.Blocks {
		for _, ins := range b.Instrs {
			c, ok := ins.(*ssa.Convert)
			if !ok || c.Type().Underlying() != types.Typ[types.Uintptr] || len(refs[c.X]) == 0 {
				continue
			}
			for _, use := range *c.Referrers() {
				if _, ok := use.(*ssa.Call); !ok {
					delete(refs, c.X)
					break
				}
				pins[use] = append(pins[use], c.X)
			}
		}
	}
	type set map[ssa.Value]bool
	// A Phi reads one operand on each predecessor edge. Propagating
	// all operands through the successor makes unrelated paths retain
	// and then clear registers that were never assigned on those paths.
	phiOut := make([]set, len(fn.Blocks))
	for _, b := range fn.Blocks {
		for _, ins := range b.Instrs {
			phi, ok := ins.(*ssa.Phi)
			if !ok {
				break
			}
			for i, v := range phi.Edges {
				if len(refs[v]) == 0 {
					continue
				}
				pred := b.Preds[i].Index
				if phiOut[pred] == nil {
					phiOut[pred] = set{}
				}
				phiOut[pred][v] = true
			}
		}
	}
	liveIn := make([]set, len(fn.Blocks))
	liveOut := func(b *ssa.BasicBlock) set {
		live := set{}
		maps.Copy(live, phiOut[b.Index])
		for _, succ := range b.Succs {
			maps.Copy(live, liveIn[succ.Index])
		}
		return live
	}
	dead := map[ssa.Instruction][]int{}
	for record := false; ; {
		changed := false
		for bi := len(fn.Blocks) - 1; bi >= 0; bi-- {
			b := fn.Blocks[bi]
			live := liveOut(b)
			for i := len(b.Instrs) - 1; i >= 0; i-- {
				ins := b.Instrs[i]
				if v, ok := ins.(ssa.Value); ok {
					if record && len(refs[v]) > 0 && !live[v] {
						dead[ins] = append(dead[ins], refs[v]...)
					}
					delete(live, v)
				}
				if _, phi := ins.(*ssa.Phi); phi {
					continue
				}
				for _, ptr := range pins[ins] {
					if len(refs[ptr]) == 0 || live[ptr] {
						continue
					}
					if record {
						dead[ins] = append(dead[ins], refs[ptr]...)
					}
					live[ptr] = true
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
					if record {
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
			// The last use of a value may occur on just one successor.
			// Drop it on the other edge even though no instruction in that
			// block explicitly consumes it.
			e.edgeDrops = make(map[[2]int][]int)
			for _, b := range fn.Blocks {
				if len(b.Succs) < 2 && len(phiOut[b.Index]) == 0 {
					continue
				}
				out := liveOut(b)
				for _, succ := range b.Succs {
					var drops []int
					for v := range out {
						// Parallel Phi copies have already replaced loop-carried
						// destinations. Never clear the new value on a back edge.
						if phi, ok := v.(*ssa.Phi); ok && phi.Block() == succ {
							continue
						}
						if !liveIn[succ.Index][v] {
							drops = append(drops, refs[v]...)
						}
					}
					if len(drops) > 0 {
						slices.Sort(drops)
						e.edgeDrops[[2]int{b.Index, succ.Index}] = drops
					}
				}
			}
			return dead
		}
		record = !changed
	}
}

// A direct callee mirrors its parameters before its first allocation.
// Release dead pointer arguments in the calling frame at that boundary,
// so a callee dropping its last reference can collect the object. Keep
// the Wasm locals intact until return because a suspension retries the call.
func (e *emitter) transferRoots(call *ssa.Call) {
	for _, id := range e.dead[call] {
		for _, v := range call.Call.Args {
			if x, ok := e.locals[v]; ok && x == id {
				e.local(wasm.LocalGet, e.frame)
				e.i32(0)
				e.Code.Mem(wasm.I32Store, 2, e.roots[id])
				break
			}
		}
	}
}
