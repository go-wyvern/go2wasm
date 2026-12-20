package codegen

import (
	"fmt"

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

func (e *emitter) makeClosure(x *ssa.MakeClosure) error {
	fn, ok := x.Fn.(*ssa.Function)
	if !ok {
		return fmt.Errorf("invalid closure %s", x)
	}
	return e.environment(x.Bindings, func() error { return e.rawCallback(fn) })
}

func (e *emitter) environment(bindings []ssa.Value, handle func() error) error {
	env := e.scratch()
	e.i32(8 + 8*len(bindings))
	e.helper("alloc")
	e.local(wasm.LocalTee, env)
	if err := handle(); err != nil {
		return err
	}
	e.Code.Mem(wasm.I32Store, 2, 0)
	for i, v := range bindings {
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
