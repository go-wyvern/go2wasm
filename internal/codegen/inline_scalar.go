package codegen

import "golang.org/x/tools/go/ssa"

// Fuse a pure scalar operation into its single use in the same block.
// The operation has no memory reads, allocation or faults to reorder. Stop
// before a suspension: retrying a call must use its original saved operands.
// Unlike general inlining, this neither duplicates work nor grows the code.
func (e *emitter) inlineScalar(block *ssa.BasicBlock, i int, value ssa.Value) bool {
	uses := value.Referrers()
	if uses == nil || len(*uses) != 1 {
		return false
	}
	next := (*uses)[0]
	if next.Block() != block {
		return false
	}
	if _, phi := next.(*ssa.Phi); phi {
		return false
	}
	// A single-use scalar normally feeds the next instruction.
	// Bound the scan for long expressions and keep a local on a miss.
	for _, candidate := range block.Instrs[i+1 : min(len(block.Instrs), i+33)] {
		if _, drain := candidate.(*ssa.RunDefers); drain || e.canSuspend(candidate) {
			break
		}
		if candidate == next {
			if e.inlineScalars == nil {
				e.inlineScalars = make(map[ssa.Value]bool)
			}
			e.inlineScalars[value] = true
			return true
		}
	}
	return false
}
