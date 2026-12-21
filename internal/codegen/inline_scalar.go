package codegen

import "golang.org/x/tools/go/ssa"

// Fuse a pure scalar operation into its single use in the same block.
// The operation has no memory reads, allocation or faults to reorder. Stop
// before a suspension: retrying a call must use its original saved operands.
// Unlike general inlining, this neither duplicates work nor grows the code.
func (e *emitter) findInlineScalars(fn *ssa.Function) {
	for _, block := range fn.Blocks {
		positions := make(map[ssa.Instruction]int, len(block.Instrs))
		barriers := make([]int, len(block.Instrs)+1)
		for i, ins := range block.Instrs {
			positions[ins] = i
			barriers[i+1] = barriers[i]
			_, drain := ins.(*ssa.RunDefers)
			if e.canSuspend(ins) || drain {
				barriers[i+1]++
			}
		}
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
			at, present := positions[next]
			if !present || at <= i || barriers[at+1] != barriers[i+1] {
				continue
			}
			switch next.(type) {
			case *ssa.Phi, *ssa.RunDefers:
				continue
			}
			if e.inlineScalars == nil {
				e.inlineScalars = make(map[ssa.Value]bool)
			}
			e.inlineScalars[value] = true
		}
	}
}
