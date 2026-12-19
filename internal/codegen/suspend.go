package codegen

import (
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// An indirect call or an external host method can lead to a wait. Propagate
// this fact to callers, including mutually recursive components.
func (p *program) findSuspensions(funcs []*ssa.Function) {
	p.suspends = make(map[*ssa.Function]bool)
	callers := map[*ssa.Function][]*ssa.Function{}
	var pending []*ssa.Function
	mark := func(f *ssa.Function) {
		if !p.suspends[f] {
			p.suspends[f] = true
			pending = append(pending, f)
		}
	}
	for _, fn := range funcs {
		for _, b := range fn.Blocks {
			for _, i := range b.Instrs {
				call, ok := i.(*ssa.Call)
				if !ok {
					continue
				}
				switch f := call.Call.Value.(type) {
				case *ssa.Builtin:
				case *ssa.Function:
					callers[f] = append(callers[f], fn)
					if f.Blocks == nil && f.Pkg != nil {
						path := f.Pkg.Pkg.Path()
						if path == p.hostPath || path == frontend.EventPath && f.Name() == "Wait" {
							mark(f)
						}
					}
				default:
					mark(fn)
				}
			}
		}
	}
	for len(pending) > 0 {
		for _, parent := range callers[pending[0]] {
			mark(parent)
		}
		pending = pending[1:]
	}
}

func (e *emitter) canSuspend(i ssa.Instruction) bool {
	c, ok := i.(*ssa.Call)
	if !ok || e.suspends == nil {
		return false
	}
	switch f := c.Call.Value.(type) {
	case *ssa.Builtin:
		return false
	case *ssa.Function:
		return e.suspends[f]
	default:
		return true
	}
}

func (e *emitter) phase(phase int) {
	e.i32(runtime.Phase)
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.i32(phase)
	e.Code.Op(wasm.I32Eq, wasm.If, wasm.Empty)
}

func (e *emitter) restore() {
	e.phase(runtime.Resuming)
	ptr := e.scratch()
	e.helper("popFrame")
	e.local(wasm.LocalTee, ptr)
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.local(wasm.LocalSet, e.pc)
	for i, k := range e.live {
		op, _, align := slotOps(k)
		e.local(wasm.LocalGet, ptr)
		e.Code.Mem(op, align, 8+i*8)
		e.set(i)
	}
	e.Code.Op(wasm.End)
}

func (e *emitter) unwind(pc int) {
	e.phase(runtime.Yielding)
	e.i32(8 + 8*len(e.live))
	e.i32(pc)
	e.helper("pushFrame")
	ptr := e.scratch()
	e.local(wasm.LocalSet, ptr)
	for i, k := range e.live {
		_, op, align := slotOps(k)
		e.local(wasm.LocalGet, ptr)
		e.local(wasm.LocalGet, i)
		e.Code.Mem(op, align, 8+i*8)
	}
	e.leaveFrame()
	for _, t := range e.Results {
		switch t {
		case wasm.F32:
			e.Code.Op(wasm.F32Const, 0, 0, 0, 0)
		case wasm.F64:
			e.Code.Op(wasm.F64Const, 0, 0, 0, 0, 0, 0, 0, 0)
		default:
			e.integer(t, 0)
		}
	}
	e.Code.Op(wasm.Return, wasm.End)
}

func (e *emitter) leaveFrame() {
	if e.guest {
		e.i32(runtime.Owner)
		e.local(wasm.LocalGet, e.caller)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
	if len(e.roots) > 0 {
		e.i32(runtime.ShadowTop)
		e.local(wasm.LocalGet, e.frame)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
}
