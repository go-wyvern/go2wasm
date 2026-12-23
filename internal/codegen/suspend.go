package codegen

import (
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Some channel operations require the runtime but cannot block.
func usesScheduler(i ssa.Instruction) bool {
	switch x := i.(type) {
	case *ssa.MakeChan:
		return true
	case ssa.CallInstruction:
		c := x.Common()
		if b, ok := c.Value.(*ssa.Builtin); ok {
			return b.Name() == "close"
		}
		f := c.StaticCallee()
		if f != nil && f.Pkg != nil && f.Pkg.Pkg.Path() == "reflect" {
			switch f.Name() {
			case "makeChan", "closeChan", "selectChannels":
				return true
			}
		}
		return runtimeHelperName(f) == "gosched"
	}
	return blocksTask(i)
}

func blocksTask(i ssa.Instruction) bool {
	switch x := i.(type) {
	case *ssa.Send, *ssa.Select:
		// A polling select can yield at a scheduler safe point even
		// when it has a default case.
		return true
	case *ssa.UnOp:
		return x.Op == token.ARROW
	}
	return false
}

// Indirect calls and unknown external host methods can lead to a wait. Reuse
// proven host effects when available, then propagate waits through callers,
// including mutually recursive components.
func (p *program) findSuspensions(funcs []*ssa.Function) {
	p.suspends = make(map[*ssa.Function]bool)
	p.deferSites = make(map[*ssa.Function][]*ssa.Defer)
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
				if blocksTask(i) {
					mark(fn)
				}
				caller := fn
				var c *ssa.CallCommon
				switch call := i.(type) {
				case *ssa.Defer:
					c = &call.Call
					// A range-over-function yield closure registers on its
					// enclosing function's stack. That owner will make the call.
					caller = deferOwner(call)
					p.deferSites[caller] = append(p.deferSites[caller], call)
				case *ssa.Call:
					c = &call.Call
				default:
					continue
				}

				if _, ok := c.Value.(*ssa.Builtin); ok {
					continue
				}
				f := c.StaticCallee()
				if f == nil {
					mark(caller)
					continue
				}
				callers[f] = append(callers[f], caller)
				// Keep every reverse edge, but look up external effects only
				// once per callee. They are independent of the call site.
				if len(callers[f]) > 1 {
					continue
				}
				if p.guest && p.sharedFunction(f) {
					waits, known := p.sharedSuspend(p.functionName(f))
					if !known || waits {
						mark(f)
					}
					continue
				}
				if f.Blocks == nil && f.Pkg != nil {
					path := f.Pkg.Pkg.Path()
					// A bodyless math intrinsic lowers directly to a scalar
					// instruction even when its package is shared.
					if _, imported := p.indices[f]; !imported && mathInstructions[path][f.Name()] != 0 {
						continue
					}
					if p.hostPath != "" && (path == p.hostPath || p.sharedPackage(path)) || path == frontend.EventPath && f.Name() == "Wait" ||
						path == "reflect" && f.Name() == "selectChannels" || runtimeHelperName(f) == "gosched" {
						mark(f)
					}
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

func (p *program) exportSuspensions() map[string]bool {
	effects := make(map[string]bool, len(p.exports))
	for fn, name := range p.exports {
		if name != "" {
			effects[name] = p.suspends[fn]
		}
	}
	return effects
}

func (e *emitter) canSuspend(i ssa.Instruction) bool {
	if e.suspends == nil {
		return false
	}
	if c, ok := i.(*ssa.Call); ok {
		return e.callSuspends(&c.Call)
	}
	return blocksTask(i)
}

func (e *emitter) callSuspends(c *ssa.CallCommon) bool {
	if _, ok := c.Value.(*ssa.Builtin); ok {
		return false
	}
	fn := c.StaticCallee()
	return fn == nil || e.suspends[fn]
}

func (e *emitter) phase(phase int) {
	e.i32(runtime.Phase)
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.i32(phase)
	e.Code.Op(wasm.I32Eq, wasm.If, wasm.Empty)
}

type savedLocal struct {
	id   int
	kind byte
}

// A suspension retries the blocking instruction. Only a value used outside
// the uninterrupted part of the block that defined it can survive a retry.
// Keep operands of the blocking instruction itself, loop-carried values,
// captured arguments and the emitter's defer/recover state. In particular,
// avoid spilling every short-lived SSA temporary at every recursive call.
func (e *emitter) savedLocals(fn *ssa.Function) []savedLocal {
	saved := e.live[:0]
	e.ephemeral = resizeBodyBuffer(e.ephemeral, len(e.Params)+len(e.Locals))
	ephemeral := e.ephemeral
	clear(ephemeral)
	for _, block := range fn.Blocks {
		// Most suspension-free spans are short. Search their SSA uses
		// directly and build an index only when a span becomes long.
		end := len(block.Instrs)
		var local map[ssa.Instruction]bool
		for i := len(block.Instrs) - 1; i >= 0; i-- {
			ins := block.Instrs[i]
			if v, ok := ins.(ssa.Value); ok && v.Referrers() != nil {
				confined := true
				for _, use := range *v.Referrers() {
					if _, phi := use.(*ssa.Phi); phi || !withinRegion(block.Instrs, i+1, end, local, use) {
						confined = false
						break
					}
					// deadRoots pins the pointer through the enclosing call. Its
					// conversion is the last explicit use, even across retries.
					if c, ok := use.(*ssa.Convert); ok && c.Type().Underlying() == types.Typ[types.Uintptr] && isUnsafePointer(c.X.Type()) {
						confined = false
						break
					}
				}
				if confined {
					if id, ok := e.locals[v]; ok {
						ephemeral[id] = true
					}
					for _, id := range e.tuples[v] {
						ephemeral[id] = true
					}
				}
			}
			_, drain := ins.(*ssa.RunDefers)
			if e.canSuspend(ins) || drain {
				end = i
				local = nil
			} else if local != nil {
				local[ins] = true
			} else if end-i > 32 {
				local = make(map[ssa.Instruction]bool, end-i)
				for j := i; j < end; j++ {
					local[block.Instrs[j]] = true
				}
			}
		}
	}
	for i, kind := range e.Params {
		saved = append(saved, savedLocal{i, kind})
	}
	for j, kind := range e.Locals {
		if i := j + len(e.Params); !ephemeral[i] {
			saved = append(saved, savedLocal{i, kind})
		}
	}
	return saved
}

func (e *emitter) restore() {
	e.phase(runtime.Resuming)
	ptr := e.scratch()
	e.helper("popFrame")
	e.local(wasm.LocalTee, ptr)
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.local(wasm.LocalSet, e.pc)
	// A resumed activation may occupy a different part of the shadow
	// stack. Restore private string iterators by value and rebase their
	// locals. No Go code can hold an alias to an iterator.
	if e.frameBytes != 0 {
		e.tempAddress(-e.frameBytes)
		e.local(wasm.LocalGet, ptr)
		e.i32(8 + 8*len(e.live))
		e.Code.Op(wasm.I32Add)
		e.i32(e.frameBytes)
		e.Code.Copy()
	}
	for i, k := range e.live {
		if slot, ok := e.resultRootSlots[k.id]; ok {
			e.tempAddress(-slot.offset)
			e.set(k.id)
			continue
		}
		op, _, align := slotOps(k.kind)
		e.local(wasm.LocalGet, ptr)
		e.Code.Mem(op, align, 8+i*8)
		e.set(k.id)
	}
	// The runtime may cache this frame for the next suspension. Clear
	// its old roots once copied. The first word now links the spare list.
	e.local(wasm.LocalGet, ptr)
	e.i32(4)
	e.Code.Op(wasm.I32Add)
	e.i32(0)
	e.i32(4 + 8*len(e.live) + e.frameBytes)
	e.Code.Fill()
	e.Code.Op(wasm.End)
}

func (e *emitter) unwind(pc int) {
	e.phase(runtime.Yielding)
	e.i32(pc)
	e.local(wasm.LocalSet, e.pc)
	// Exit the phase test, remaining case blocks and dispatch loop.
	e.Code.Op(wasm.Br)
	e.Code.Index(e.cases - e.current + 1)
	e.Code.Op(wasm.End)
}

// Every suspension point saves the same locals. Emit the spill sequence
// once per function, even if hundreds of different calls can suspend.
func (e *emitter) saveFrame() {
	e.i32(8 + 8*len(e.live) + e.frameBytes)
	e.local(wasm.LocalGet, e.pc)
	e.helper("pushFrame")
	ptr := e.scratch()
	e.local(wasm.LocalSet, ptr)
	for i, k := range e.live {
		if _, ok := e.resultRootSlots[k.id]; ok {
			continue
		}
		_, op, align := slotOps(k.kind)
		e.local(wasm.LocalGet, ptr)
		e.local(wasm.LocalGet, k.id)
		e.Code.Mem(op, align, 8+i*8)
	}
	if e.frameBytes != 0 {
		e.local(wasm.LocalGet, ptr)
		e.i32(8 + 8*len(e.live))
		e.Code.Op(wasm.I32Add)
		e.tempAddress(-e.frameBytes)
		e.i32(e.frameBytes)
		e.Code.Copy()
	}
	e.leaveFrame()
	e.zeroReturn()
}

func (e *emitter) zeroReturn() {
	e.zeroValues(e.Results)
	e.Code.Op(wasm.Return)
}

func (e *emitter) zeroValues(kinds []byte) {
	for _, t := range kinds {
		switch t {
		case wasm.F32:
			e.Code.Op(wasm.F32Const, 0, 0, 0, 0)
		case wasm.F64:
			e.Code.Op(wasm.F64Const, 0, 0, 0, 0, 0, 0, 0, 0)
		default:
			e.integer(t, 0)
		}
	}
}

func (e *emitter) leaveFrame() {
	if e.handles() {
		e.handlers(-1)
	}
	if e.guest {
		e.i32(runtime.Owner)
		e.local(wasm.LocalGet, e.caller)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
	if e.traced {
		e.leaveTrace()
	}
	if e.roots.bytes > 0 || e.traced || e.tempSize > 0 {
		e.i32(runtime.ShadowTop)
		e.local(wasm.LocalGet, e.frame)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
}
