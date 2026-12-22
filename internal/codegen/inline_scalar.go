package codegen

import "golang.org/x/tools/go/ssa"

// Fuse a pure scalar operation into its single use in the same block.
// The operation has no memory reads, allocation or faults to reorder. Stop
// before a suspension: retrying a call must use its original saved operands.
// Unlike general inlining, this neither duplicates work nor grows the code.
func (e *emitter) findInlineScalars(fn *ssa.Function) {
	for _, block := range fn.Blocks {
		for i, ins := range block.Instrs {
			if i+1 == len(block.Instrs) || !tracePureScalar(ins) {
				continue
			}
			value := ins.(ssa.Value)
			uses := value.Referrers()
			if uses == nil || len(*uses) != 1 {
				continue
			}
			next := (*uses)[0]
			if next.Block() != block {
				continue
			}
			if _, phi := next.(*ssa.Phi); phi {
				continue
			}
			// A single-use scalar normally feeds the next instruction.
			// Bound the scan for long expressions and keep a local on a miss.
			found := false
			for _, candidate := range block.Instrs[i+1 : min(len(block.Instrs), i+33)] {
				_, drain := candidate.(*ssa.RunDefers)
				if drain || e.canSuspend(candidate) {
					break
				}
				if candidate == next {
					found = true
					break
				}
			}
			if !found {
				continue
			}
			if e.inlineScalars == nil {
				e.inlineScalars = make(map[ssa.Value]bool)
			}
			e.inlineScalars[value] = true
		}
	}
}
