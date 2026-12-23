package codegen

import (
	"go/types"
	"slices"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/linker"
)

// Match the SSA method cache: distinct *T objects for the same named T
// share a set. Do not fold instantiations or named pointer types by name.
type methodReceiver struct {
	typ     types.Type
	pointer bool
}

func receiverKeyFor(t types.Type) methodReceiver {
	t = types.Unalias(t)
	if ptr, ok := t.(*types.Pointer); ok {
		if n, ok := types.Unalias(ptr.Elem()).(*types.Named); ok {
			return methodReceiver{n, true}
		}
	}
	return methodReceiver{typ: t}
}

type dispatchSet struct {
	// Only local selections need SSA wrappers or reflection trampolines.
	// all additionally includes host copies, represented by the selection
	// on the exact embedded prefix used to compute the receiver adjustment.
	local, all []*types.Selection
	// Runs refer to all, in method order. Each run has a single receiver
	// adjustment and consecutive slots in one immutable host descriptor.
	runs []promotionRun
}

type promotionRun struct {
	start, count int
	source       *sharedAncestor
}

func (p *program) methodsFor(t types.Type) *dispatchSet {
	key := receiverKeyFor(t)
	if set := p.interfaceMethodSets[key]; set != nil {
		return set
	}
	set := new(dispatchSet)
	if !p.promotedMethods(key, set) {
		set.all = interfaceMethods(p.root.Prog.MethodSets.MethodSet(t))
		set.local = set.all
	}
	if p.interfaceMethodSets == nil {
		p.interfaceMethodSets = make(map[methodReceiver]*dispatchSet)
	}
	p.interfaceMethodSets[key] = set
	return set
}

// Compute promotion, ambiguity and ordering with go/types once for an
// embedded prefix. Non-embedded fields after the prefix affect shadowing
// but cannot change offsets along any path through it.
type embeddedMethods struct {
	prefix           *types.Struct
	values, pointers promotions
}

type promotion struct {
	id        string
	selection *types.Selection
	source    *sharedAncestor
	follows   bool // same path and next host slot as the previous promotion
}

type promotions struct {
	methods []promotion
	runs    int // before adding or shadowing any methods
}

func (p *program) promotions(t types.Type) promotions {
	e := emitter{program: p}
	methods := interfaceMethods(types.NewMethodSet(t))
	list := make([]promotion, len(methods))
	runs := 0
	for i, sel := range methods {
		list[i] = promotion{id: sel.Obj().Id(), selection: sel}
		if p.hasImportedAdapter(sel) {
			if a := e.firstSharedAncestor(sel); a != nil {
				list[i].source = a
				if i > 0 {
					prev := &list[i-1]
					b := prev.source
					list[i].follows = b != nil && b.records == a.records && b.index+1 == a.index &&
						slices.Equal(prev.selection.Index()[:b.depth], sel.Index()[:a.depth])
				}
				if !list[i].follows {
					runs++
				}
			}
		}
	}
	return promotions{list, runs}
}

func (p *program) embeddedPrefix(st *types.Struct) *embeddedMethods {
	if st.NumFields() == 0 || !st.Field(0).Embedded() {
		return nil
	}
	n, ok := types.Unalias(st.Field(0).Type()).(*types.Named)
	if !ok || n.Obj().Pkg() == nil || !p.sharedPackage(n.Obj().Pkg().Path()) {
		return nil
	}
	count := 1
	for i := 1; i < st.NumFields(); i++ {
		if st.Field(i).Embedded() {
			if i != count {
				return nil
			}
			count++
		}
	}
outer:
	for _, prev := range p.embeddings[n] {
		if prev.prefix.NumFields() != count {
			continue
		}
		for i := range count {
			a, b := prev.prefix.Field(i), st.Field(i)
			if a.Id() != b.Id() || receiverKeyFor(a.Type()) != receiverKeyFor(b.Type()) {
				continue outer
			}
		}
		return prev
	}
	fields := make([]*types.Var, count)
	for i := range fields {
		fields[i] = st.Field(i)
	}
	prefix := types.NewStruct(fields, nil)
	group := &embeddedMethods{prefix: prefix, values: p.promotions(prefix), pointers: p.promotions(types.NewPointer(prefix))}
	if p.embeddings == nil {
		p.embeddings = make(map[*types.Named][]*embeddedMethods)
	}
	p.embeddings[n] = append(p.embeddings[n], group)
	return group
}

// Only immutable host entries can be shared. For every other method ask
// go/types for a selection with the actual receiver, including its SSA path.
func (p *program) promotedMethods(key methodReceiver, set *dispatchSet) bool {
	if !p.guest || p.typeMetadata < linker.TypeMetadataAncestors || len(p.sharedReflectCalls) == 0 {
		return false
	}
	n, ok := key.typ.(*types.Named)
	if !ok || n.Obj().Pkg() != p.root.Pkg || n.TypeArgs().Len() != 0 || n.TypeParams().Len() != 0 {
		return false
	}
	st, ok := n.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	group := p.embeddedPrefix(st)
	if group == nil {
		return false
	}
	inherited := group.values
	recv := types.Type(n)
	if key.pointer {
		inherited = group.pointers
		recv = types.NewPointer(n)
	}
	hidden := make(map[string]bool, st.NumFields()+n.NumMethods())
	for i := group.prefix.NumFields(); i < st.NumFields(); i++ {
		hidden[st.Field(i).Id()] = true
	}
	var direct []*types.Selection
	for i := range n.NumMethods() {
		fn := n.Method(i)
		hidden[fn.Id()] = true
		if fn.Signature().TypeParams().Len() != 0 {
			continue
		}
		if _, pointer := types.Unalias(fn.Signature().Recv().Type()).(*types.Pointer); pointer && !key.pointer {
			continue
		}
		sel, found := types.LookupSelection(recv, false, fn.Pkg(), fn.Name())
		if !found || sel.Obj() != fn {
			return false
		}
		direct = append(direct, &sel)
	}
	slices.SortFunc(direct, func(a, b *types.Selection) int { return strings.Compare(a.Obj().Id(), b.Obj().Id()) })
	all := make([]*types.Selection, 0, len(inherited.methods)+len(direct))
	var local []*types.Selection
	var next string
	if len(direct) != 0 {
		next = direct[0].Obj().Id()
	}
	runs := make([]promotionRun, 0, inherited.runs+len(direct))
	previous := -1
	for i := range inherited.methods {
		m := &inherited.methods[i]
		if hidden[m.id] {
			continue
		}
		for len(direct) > 0 && next < m.id {
			local = append(local, direct[0])
			all = append(all, direct[0])
			direct = direct[1:]
			if len(direct) != 0 {
				next = direct[0].Obj().Id()
			}
		}
		if m.source != nil {
			// A shadowed method makes a gap in the source. A direct
			// method inserted during the merge makes a gap in the target.
			n := len(runs)
			if m.follows && previous == i-1 && n != 0 && runs[n-1].start+runs[n-1].count == len(all) {
				runs[n-1].count++
			} else {
				runs = append(runs, promotionRun{len(all), 1, m.source})
			}
			previous = i
			all = append(all, m.selection)
			continue
		}
		f := m.selection.Obj()
		sel, found := types.LookupSelection(recv, false, f.Pkg(), f.Name())
		if !found || sel.Obj() != f {
			return false
		}
		all = append(all, &sel)
		local = append(local, &sel)
	}
	set.runs = runs
	set.all = append(all, direct...)
	set.local = append(local, direct...)
	return true
}
