package codegen

import (
	"fmt"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// A single backward target can be a Wasm loop label. No edge from
// the prefix may skip over the label into the body, since those inner
// labels would not be visible yet.
func directLoopHeader(fn *ssa.Function) int {
	header, prefixMax := -1, 0
	for _, b := range fn.Blocks {
		for _, to := range b.Succs {
			if to.Index <= b.Index {
				if header != -1 && header != to.Index {
					return -1
				}
				header = to.Index
			}
		}
	}
	for _, b := range fn.Blocks {
		if b.Index >= header {
			break
		}
		for _, to := range b.Succs {
			prefixMax = max(prefixMax, to.Index)
		}
	}
	if prefixMax > header {
		return -1
	}
	return header
}

func (e *emitter) blocks(fn *ssa.Function) error {
	e.dead = e.deadRoots(fn)
	// Split a block immediately before each potentially suspending call.
	// The resume PC retries only the innermost call at each stack depth.
	e.starts = make([]int, len(fn.Blocks))
	dispatch := e.handles() || e.suspends[fn]
	for _, b := range fn.Blocks {
		for _, to := range b.Succs {
			if to.Index <= b.Index {
				dispatch = true
			}
		}
		e.starts[b.Index] = e.cases
		e.cases++
		for _, i := range b.Instrs {
			_, drain := i.(*ssa.RunDefers)
			if e.canSuspend(i) || (drain && e.handles()) {
				e.cases++
			}
		}
	}
	if e.handles() {
		// Put shared fault paths inside the dispatch loop, immediately
		// before the defer drain. A deferred call itself still needs to
		// pop its own registration before restarting the drain.
		if len(e.Locals) >= 16 {
			e.faultBase = e.cases
			e.cases += deferFaultCount
		}
		e.drain = e.cases
		e.cases += 1 + len(e.sites)
	}
	n := e.cases
	body := len(e.Code)
	e.exitDepth = n - 1 // forward labels still enclosing the first case
	header := -1
	if dispatch && !e.handles() && !e.suspends[fn] && n == len(fn.Blocks) {
		header = directLoopHeader(fn)
	}
	e.directLoop = header >= 0
	if e.directLoop {
		e.exitDepth = header
		for range header {
			e.Code.Op(wasm.Block, wasm.Empty)
		}
	} else if dispatch {
		e.exitDepth++ // dispatch loop
		if e.suspends[fn] {
			e.exitDepth++ // suspension exit
		}
		// Only backward edges, suspension and defer need a re-entry point.
		// Keep all cycles interruptible via the dispatch loop. The initial
		// pc selects entry block 0, unless restore sets a resume pc.
		e.pc = len(e.Params) + len(e.Locals)
		e.Locals = append(e.Locals, wasm.I32)
		if e.suspends[fn] {
			e.restore()
			e.Code.Op(wasm.Block, wasm.Empty) // shared suspension exit
		}
		e.Code.Op(wasm.Loop, wasm.Empty)
		for range n {
			e.Code.Op(wasm.Block, wasm.Empty)
		}
		// The initial entry is always block zero. Only loop backs,
		// deferred returns and resumed calls need the dispatch table.
		e.local(wasm.LocalGet, e.pc)
		e.Code.Op(wasm.I32Eqz, wasm.BrIf, 0)
		e.local(wasm.LocalGet, e.pc)
		e.Code.Op(wasm.BrTable)
		e.Code.Index(n)
		for i := range n {
			e.Code.Index(i)
		}
		e.Code.Index(0) // default (pc only receives valid block indices)
	} else {
		// Enter the first block directly. Each later block has one label
		// immediately before it, just like the dispatched cases.
		for range n - 1 {
			e.Code.Op(wasm.Block, wasm.Empty)
		}
	}
	for _, block := range fn.Blocks {
		e.tracedPC = 0 // predecessors may arrive with different source PCs
		e.firstChecked = nil
		clear(e.checkedPointers)
		if dispatch && !e.directLoop || block.Index != 0 {
			e.Code.Op(wasm.End)
		}
		if block.Index == header {
			e.exitDepth = n
			e.Code.Op(wasm.Loop, wasm.Empty)
			for range n - header - 1 {
				e.Code.Op(wasm.Block, wasm.Empty)
			}
		}
		e.current = e.starts[block.Index]
		for i := 0; i < len(block.Instrs); i++ {
			inst := block.Instrs[i]
			split := e.canSuspend(inst)
			if split {
				e.Code.Op(wasm.End)
				e.current++
				e.tracedPC = 0 // resumption rebuilds the shadow trace frame
			}
			if err := e.instruction(block, inst); err != nil {
				return fmt.Errorf("block %d, %s: %w", block.Index, inst, err)
			}
			e.faultGuard()
			if alloc, ok := inst.(*ssa.Alloc); ok {
				skip, err := e.copyTable(alloc)
				if err != nil {
					return err
				}
				i += skip
			}
			if split {
				e.unwind(e.current)
			}
			if call, ok := inst.(*ssa.Call); ok {
				if _, builtin := call.Call.Value.(*ssa.Builtin); !builtin && !e.identityWrapper(call) && !e.scalarWrapper(call) {
					e.checkCall()
				}
			}
			for _, id := range e.dead[inst] {
				e.dropRoot(id)
			}
			if _, drain := inst.(*ssa.RunDefers); drain && e.handles() {
				e.Code.Op(wasm.End)
				e.current++
				e.tracedPC = 0
			}
		}
	}
	if e.handles() {
		if err := e.deferCases(); err != nil {
			return err
		}
	}
	if dispatch {
		e.Code.Op(wasm.End, wasm.Unreachable)
		if e.suspends[fn] {
			e.Code.Op(wasm.End)
			e.saveFrame()
		}
	}
	if err := e.emitFaultExits(body); err != nil {
		return err
	}
	e.Code.Op(wasm.End) // end function
	return nil
}

// edge implements parallel Phi copies by stacking every source before writing
// any destination. This also handles cycles like a,b = b,a on a back edge.
func (e *emitter) edge(from, to *ssa.BasicBlock, extra int) error {
	pred := slices.Index(to.Preds, from)
	count := 0
	for _, inst := range to.Instrs {
		phi, ok := inst.(*ssa.Phi)
		if !ok {
			break
		}
		if err := e.load(phi.Edges[pred]); err != nil {
			return err
		}
		count++
	}
	for i := count - 1; i >= 0; i-- {
		phi := to.Instrs[i].(*ssa.Phi)
		e.set(e.locals[phi])
	}
	for _, id := range e.edgeDrops[[2]int{from.Index, to.Index}] {
		e.dropRoot(id)
	}
	// Jump directly to a forward label. Its depth counts the intervening
	// cases (including suspension points) and any enclosing conditional.
	target := e.starts[to.Index]
	if extra == 0 && target == e.current+1 && len(e.dead[from.Instrs[len(from.Instrs)-1]]) == 0 {
		// The next case is reached by closing the innermost block.
		return nil
	}
	if target > e.current {
		e.Code.Op(wasm.Br)
		e.Code.Index(target - e.current - 1 + extra)
	} else if e.directLoop {
		e.Code.Op(wasm.Br)
		e.Code.Index(e.cases - 1 - e.current + extra)
	} else {
		e.i32(target)
		e.jumpPC(extra)
	}
	return nil
}

func (e *emitter) branch(block *ssa.BasicBlock, cond ssa.Value) error {
	if cond == nil {
		return e.edge(block, block.Succs[0], 0)
	}
	if err := e.load(cond); err != nil {
		return err
	}
	yes, no := block.Succs[0], block.Succs[1]
	if e.starts[yes.Index] == e.current+1 {
		e.Code.Op(wasm.I32Eqz)
		yes, no = no, yes
	}
	// A forward edge with no Phi copies or cleanup can use br_if
	// directly. All other cases need the conditional body.
	target := e.starts[yes.Index]
	_, phi := yes.Instrs[0].(*ssa.Phi)
	if target > e.current && !phi && len(e.edgeDrops[[2]int{block.Index, yes.Index}]) == 0 {
		e.Code.Op(wasm.BrIf)
		e.Code.Index(target - e.current - 1)
	} else {
		e.Code.Op(wasm.If, wasm.Empty)
		if err := e.edge(block, yes, 1); err != nil {
			return err
		}
		e.Code.Op(wasm.End)
	}
	return e.edge(block, no, 0)
}
