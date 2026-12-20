package codegen

import (
	"crypto/sha256"
	"encoding/binary"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Both offsets refer to the relocatable literal pool. Register nodes before
// descending through their fields so recursive types form a finite graph.
type typeRecord struct {
	info, desc int
	boxed      bool
}

func (e *emitter) typeStorage(n int) int {
	if e.literals == nil {
		e.literal(nil)
	}
	off := len(e.module.Data)
	e.module.Data = append(e.module.Data, make([]byte, (n+7)&^7)...)
	return ^off
}

func (e *emitter) metaWord(off, value int) {
	binary.LittleEndian.PutUint32(e.module.Data[^off:], uint32(value))
}

// Static literal addresses become absolute once the data layout is complete.
// Resolve them in the encoder input so a large type graph does not generate
// a store instruction sequence for every edge in the start function.
type staticRef struct{ off, target int }

func (e *emitter) metaRef(off, target int) {
	if !e.guest && off < 0 && target < 0 {
		e.staticRefs = append(e.staticRefs, staticRef{off, target})
		return
	}
	// Guests relocate every time they attach to a host.
	init := emitter{program: e.program}
	init.address(off)
	init.address(target)
	init.Code.Mem(wasm.I32Store, 2, 0)
	e.typeInit = append(e.typeInit, init.Code...)
}

func (e *emitter) metaString(off int, s string) {
	if len(s) > 0 {
		e.metaRef(off, e.literal([]byte(s)))
		e.metaWord(off-4, len(s))
	}
}

func (e *emitter) metaSlice(off, n, stride int) int {
	if n == 0 {
		return 0
	}
	a := e.typeStorage(n * stride)
	e.metaRef(off, a)
	e.metaWord(off-4, n)
	e.metaWord(off-8, n)
	return a
}

func (e *emitter) metaDescriptor(t types.Type, r *typeRecord, boxed bool) error {
	// TypeOf((*[N]T)(nil)).Elem() needs the array's layout even if its
	// allocation would exceed the heap limit. Describing it does not copy
	// a value. Keep the ordinary storage checks on actual value operations.
	var k byte
	if elem, size := largeHeapArray(t); elem != nil {
		if _, err := e.storageSize(elem); err != nil {
			return err
		}
		k = wasm.I32
		e.metaWord(r.info-4, size)
	} else {
		var err error
		k, err = e.representation(t)
		if err != nil {
			return err
		}
		e.metaWord(r.info-4, abi.Size(t))
	}
	var methods []*types.Selection
	if boxed {
		methods = e.interfaceMethods(t)
	}
	// Keep the ABI of the descriptor itself unchanged. A prefix lets
	// reflect recover the type node without scanning a variable method set.
	prefix := e.typeStorage(8 + 20 + 16*len(methods))
	r.desc = prefix - 8
	r.boxed = boxed
	e.metaWord(prefix, 0x52545950)
	e.rtypeRef(prefix-4, r.info)
	e.metaRef(r.info, r.desc)
	init := emitter{program: e.program}
	if err := init.writeDescriptor(t, k, methods, func() { init.address(r.desc) }); err != nil {
		return err
	}
	e.typeInit = append(e.typeInit, init.Code...)
	return nil
}

func typeText(t types.Type) string {
	t = types.Unalias(t)
	switch u := t.(type) {
	case *types.Pointer:
		return "*" + typeText(u.Elem())
	case *types.Slice:
		return "[]" + typeText(u.Elem())
	case *types.Map:
		return "map[" + typeText(u.Key()) + "]" + typeText(u.Elem())
	case *types.Struct:
		if u.NumFields() == 0 {
			return "struct {}"
		}
		fields := make([]string, u.NumFields())
		for i := range fields {
			f := u.Field(i)
			fields[i] = typeText(f.Type())
			if !f.Embedded() {
				fields[i] = f.Name() + " " + fields[i]
			}
			if u.Tag(i) != "" {
				fields[i] += " " + strconv.Quote(u.Tag(i))
			}
		}
		return "struct { " + strings.Join(fields, "; ") + " }"
	case *types.Signature:
		tuple := func(t *types.Tuple, variadic bool) string {
			items := make([]string, t.Len())
			for i := range items {
				items[i] = typeText(t.At(i).Type())
			}
			if variadic {
				last := len(items) - 1
				items[last] = "..." + strings.TrimPrefix(items[last], "[]")
			}
			return "(" + strings.Join(items, ", ") + ")"
		}
		text := "func" + tuple(u.Params(), u.Variadic())
		switch u.Results().Len() {
		case 0:
			return text
		case 1:
			return text + " " + typeText(u.Results().At(0).Type())
		}
		return text + " " + tuple(u.Results(), false)
	case *types.Basic:
		if u.Kind() == types.Uint8 {
			return "uint8"
		}
		if u.Kind() == types.Int32 {
			return "int32"
		}
	case *types.Interface:
		if u.Empty() {
			return "interface {}"
		}
		methods := make([]string, u.NumMethods())
		for i := range methods {
			m := u.Method(i)
			methods[i] = m.Name() + strings.TrimPrefix(typeText(m.Type()), "func")
		}
		return "interface { " + strings.Join(methods, "; ") + " }"
	}
	return types.TypeString(t, func(p *types.Package) string { return p.Name() })
}

// Local type names in a type argument carry the declaration's ordinal,
// counted in source order throughout the package, excluding aliases and
// type parameters. The runtime strips that suffix from the outer type.
func localTypeOrdinal(obj *types.TypeName) int {
	n := 0
	var count func(*types.Scope)
	count = func(s *types.Scope) {
		for _, name := range s.Names() {
			t, ok := s.Lookup(name).(*types.TypeName)
			if ok && t.Pos() <= obj.Pos() && !t.IsAlias() {
				if _, ok := t.Type().(*types.Named); ok {
					n++
				}
			}
		}
		for i := range s.NumChildren() {
			count(s.Child(i))
		}
	}
	pkg := obj.Pkg().Scope()
	for i := range pkg.NumChildren() {
		count(pkg.Child(i))
	}
	return n
}

func (e *emitter) reflectName(t types.Type, argument bool) string {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return typeText(t)
	}
	obj := n.Origin().Obj()
	local := obj.Parent() != obj.Pkg().Scope()
	name := obj.Pkg().Name() + "." + obj.Name()
	// The SSA builder clones types local to instantiated functions. Go
	// includes the enclosing function arguments before the type arguments.
	var implicit, explicit []string
	if local && obj.Parent() == nil {
		for f := e.fn; f != nil; f = f.Parent() {
			body := f.Syntax()
			if body == nil || obj.Pos() < body.Pos() || obj.Pos() > body.End() {
				continue
			}
			for _, a := range f.TypeArgs() {
				implicit = append(implicit, e.reflectName(a, true))
			}
			if len(implicit) > 0 {
				break
			}
		}
	}
	for i := range n.TypeArgs().Len() {
		explicit = append(explicit, e.reflectName(n.TypeArgs().At(i), true))
	}
	if len(implicit)+len(explicit) > 0 {
		name += "[" + strings.Join(implicit, ",")
		if len(implicit) > 0 && len(explicit) > 0 {
			name += ";"
		}
		name += strings.Join(explicit, ",") + "]"
	}
	if local && argument {
		name += "·" + strconv.Itoa(localTypeOrdinal(obj))
	}
	return name
}

// Layout matches rtype and field in the bundled reflect package. Use the
// same target Sizes and canonical type key as unsafe and type assertions.
func (e *emitter) reflectType(t types.Type, boxed bool) (*typeRecord, error) {
	t = types.Unalias(t)
	boxed = boxed || e.reflectedValues[t] && !types.IsInterface(t)
	if ptr, ok := t.(*types.Pointer); ok && e.wantPointers {
		if named, ok := types.Unalias(ptr.Elem()).(*types.Named); ok && e.reflectedValues[named] && !types.IsInterface(named) {
			boxed = true
		}
	}
	k := interfaceKey{emitter: e}
	k.typ(t)
	if r := e.reflection[k.String()]; r != nil {
		if boxed && !r.boxed {
			if err := e.metaDescriptor(t, r, true); err != nil {
				return nil, err
			}
		}
		return r, nil
	}
	base := e.typeStorage(136)
	r := &typeRecord{info: base}
	e.reflection[k.String()] = r
	if e.reflectList != 0 {
		init := emitter{program: e.program}
		init.address(base - 128)
		init.address(e.reflectList)
		init.Code.Mem(wasm.I32Load, 2, 0)
		init.Code.Mem(wasm.I32Store, 2, 0)
		init.address(e.reflectList)
		init.address(base)
		init.Code.Mem(wasm.I32Store, 2, 0)
		e.typeInit = append(e.typeInit, init.Code...)
		// Make the anonymous counterpart of a named composite available
		// even if only its named form occurs in source.
		if n, ok := t.(*types.Named); ok {
			switch n.Underlying().(type) {
			case *types.Map, *types.Struct, *types.Array, *types.Slice, *types.Chan, *types.Signature:
				if _, err := e.reflectType(n.Underlying(), false); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := e.metaDescriptor(t, r, boxed); err != nil {
		return nil, err
	}
	pkgPath := func(p *types.Package) string {
		if p == nil {
			return ""
		}
		if p == e.root.Pkg && k.path(p) == p.Path() {
			return p.Name()
		}
		return k.path(p)
	}
	var err error
	child := func(at int, t types.Type) {
		if err != nil {
			return
		}
		var c *typeRecord
		c, err = e.reflectType(t, false)
		if err == nil {
			e.rtypeRef(at, c.info)
		}
	}
	e.metaWord(base-8, int(abi.Sizes.Alignof(t)))
	text := e.reflectName(t, false)
	e.metaString(base-20, text)
	if n, ok := t.(*types.Named); ok {
		name := n.Obj().Name()
		if i := strings.IndexByte(text, '['); i >= 0 {
			name += text[i:]
		}
		e.metaString(base-28, name)
		e.metaString(base-36, pkgPath(n.Obj().Pkg()))
	} else if _, ok := t.(*types.Basic); ok {
		if isUnsafePointer(t) {
			e.metaString(base-28, "Pointer")
			e.metaString(base-36, "unsafe")
		} else {
			e.metaString(base-28, text)
		}
	}
	flags := 0
	if aggregate(t) {
		flags |= 1
	}
	if types.Comparable(t) {
		flags |= 2
		init := emitter{program: e.program}
		init.address(base - 116)
		if err := init.mapKeyKind(t); err != nil {
			return nil, err
		}
		init.Code.Mem(wasm.I32Store, 2, 0)
		e.typeInit = append(e.typeInit, init.Code...)
	}
	var kind reflect.Kind
	switch u := t.Underlying().(type) {
	case *types.Basic:
		kind = reflect.Kind(u.Kind())
		if isString(t) {
			kind = reflect.String
		}
		if isUnsafePointer(t) {
			kind = reflect.UnsafePointer
		}
	case *types.Array:
		kind = reflect.Array
		child(base-44, u.Elem())
		e.metaWord(base-52, int(u.Len()))
	case *types.Slice:
		kind = reflect.Slice
		child(base-44, u.Elem())
	case *types.Pointer:
		kind = reflect.Pointer
		child(base-44, u.Elem())
	case *types.Interface:
		kind = reflect.Interface
	case *types.Map:
		kind = reflect.Map
		child(base-44, u.Elem())
		child(base-48, u.Key())
	case *types.Chan:
		kind = reflect.Chan
		child(base-44, u.Elem())
		d := reflect.BothDir
		if u.Dir() == types.SendOnly {
			d = reflect.SendDir
		}
		if u.Dir() == types.RecvOnly {
			d = reflect.RecvDir
		}
		e.metaWord(base-52, int(d))
	case *types.Struct:
		kind = reflect.Struct
		fields := e.metaSlice(base-56, u.NumFields(), 36)
		for i := range u.NumFields() {
			f := u.Field(i)
			off := fields - 36*i
			e.metaString(off, f.Name())
			child(off-8, f.Type())
			e.metaString(off-12, u.Tag(i))
			if !f.Exported() {
				e.metaString(off-20, pkgPath(f.Pkg()))
			}
			e.metaWord(off-28, abi.FieldOffset(u, i))
			if f.Embedded() {
				e.metaWord(off-32, 1)
			}
		}
	case *types.Signature:
		kind = reflect.Func
		if err := e.bindReflectCall(base, u); err != nil {
			return nil, err
		}
		if u.Variadic() {
			flags |= 4
		}
		for j, tuple := range []*types.Tuple{u.Params(), u.Results()} {
			arr := e.metaSlice(base-68-12*j, tuple.Len(), 4)
			for i := range tuple.Len() {
				child(arr-4*i, tuple.At(i).Type())
			}
		}
	}
	e.metaWord(base-12, int(kind))
	e.metaWord(base-16, flags)
	if err != nil {
		return nil, err
	}
	// The underlying key governs assignment between a named and an
	// unnamed type. It still preserves the identities of nested names.
	init := emitter{program: e.program}
	init.address(base - 120)
	init.typeID(t.Underlying())
	init.Code.Mem(wasm.I64Store, 3, 0)
	e.typeInit = append(e.typeInit, init.Code...)
	if u, ok := t.(*types.Pointer); ok {
		el, err := e.reflectType(u.Elem(), false)
		if err != nil {
			return nil, err
		}
		e.rtypeRef(el.info-112, base)
	} else if e.wantPointers {
		child(base-112, types.NewPointer(t))
	}
	methods := e.interfaceMethods(t)
	a := e.metaSlice(base-92, len(methods), 40)
	for i, sel := range methods {
		pos := a - 40*i
		m := sel.Obj().(*types.Func)
		init := emitter{program: e.program}
		init.address(pos)
		init.methodID(m)
		init.Code.Mem(wasm.I64Store, 3, 0)
		e.typeInit = append(e.typeInit, init.Code...)
		e.metaString(pos-8, m.Name())
		if !m.Exported() {
			e.metaString(pos-16, pkgPath(m.Pkg()))
		}
		e.metaWord(pos-28, i)
		if !e.wantMethods {
			continue
		}
		sig := sel.Type().(*types.Signature)
		params := sig.Params()
		child(pos-32, types.NewSignatureType(nil, nil, nil, params, sig.Results(), sig.Variadic()))
		if kind != reflect.Interface {
			args := []*types.Var{types.NewParam(0, nil, "", t)}
			for i := range params.Len() {
				args = append(args, params.At(i))
			}
			params = types.NewTuple(args...)
		}
		child(pos-24, types.NewSignatureType(nil, nil, nil, params, sig.Results(), sig.Variadic()))
	}
	return r, err
}

// Values reachable through exported fields and collection elements can
// become interface receivers through reflect.Value.Interface, even when
// there is no direct SSA MakeInterface for the element itself.
func (p *program) retainReflected(t types.Type, add func(*ssa.Function)) {
	t = types.Unalias(t)
	if p.reflectedValues[t] || types.IsInterface(t) {
		return
	}
	if p.guest {
		receiver := t
		if ptr, ok := t.(*types.Pointer); ok {
			receiver = types.Unalias(ptr.Elem())
		}
		if n, ok := receiver.(*types.Named); ok && n.Obj().Pkg() != nil && p.linkedPath(n.Obj().Pkg().Path()) {
			return
		}
	}
	p.reflectedValues[t] = true
	// A pointer produced by reflect.New or Addr can invoke both value
	// and pointer methods, including synthetic receiver wrappers.
	if n, ok := t.(*types.Named); ok {
		for _, sel := range p.interfaceMethods(types.NewPointer(n)) {
			add(p.methodValue(sel))
		}
	}
	for _, sel := range p.interfaceMethods(t) {
		if _, name := p.importedAdapter(sel); name == "" {
			add(p.methodValue(sel))
		}
	}
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i := range u.NumFields() {
			if u.Field(i).Exported() {
				p.retainReflected(u.Field(i).Type(), add)
			}
		}
	case *types.Pointer:
		p.retainReflected(u.Elem(), add)
	case *types.Array:
		p.retainReflected(u.Elem(), add)
	case *types.Slice:
		p.retainReflected(u.Elem(), add)
	case *types.Map:
		p.retainReflected(u.Key(), add)
		p.retainReflected(u.Elem(), add)
	}
}

// The host can reflect on types only the guest knows about. Propagate
// the host's actual requirements independently of guest code reachability.
const (
	reflectShared uint8 = 1 << iota
	reflectPointers
	reflectMethods
	reflectInvoke
	reflectMake
)

func (p *program) hostReflection(funcs []*ssa.Function) uint8 {
	var flags uint8
	for _, fn := range funcs {
		if fn.Pkg == nil || fn.Pkg.Pkg.Path() != "reflect" {
			continue
		}
		flags |= reflectShared
		switch fn.Name() {
		case "callReflect":
			flags |= reflectInvoke
		case "MakeFunc":
			flags |= reflectMake
		}
	}
	if flags != 0 {
		if p.wantPointers {
			flags |= reflectPointers
		}
		if p.wantMethods {
			flags |= reflectMethods
		}
	}
	return flags
}

// Track only *rtype references. Each module owns its descriptors, method
// handles and static type list for its lifetime.
func (e *emitter) rtypeRef(off, target int) {
	e.metaRef(off, target)
	if e.guest && e.reflectFlags != 0 {
		e.reflectEdges = append(e.reflectEdges, ^off)
	}
}

// reflect.Type equality requires the same *rtype address. Store the host's
// immutable type nodes in an open-addressed table keyed by descriptor ID.
// Guest links carry only the relocations to resolve on every attach, never
// host addresses, so recompiling the host cannot invalidate their offsets.
func (p *program) prepareTypeDirectory() {
	if p.reflectFlags == 0 || len(p.reflection) == 0 {
		return
	}
	e := emitter{program: p}
	if p.guest {
		if len(p.reflectEdges) == 0 {
			return
		}
		p.typeDirectory = e.typeStorage(4 * len(p.reflectEdges))
		for i, off := range p.reflectEdges {
			e.metaWord(p.typeDirectory-4*i, off)
		}
		return
	}
	size := 1
	for size < 2*len(p.reflection) {
		size *= 2
	}
	mask := size - 1
	slots := make([]bool, size)
	p.typeDirectory = e.typeStorage(4 + 4*size)
	e.metaWord(p.typeDirectory, mask)
	for _, key := range slices.Sorted(maps.Keys(p.reflection)) {
		hash := sha256.Sum256([]byte(key))
		i := int(binary.LittleEndian.Uint32(hash[:4])) & mask
		for slots[i] {
			i = (i + 1) & mask
		}
		slots[i] = true
		e.metaRef(p.typeDirectory-4-4*i, p.reflection[key].info)
	}
}
