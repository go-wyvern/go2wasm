package codegen

import (
	"go/types"
	"golang.org/x/tools/go/ssa"
)

// Allocate a register only for the blocks on which it can be live. This also
// shares the slot used to spill that register across a suspension. The Wasm
// dispatch loop hides these disjoint lifetimes from the final local scan.
func (e *emitter) shareBlockLocals(fn *ssa.Function) {
	if e.guest || e.hostPath == "" || len(e.Locals) < 32 || len(fn.Blocks) < 2 {
		return
	}
	n := len(e.Params)
	aliases := make([]int, n+len(e.Locals))
	for _, id := range e.locals {
		aliases[id]++
	}
	type class struct {
		kind        byte
		root, spill bool
	}
	type slot struct {
		id     int
		blocks []uint64
	}
	banks := make(map[class][]slot)
	spilled := make([]bool, len(aliases))
	for _, k := range e.live {
		spilled[k.id] = true
	}
	merged := make([]bool, len(aliases))
	mask := make([]uint64, (len(fn.Blocks)+63)/64)
	var visit func(*ssa.BasicBlock)
	visit = func(b *ssa.BasicBlock) {
		word, bit := b.Index/64, uint64(1)<<(b.Index%64)
		if mask[word]&bit != 0 {
			return
		}
		mask[word] |= bit
		for _, pred := range b.Preds {
			visit(pred)
		}
	}
	assign := func(id int) int {
		_, root := e.roots[id]
		k := class{e.Locals[id-n], root, spilled[id]}
	search:
		for _, s := range banks[k] {
			for i, bits := range mask {
				if s.blocks[i]&bits != 0 {
					continue search
				}
			}
			for i, bits := range mask {
				s.blocks[i] |= bits
			}

			merged[id] = true
			delete(e.roots, id)
			return s.id
		}
		banks[k] = append(banks[k], slot{id, append([]uint64(nil), mask...)})
		return id
	}
	for _, b := range fn.Blocks {
	next:
		for _, inst := range b.Instrs {
			switch inst.(type) {
			case *ssa.Alloc, *ssa.Range:
				continue
			}
			v, ok := inst.(ssa.Value)
			if !ok {
				continue
			}
			id, ok := e.locals[v]
			tuple := e.tuples[v]
			if len(tuple) == 0 && (!ok || id < n || aliases[id] != 1 || e.stackSnapshots[v] != 0 || e.resultRootSlots[id].size != 0 || e.sliceTemps[v] != nil) {
				continue
			}
			refs := v.Referrers()
			if refs == nil {
				continue
			}
			// Walk back from each use, stopping at the definition. Whole
			// blocks include delayed operand loads and retries of yielding calls.
			clear(mask)
			mask[b.Index/64] = 1 << (b.Index % 64)
			for _, ref := range *refs {
				if ref.Block() == nil || ref.Block() == fn.Recover {
					continue next
				}
				if x, ok := ref.(*ssa.Convert); ok && x.Type().Underlying() == types.Typ[types.Uintptr] {
					continue next
				}
				if phi, ok := ref.(*ssa.Phi); ok {
					// Phi inputs are read on incoming edges.
					for i, edge := range phi.Edges {
						if edge == v {
							visit(phi.Block().Preds[i])
						}
					}
				} else {
					visit(ref.Block())
				}
			}
			if _, ok := v.(*ssa.Phi); ok {
				// Keep the destination distinct from every incoming register
				// until parallel assignments and edge cleanup have completed.
				for _, pred := range b.Preds {
					mask[pred.Index/64] |= 1 << (pred.Index % 64)
				}
			}
			if len(tuple) == 0 {
				e.locals[v] = assign(id)
			} else {
				for j, reg := range tuple {
					tuple[j] = assign(reg)
				}
			}
		}
	}
	live := e.live[:0]
	for _, k := range e.live {
		if !merged[k.id] {
			live = append(live, k)
		}
	}
	e.live = live
	offset := 0
	for id := range aliases {
		if _, ok := e.roots[id]; ok {
			e.roots[id] = offset
			offset += 4
		}
	}
}
