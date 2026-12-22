package codegen

import (
	"fmt"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func (e *emitter) temp(kind byte) int {
	id := len(e.Params) + len(e.Locals)
	e.Locals = append(e.Locals, kind)
	return id
}

// Captures and continuations keep the exact Wasm bits of an SSA value.
// Aggregates are immutable snapshots and mutable variables are shared cells.
func slotOps(kind byte) (load, store byte, align int) {
	switch kind {
	case wasm.I64:
		return wasm.I64Load, wasm.I64Store, 3
	case wasm.F32:
		return wasm.F32Load, wasm.F32Store, 2
	case wasm.F64:
		return wasm.F64Load, wasm.F64Store, 3
	default:
		return wasm.I32Load, wasm.I32Store, 2
	}
}

// Store an immutable word in the high half of each capture slot. The lower
// half points to it, so the closure ABI is unchanged. Direct loads in the
// defining function use the same register. No reader may observe the
// address and the initialization must dominate every use.
func (p *program) inlineCapture(a *ssa.Alloc, after []ssa.Instruction) bool {
	refs := *a.Referrers()
	if len(refs) < 2 || len(after) == 0 {
		return false
	}
	t := a.Type().Underlying().(*types.Pointer).Elem()
	if aggregate(t) || narrow(t) {
		return false
	}
	if k, err := p.representation(t); err != nil || k != wasm.I32 {
		return false
	}
	var init *ssa.Store
	var captured bool
	for _, use := range refs {
		switch x := use.(type) {
		case *ssa.Store:
			if init != nil || x.Addr != a || x.Val == a || x.Block() != a.Block() {
				return false
			}
			init = x
		case *ssa.UnOp:
			if x.Op != token.MUL {
				return false
			}
		case *ssa.MakeClosure:
			fn, ok := x.Fn.(*ssa.Function)
			if !ok || len(fn.FreeVars) != len(x.Bindings) {
				return false
			}
			for j, v := range x.Bindings {
				if v != a {
					continue
				}
				captured = true
				for _, read := range *fn.FreeVars[j].Referrers() {
					if u, ok := read.(*ssa.UnOp); !ok || u.Op != token.MUL {
						return false
					}
				}
			}
		default:
			return false
		}
	}
	if init == nil || !captured {
		return false
	}
	// Alloc dominates every use. An immediately following store therefore
	// also dominates uses in successor blocks, including a closure in a loop.
	if after[0] == init {
		return true
	}
	if len(refs) != 2 {
		return false
	}
	for _, i := range after[:min(len(after), 32)] {
		if i == init {
			return true
		}
		if cl, ok := i.(*ssa.MakeClosure); ok {
			for _, v := range cl.Bindings {
				if v == a {
					return false
				}
			}
		}
	}
	return false
}

func (e *emitter) makeClosure(x *ssa.MakeClosure) error {
	fn, ok := x.Fn.(*ssa.Function)
	if !ok {
		return fmt.Errorf("invalid closure %s", x)
	}
	extra := 0
	if len(*x.Referrers()) == 1 {
		if d, ok := (*x.Referrers())[0].(*ssa.Defer); ok && e.deferEnv[d] != 0 {
			extra = 8 + 8*len(callArgs(&d.Call))
		}
	}
	return e.makeEnvironment(x.Bindings, func() error { return e.rawCallback(fn) }, extra)
}

func (e *emitter) environment(bindings []ssa.Value, handle func() error) error {
	return e.makeEnvironment(bindings, handle, 0)
}

func (e *emitter) makeEnvironment(bindings []ssa.Value, handle func() error, extra int) error {
	env := e.scratch()
	e.i32(8 + 8*len(bindings) + extra)
	e.helper("alloc")
	e.local(wasm.LocalTee, env)
	if err := handle(); err != nil {
		return err
	}
	e.Code.Mem(wasm.I32Store, 2, 0)
	for i, v := range bindings {
		if a, ok := v.(*ssa.Alloc); ok && e.inlineCells[a] {
			off := 8 + i*8
			e.local(wasm.LocalGet, env)
			e.local(wasm.LocalGet, env)
			e.i32(off + 4)
			e.Code.Op(wasm.I32Add)
			e.Code.Mem(wasm.I32Store, 2, off)
			e.local(wasm.LocalGet, env)
			e.local(wasm.LocalGet, e.locals[a])
			e.Code.Mem(wasm.I32Store, 2, off+4)
			continue
		}
		e.local(wasm.LocalGet, env)
		if err := e.load(v); err != nil {
			return err
		}
		k, err := e.localRepresentation(v.Type())
		if err != nil {
			return err
		}
		_, store, align := slotOps(k)
		e.Code.Mem(store, align, 8+i*8)
	}
	e.local(wasm.LocalGet, env)
	return nil
}

// The indirect-call trampoline publishes the environment immediately
// before entering the callee. Capture references become local GC roots
// before any allocation or nested call can overwrite the scratch word.
func (e *emitter) captures(fn *ssa.Function) {
	for i, v := range fn.FreeVars {
		id := e.locals[v]
		e.capture(i, id)
	}
}

func (e *emitter) capture(i, id int) {
	op, _, align := slotOps(e.Locals[id-len(e.Params)])
	e.i32(runtime.Environment)
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.Code.Mem(op, align, 8+i*8)
	e.set(id)
}

// Evaluate function values, receivers and arguments in the submitting
// goroutine. Each launch site gets a void trampoline in the function table.
func callArgs(c *ssa.CallCommon) []ssa.Value {
	args := c.Args
	switch c.Value.(type) {
	case *ssa.Function, *ssa.Builtin:
		return args
	}
	return append([]ssa.Value{c.Value}, args...)
}

// A nil interface fails during selector evaluation in the registering
// goroutine. A nil function, in contrast, fails only when invoked.
func (e *emitter) checkReceiver(c *ssa.CallCommon) error {
	if c.IsInvoke() {
		if err := e.sliceWord(c.Value, 4); err != nil {
			return err
		}
		e.Code.Op(wasm.I32Eqz)
		e.guard(runtime.FaultNil)
	}
	return nil
}

func (e *emitter) spawn(x *ssa.Go) error {
	if err := e.checkReceiver(&x.Call); err != nil {
		return err
	}
	e.i32(0)
	e.i32(runtime.Ready)
	e.helper("enqueue")
	if err := e.environment(callArgs(&x.Call), func() error { return e.tableHandle(e.tasks[x]) }); err != nil {
		return err
	}
	e.Code.Mem(wasm.I32Store, 2, 0)
	return nil
}

// This trampoline contains a single call. The task itself roots its
// immutable arguments. Only the callee needs to save a continuation.
func (e *emitter) taskEntry(x *ssa.Go) error {
	for i, v := range callArgs(&x.Call) {
		k, err := e.localRepresentation(v.Type())
		if err != nil {
			return err
		}
		id := e.temp(k)
		e.locals[v] = id
		e.capture(i, id)
	}
	if err := e.call(&ssa.Call{Call: x.Call}); err != nil {
		return err
	}
	e.faultGuard()
	for range x.Call.Signature().Results().Len() {
		e.Code.Op(wasm.Drop)
	}
	e.Code.Op(wasm.End)
	return nil
}
