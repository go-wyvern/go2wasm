//go:build ignore

package types

// methodProof remembers the last successful check of a wide interface.
// A method found one embedding deep on an imported type stays unambiguous
// when the same types are embedded again and nothing shadows its name.
// Recheck direct and deeper methods, including recursive promotion, with
// the normal checker. A single entry bounds storage for unrelated types.
type methodProof struct {
	target    *Interface
	pointer   bool
	fields    []embeddedReceiver
	inherited map[string]bool
	remaining []*Func
}

type embeddedReceiver struct {
	named   *Named
	pointer bool
}

func (p *methodProof) record(m *Func, obj Object, index []int, pkg *Package) {
	if f, ok := obj.(*Func); ok && len(index) == 2 && f.pkg != nil && f.pkg != pkg {
		p.inherited[m.name] = true
	} else {
		p.remaining = append(p.remaining, m)
	}
}

// Ignore field order only for non-embedded fields. Compare named objects
// by identity, never by spelling, including after generic instantiation.
func (p *methodProof) matches(n *Named, s *Struct) bool {
	i := 0
	for _, f := range s.fields {
		if p.inherited[f.name] {
			return false
		}
		if f.embedded {
			base, ptr := deref(f.typ)
			if i == len(p.fields) || p.fields[i].named != asNamed(base) || p.fields[i].pointer != ptr {
				return false
			}
			i++
		}
	}
	if i != len(p.fields) {
		return false
	}
	for _, m := range n.methods {
		if p.inherited[m.name] {
			return false
		}
	}
	return true
}

func (check *Checker) implementsMethods(V, T Type, target *Interface, constraint bool, cause *string) bool {
	// Only package-level declarations are stable while checking bodies.
	// Keep inference, type sets, nil checkers and invalid types on the
	// original path. Never turn error recovery into a positive proof.
	if check == nil || check.sig == nil || constraint || target.NumMethods() < 16 {
		return check.hasAllMethods(V, T, true, Identical, cause)
	}
	base, ptr := deref(V)
	n := asNamed(base)
	if n == nil || n.obj.pkg != check.pkg || n.obj.parent != check.pkg.scope || n.TypeParams().Len() != 0 {
		return check.hasAllMethods(V, T, true, Identical, cause)
	}
	s, ok := n.Underlying().(*Struct)
	if !ok {
		return check.hasAllMethods(V, T, true, Identical, cause)
	}
	if p := check.promoted; p != nil && p.target == target && p.pointer == ptr && p.matches(n, s) {
		m, _ := check.missingMethodList(V, T, true, Identical, cause, p.remaining, nil)
		return m == nil || hasInvalidEmbeddedFields(V, nil)
	}
	var fields []embeddedReceiver
	for _, f := range s.fields {
		if f.embedded {
			t, isPtr := deref(f.typ)
			b := asNamed(t)
			if b == nil || b == n {
				return check.hasAllMethods(V, T, true, Identical, cause)
			}
			fields = append(fields, embeddedReceiver{b, isPtr})
		}
	}
	if len(fields) == 0 {
		return check.hasAllMethods(V, T, true, Identical, cause)
	}
	methods := target.typeSet().methods
	p := &methodProof{target: target, pointer: ptr, fields: fields, inherited: make(map[string]bool, len(methods))}
	m, _ := check.missingMethodList(V, T, true, Identical, cause, methods, p)
	if m != nil {
		return hasInvalidEmbeddedFields(V, nil)
	}
	if len(p.inherited) != 0 {
		check.promoted = p
	}
	return true
}

// A checker may process additional files later. Only cache successful
// selections in bodies, after package-level methods have been collected.
type selectorKey struct {
	base             *Named
	name             string
	ptr, addressable bool
}

type selectorHit struct {
	obj      Object
	index    []int
	indirect bool
}

func (check *Checker) lookupSelector(t Type, addressable bool, name string) (Object, []int, bool) {
	base, ptr := deref(t)
	n, _ := base.(*Named)
	if check.sig == nil || n == nil || n.obj.pkg == nil || n.obj.parent != n.obj.pkg.scope || n.TypeParams().Len() != 0 || !ptr && n != t {
		return lookupFieldOrMethod(t, addressable, check.pkg, name, false)
	}
	key := selectorKey{n, name, ptr, addressable}
	if h, ok := check.selectors[key]; ok {
		return h.obj, h.index, h.indirect
	}
	obj, index, indirect := lookupFieldOrMethod(t, addressable, check.pkg, name, false)
	if obj != nil {
		if check.selectors == nil {
			check.selectors = make(map[selectorKey]selectorHit)
		}
		check.selectors[key] = selectorHit{obj, index, indirect}
	}
	return obj, index, indirect
}
