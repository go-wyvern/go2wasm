package codegen

import (
	"fmt"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func (e *emitter) blocks(fn *ssa.Function) error {
	n := len(fn.Blocks)
	dispatch := n > 1 || len(fn.Blocks[0].Succs) > 0
	if dispatch {
		// A loop around nested blocks handles arbitrary CFGs, including goto.
		// The zero-initialized pc selects entry block 0. br_table exits i+1
		// nested blocks to reach the code for block i.
		e.pc = len(e.Params) + len(e.Locals)
		e.Locals = append(e.Locals, wasm.I32)
		e.Code.Op(wasm.Loop, wasm.Empty)
		for range n {
			e.Code.Op(wasm.Block, wasm.Empty)
		}
		e.local(wasm.LocalGet, e.pc)
		e.Code.Op(wasm.BrTable)
		e.Code.Index(n)
		for i := range n {
			e.Code.Index(i)
		}
		e.Code.Index(0) // default (pc only receives valid block indices)
	}
	for _, block := range fn.Blocks {
		if dispatch {
			e.Code.Op(wasm.End)
		}
		for _, inst := range block.Instrs {
			if err := e.instruction(block, inst); err != nil {
				return fmt.Errorf("block %d, %s: %w", block.Index, inst, err)
			}
		}
	}
	if dispatch {
		e.Code.Op(wasm.End, wasm.Unreachable)
	}
	e.Code.Op(wasm.End) // end function
	return nil
}

// edge implements parallel Phi copies by stacking every source before writing
// any destination. This also handles cycles like a,b = b,a on a back edge.
func (e *emitter) edge(from, to *ssa.BasicBlock) error {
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
		e.local(wasm.LocalSet, e.locals[phi])
	}
	e.Code.Op(wasm.I32Const)
	e.Code.Int(int64(to.Index))
	e.local(wasm.LocalSet, e.pc)
	return nil
}

// branch updates the program counter before returning to the dispatch loop.
// An unconditional jump has a single successor and a nil condition.
func (e *emitter) branch(block *ssa.BasicBlock, cond ssa.Value) error {
	if cond != nil {
		if err := e.load(cond); err != nil {
			return err
		}
		e.Code.Op(wasm.If, wasm.Empty)
	}
	if err := e.edge(block, block.Succs[0]); err != nil {
		return err
	}
	if cond != nil {
		e.Code.Op(wasm.Else)
		if err := e.edge(block, block.Succs[1]); err != nil {
			return err
		}
		e.Code.Op(wasm.End)
	}
	e.Code.Op(wasm.Br)
	e.Code.Index(len(block.Parent().Blocks) - 1 - block.Index)
	return nil
}
