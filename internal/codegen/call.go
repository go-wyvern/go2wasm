package codegen

import (
	"fmt"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func (e *emitter) helper(name string) {
	switch name {
	case "makeChan", "closeChan", "communicate", "index", "asArray", "subSliceInto", "appendSliceInto", "appendData", "subSlice", "subString", "makeSlice", "appendSlice", "mapSlot", "interfaceEqual", "concatString", "cloneBytes", "runesFromString", "stringFromRunes":
		e.checkFault = true
	}
	id, ok := e.helpers[name]
	if !ok {
		panic("codegen: missing runtime helper " + name)
	}
	e.Code.Op(wasm.Call)
	e.Code.Index(id)
}

func runtimeHelperName(fn *ssa.Function) string {
	if fn != nil && fn.Pkg != nil && fn.Pkg.Pkg.Path() == "runtime" {
		switch fn.Name() {
		case "forceCollect":
			return "collect"
		case "Gosched":
			return "gosched"
		}
	}
	return ""
}

// KeepAlive is a liveness barrier with an empty body. The SSA argument
// already pins the payload through this instruction, including on resume.
func keepAlive(x *ssa.Call) bool {
	fn, ok := x.Call.Value.(*ssa.Function)
	return ok && serviceFunc(fn, "runtime", "KeepAlive")
}

func (e *emitter) call(x *ssa.Call) error {
	if e.identityWrapper(x) {
		if !types.IsInterface(x.Type()) {
			return e.wrapperAddress(x.Call.Args[0])
		}
		return e.load(x.Call.Args[0])
	}
	if keepAlive(x) {
		return nil
	}
	c := x.Common()
	if b, ok := c.Value.(*ssa.Builtin); ok {
		switch b.Name() {
		case "ssa:deferstack":
			if !e.handles() {
				return fmt.Errorf("missing defer stack in %s", e.fn)
			}
			e.i32(4)
			e.helper("alloc")
			e.set(e.head)
			e.local(wasm.LocalGet, e.head)
			return nil
		case "recover":
			e.recoverValue()
			return nil
		case "panic":
			return e.raise(c.Args[0], 0, 0)
		case "ssa:wrapnilchk":
			return e.wrapNilCheck(c.Args)
		}
		return e.builtin(b.Name(), c.Args)
	}
	if c.IsInvoke() {
		return e.invoke(c)
	}
	fn, static := c.Value.(*ssa.Function)
	if !static {
		return e.indirect(c)
	}
	if e.intrinsics && fn.Blocks == nil {
		return e.intrinsic(fn.Name(), c.Args)
	}
	id, ok := e.indices[fn]
	if ok && id >= len(e.module.Imports) {
		if inner := e.mathWrapper(fn); inner != nil && len(c.Args) == len(fn.Params) {
			if handled, err := e.mathIntrinsic(inner, c.Args); handled {
				return err
			}
		}
	}
	if !ok {
		if fn.Blocks == nil && serviceFunc(fn, "time", "sampleClock") {
			// Only modules already using syscall/js may sample the host
			// clock. In particular guests never acquire a new import.
			for i, imp := range e.module.Imports {
				if imp.Module == wasm.JSModule && imp.Export == "call" {
					e.i32(20) // time sample, see web/javascript.js
					for range 4 {
						e.i32(0)
					}
					e.Code.Op(wasm.Call)
					e.Code.Index(i)
					e.Code.Op(wasm.Drop)
					break
				}
			}
			return nil
		}
		// Only the embedded reflect package may declare these private
		// primitives. User packages must provide concrete function bodies.
		if fn.Blocks == nil && fn.Pkg != nil && fn.Pkg.Pkg.Path() == "reflect" {
			switch fn.Name() {
			case "relayRecover":
				if e.fn != nil && e.permission >= 0 {
					e.i32(runtime.Recovering)
					e.local(wasm.LocalGet, e.permission)
					e.Code.Mem(wasm.I32Store, 2, 0)
				}
				return nil
			case "selectChannels":
				return e.reflectSelect(c.Args[0], c.Args[1])
			case "makeMap", "clearMap", "mapSlot", "makeChan", "closeChan":
				for i, arg := range c.Args {
					if i == 0 && (fn.Name() == "makeChan" || fn.Name() == "makeMap") {
						if fn.Name() == "makeMap" {
							if err := e.mapHint(arg); err != nil {
								return err
							}
						} else {
							if err := e.checkedCount(arg, runtime.FaultMakeChan); err != nil {
								return err
							}
						}
						continue
					}
					if err := e.load(arg); err != nil {
						return err
					}
				}
				e.helper(fn.Name())
				return nil
			}
		}
		if handled, err := e.mathIntrinsic(fn, c.Args); handled {
			return err
		}
		if fn.Pkg != nil && fn.Pkg.Pkg.Path() == frontend.EventPath {
			if err := e.load(c.Args[0]); err != nil {
				return err
			}
			switch fn.Name() {
			case "Wait":
				e.helper("waitEvent")
			case "Once", "On":
				if fn.Name() == "On" {
					e.i32(runtime.Repeat)
				} else {
					e.i32(runtime.Once)
				}
				e.helper("enqueue")
				if err := e.load(c.Args[1]); err != nil {
					return err
				}
				e.helper("nonnull")
				e.Code.Mem(wasm.I32Store, 2, 0)
			default:
				return fmt.Errorf("unsupported event operation %s", fn)
			}
			return nil
		}
		if fn.Pkg != nil && fn.Pkg.Pkg.Path() == "runtime" && fn.Name() == "Breakpoint" {
			e.Code.Op(wasm.Unreachable)
			return nil
		}
		if fn.Pkg != nil && fn.Pkg.Pkg.Path() == "runtime" {
			switch fn.Name() {
			case "SetFinalizer":
				return e.bindFinalizer(c, fn)
			case "invokeMain":
				target, ok := e.indices[e.root.Func("main")]
				if !ok {
					return fmt.Errorf("runtime entry has no main function")
				}
				e.Code.Op(wasm.Call)
				e.Code.Index(target)
				return nil
			case "traceTable":
				if e.trace == nil {
					return fmt.Errorf("missing runtime trace table")
				}
				e.address(e.trace.address)
				return nil
			case "memoryPages":
				e.Code.Op(wasm.MemorySize, 0)
				return nil
			case "forceCollect":
				e.i32(runtime.Forced)
				e.word(runtime.Forced)
				e.i32(1)
				e.Code.Op(wasm.I32Add)
				e.Code.Mem(wasm.I32Store, 2, 0)
			}
		}
		if name := runtimeHelperName(fn); name != "" {
			e.helper(name)
			if name == "collect" && e.finalize != nil {
				e.Code.Op(wasm.Call)
				e.Code.Index(e.indices[e.finalize])
			}
			return nil
		}
		return fmt.Errorf("unsupported call to %s", fn)
	}
	for _, v := range c.Args {
		if err := e.load(v); err != nil {
			return err
		}
	}
	if fn.Pkg == e.root && x.Block() != nil && fn == x.Parent() {
		e.recursive = true
	}
	if e.resultPlan != nil && e.resultPlan.tails[x] != nil {
		e.local(wasm.LocalGet, e.resultParam)
		id = e.resultCells[fn].index
	} else if slot, ok := e.resultCalls[x]; ok {
		e.tempAddress(-slot.offset)
		id = e.resultCells[fn].index
	}
	e.transferRoots(x)
	e.Code.Op(wasm.Call)
	e.Code.Index(id)
	return nil
}

// Only declarations in the private embedded runtime are lowered here.
func (e *emitter) intrinsic(name string, args []ssa.Value) error {
	// Avoid even a branch in the per-word scan for non-JS programs.
	if e.jsSweep == 0 && (name == "markJS" || name == "clearJS" || name == "sweepJS" || name == "traceGC") {
		return nil
	}
	for i, v := range args {
		if name == "zero" && i == 1 {
			e.i32(0)
		}
		if err := e.load(v); err != nil {
			return err
		}
	}
	switch name {
	case "leadingZeros":
		e.Code.Op(wasm.I32Clz)
	case "clearJS":
		e.word(runtime.StaticRoots)
		e.i32(0)
		e.i32(runtime.JSMarkBytes)
		e.Code.Fill()
	case "markJS":
		// Match the opaque, out-of-heap pointer tag in syscall/js. As
		// with Go pointers, false positives can only delay reclamation.
		// The bitmap lives directly after the static roots, so the
		// collector itself never traces these bits as pointers.
		id, addr := e.scratch(), e.scratch()
		e.i32(runtime.JSHandleTag)
		e.Code.Op(wasm.I32Sub)
		e.local(wasm.LocalTee, id)
		e.i32(runtime.JSMarkBytes * 8)
		e.Code.Op(wasm.I32LtU, wasm.If, wasm.Empty)
		e.word(runtime.StaticRoots)
		e.local(wasm.LocalGet, id)
		e.i32(3)
		e.Code.Op(wasm.I32ShrU, wasm.I32Add)
		e.local(wasm.LocalTee, addr)
		e.local(wasm.LocalGet, addr)
		e.Code.Mem(wasm.I32Load8U, 0, 0)
		e.i32(1)
		e.local(wasm.LocalGet, id)
		e.i32(7)
		e.Code.Op(wasm.I32And, wasm.I32Shl, wasm.I32Or)
		e.Code.Mem(wasm.I32Store8, 0, 0)
		e.Code.Op(wasm.End)
	case "traceGC":
		// The JS trace import immediately follows the sweep import.
		e.Code.Op(wasm.Call)
		e.Code.Index(e.jsSweep)
	case "sweepJS":
		e.word(runtime.StaticRoots)
		e.Code.Op(wasm.Call)
		e.Code.Index(e.jsSweep - 1)
	case "loadFloat":
		e.Code.Mem(wasm.F64Load, 3, 0)
	case "invokeEvent":
		e.Code.Op(wasm.CallIndirect)
		e.Code.Index(e.indices[e.root.Func("collect")])
		e.Code.Index(0)
	case "loadByte":
		e.Code.Mem(wasm.I32Load8U, 0, 0)
	case "storeByte":
		e.Code.Mem(wasm.I32Store8, 0, 0)
	case "load64":
		e.Code.Mem(wasm.I64Load, 2, 0)
	case "store64":
		e.Code.Mem(wasm.I64Store, 2, 0)
	case "load":
		e.Code.Mem(wasm.I32Load, 2, 0)
	case "store":
		e.Code.Mem(wasm.I32Store, 2, 0)
	case "pages":
		e.Code.Op(wasm.MemorySize, 0)
	case "grow":
		e.Code.Op(wasm.MemoryGrow, 0)
	case "move":
		e.Code.Copy()
	case "zero":
		e.Code.Fill()
	case "trap":
		e.Code.Op(wasm.Unreachable)
	default:
		return fmt.Errorf("unknown runtime primitive %s", name)
	}
	return nil
}
