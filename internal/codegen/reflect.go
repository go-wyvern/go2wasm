package codegen

import (
	"encoding/binary"
	"fmt"
	"go/types"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Both offsets refer to the relocatable literal pool. Register nodes before
// descending through their fields so recursive types form a finite graph.
type typeRecord struct {
	info, desc int
	boxed      bool
	external   bool
	canonical  bool
	methods    []int
}

func (e *emitter) canonicalTypeKey(t types.Type, record *typeRecord) {
	if record.external || record.canonical || e.typeMetadata < linker.TypeMetadataKeys {
		return
	}
	record.canonical = true
	key := interfaceKey{emitter: e}
	key.typ(t)
	e.metaString(record.info-e.reflectOffset(132), key.String())
	if key.local {
		init := emitter{program: e.program}
		init.address(record.info - e.reflectOffset(140))
		init.Code.Op(wasm.GlobalGet, tableBase)
		init.Code.Mem(wasm.I32Store, 2, 0)
		e.typeInit = append(e.typeInit, init.Code...)
	}
}

func (e *emitter) typeStorage(n int) int {
	if e.literals == nil {
		e.literal(nil)
	}
	// Grow the literal pool geometrically. Some large method tables are
	// entirely zero-filled until the guest copies records from its host.
	data := e.module.Data
	off := len(data)
	end := off + ((n + 7) &^ 7)
	if end > cap(data) {
		e.module.Data = make([]byte, end, max(end, 2*cap(data)))
		copy(e.module.Data, data)
	} else {
		e.module.Data = data[:end]
		clear(e.module.Data[off:])
	}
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
	// Keep guest literal relocations in store order without emitting
	// Wasm instructions only to decode them again during compaction.
	if e.guest && off < 0 && target < 0 {
		e.metadataRefs = append(e.metadataRefs, metadataRef{len(e.typeInit), ^off, ^target})
		return
	}
	code := e.Code
	e.Code = e.typeInit
	e.address(off)
	e.address(target)
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.typeInit, e.Code = e.Code, code
}

func (e *emitter) metaString(off int, s string) {
	if len(s) > 0 {
		e.metaRef(off, e.literal([]byte(s)))
		e.metaWord(off-e.layout.LenOffset(), len(s))
	}
}

func (e *emitter) metaSlice(off, n, stride int) int {
	if n == 0 {
		return 0
	}
	a := e.typeStorage(n * stride)
	e.metaRef(off, a)
	e.metaWord(off-e.layout.LenOffset(), n)
	e.metaWord(off-e.layout.CapOffset(), n)
	return a
}

func (e *emitter) metaDescriptor(t types.Type, r *typeRecord, boxed bool) error {
	// TypeOf((*[N]T)(nil)).Elem() needs the array's layout even if its
	// allocation would exceed the heap limit. Describing it does not copy
	// a value. Keep the ordinary storage checks on actual value operations.
	var k byte
	if elem, size := e.largeHeapArray(t); elem != nil {
		if _, err := e.storageSize(elem); err != nil {
			return err
		}
		k = wasm.I32
		e.metaWord(r.info-e.reflectOffset(4), size)
	} else {
		var err error
		k, err = e.representation(t)
		if err != nil {
			return err
		}
		e.metaWord(r.info-e.reflectOffset(4), e.layout.Size(t))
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
	e.metaRef(prefix-4, r.info)
	e.metaRef(r.info, r.desc)
	init := emitter{program: e.program}
	if err := init.writeDescriptor(t, k, methods, func() { init.address(r.desc) }, r.desc); err != nil {
		return err
	}
	if !e.guest && e.typeMetadata >= linker.TypeMetadataAncestors {
		for _, sel := range methods {
			fn := e.methodValue(sel)
			index, ok := e.indices[fn]
			if !ok {
				return fmt.Errorf("missing host method %v", sel)
			}
			slot := slices.Index(e.module.Declared, index)
			if slot < 0 {
				return fmt.Errorf("missing host method callback %v", sel)
			}
			r.methods = append(r.methods, slot+1)
		}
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

func (e *emitter) methodSignature(receiver types.Type, sig *types.Signature) *types.Signature {
	params := make([]*types.Var, 1, 1+sig.Params().Len())
	params[0] = types.NewParam(0, nil, "", receiver)
	for i := range sig.Params().Len() {
		params = append(params, sig.Params().At(i))
	}
	return types.NewSignatureType(nil, nil, nil, types.NewTuple(params...), sig.Results(), sig.Variadic())
}

func (e *emitter) methodTemplate(receiver types.Type, sig *types.Signature) (*types.Signature, error) {
	kind, err := e.representation(receiver)
	if err != nil {
		return nil, err
	}
	representative := map[byte]types.BasicKind{wasm.I32: types.Uint32, wasm.I64: types.Int64, wasm.F32: types.Float32, wasm.F64: types.Float64}[kind]
	return e.methodSignature(types.Typ[representative], sig), nil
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
		if boxed && !r.boxed && !r.external {
			if err := e.metaDescriptor(t, r, true); err != nil {
				return nil, err
			}
		}
		return r, nil
	}
	// Host type descriptors live in the shared linear memory and are already
	// fully initialized by the owner module.  Reuse the exact records instead
	// of constructing a guest-local copy: reflect.Value.Method and Call rely
	// on the host invoke handles embedded in the descriptor.  The marker keeps
	// address() from relocating these absolute host addresses by guest dataBase.
	if e.guest {
		if shared, ok := e.sharedType(k.String()); ok && shared.Info > 0 && shared.Descriptor > 0 {
			r := &typeRecord{info: hostAddress + shared.Info, desc: hostAddress + shared.Descriptor, boxed: shared.Boxed, external: true}
			e.reflection[k.String()] = r
			return r, nil
		}
	}
	base := e.typeStorage(e.reflectSize())
	r := &typeRecord{info: base}
	e.reflection[k.String()] = r
	if e.guest && len(e.interfaceMethods(t)) != 0 {
		e.canonicalTypeKey(t, r)
	}
	if e.reflectList != 0 {
		if !e.guest && e.hostPath != "" {
			// The host owns the initially empty list. Keep the same
			// prepend order and publish the head once at startup.
			if e.reflectHead != 0 {
				e.metaRef(base-e.reflectOffset(128), e.reflectHead)
			}
			e.reflectHead = base
		} else {
			init := emitter{program: e.program}
			init.address(base - e.reflectOffset(128))
			init.address(e.reflectList)
			init.Code.Mem(wasm.I32Load, 2, 0)
			init.Code.Mem(wasm.I32Store, 2, 0)
			init.address(e.reflectList)
			init.address(base)
			init.Code.Mem(wasm.I32Store, 2, 0)
			e.typeInit = append(e.typeInit, init.Code...)
		}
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
			e.metaRef(at, c.info)
		}
	}
	e.metaWord(base-e.reflectOffset(8), int(e.layout.Alignof(t)))
	text := e.reflectName(t, false)
	e.metaString(base-e.reflectOffset(20), text)
	if n, ok := t.(*types.Named); ok {
		name := n.Obj().Name()
		if i := strings.IndexByte(text, '['); i >= 0 {
			name += text[i:]
		}
		e.metaString(base-e.reflectOffset(28), name)
		e.metaString(base-e.reflectOffset(36), pkgPath(n.Obj().Pkg()))
	} else if _, ok := t.(*types.Basic); ok {
		if isUnsafePointer(t) {
			e.metaString(base-e.reflectOffset(28), "Pointer")
			e.metaString(base-e.reflectOffset(36), "unsafe")
		} else {
			e.metaString(base-e.reflectOffset(28), text)
		}
	}
	flags := 0
	if aggregate(t) {
		flags |= 1
	}
	if types.Comparable(t) {
		flags |= 2
		init := emitter{program: e.program}
		init.address(base - e.reflectOffset(116))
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
		child(base-e.reflectOffset(44), u.Elem())
		e.metaWord(base-e.reflectOffset(52), int(u.Len()))
	case *types.Slice:
		kind = reflect.Slice
		child(base-e.reflectOffset(44), u.Elem())
	case *types.Pointer:
		kind = reflect.Pointer
		child(base-e.reflectOffset(44), u.Elem())
	case *types.Interface:
		kind = reflect.Interface
	case *types.Map:
		kind = reflect.Map
		child(base-e.reflectOffset(44), u.Elem())
		child(base-e.reflectOffset(48), u.Key())
	case *types.Chan:
		kind = reflect.Chan
		child(base-e.reflectOffset(44), u.Elem())
		d := reflect.BothDir
		if u.Dir() == types.SendOnly {
			d = reflect.SendDir
		}
		if u.Dir() == types.RecvOnly {
			d = reflect.RecvDir
		}
		e.metaWord(base-e.reflectOffset(52), int(d))
	case *types.Struct:
		kind = reflect.Struct
		fields := e.metaSlice(base-e.reflectOffset(56), u.NumFields(), e.reflectFieldSize())
		offsets := e.structOffsets(u)
		for i := range u.NumFields() {
			f := u.Field(i)
			off := fields - e.reflectFieldSize()*i
			e.metaString(off, f.Name())
			child(off-e.reflectFieldOffset(8), f.Type())
			e.metaString(off-e.reflectFieldOffset(12), u.Tag(i))
			if !f.Exported() {
				e.metaString(off-e.reflectFieldOffset(20), pkgPath(f.Pkg()))
			}
			e.metaWord(off-e.reflectFieldOffset(28), int(offsets[i]))
			if f.Embedded() {
				e.metaWord(off-e.reflectFieldOffset(32), 1)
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
			arr := e.metaSlice(base-e.reflectOffset(68)-e.layout.SliceSize()*j, tuple.Len(), 4)
			for i := range tuple.Len() {
				child(arr-4*i, tuple.At(i).Type())
			}
		}
	}
	e.metaWord(base-e.reflectOffset(12), int(kind))
	e.metaWord(base-e.reflectOffset(16), flags)
	if err != nil {
		return nil, err
	}
	// The underlying key governs assignment between a named and an
	// unnamed type. It still preserves the identities of nested names.
	e.Code, e.typeInit = e.typeInit, e.Code
	e.address(base - e.reflectOffset(120))
	e.typeID(t.Underlying())
	e.Code.Mem(wasm.I64Store, 3, 0)
	e.typeInit, e.Code = e.Code, e.typeInit
	if u, ok := t.(*types.Pointer); ok {
		el, err := e.reflectType(u.Elem(), false)
		if err != nil {
			return nil, err
		}
		if !el.external {
			e.metaRef(el.info-e.reflectOffset(112), base)
		}
	} else if e.wantPointers {
		child(base-e.reflectOffset(112), types.NewPointer(t))
	}
	set := e.methodsFor(t)
	methods := set.all
	// Reflected method records are immutable. Promoted method sets can be
	// identical for many unrelated enclosing types. Share their complete arrays
	// whenever every emitted field matches; signatures that include a concrete
	// receiver keep separately reflected receivers distinct.
	methodKey := interfaceKey{emitter: e}
	if e.wantMethods {
		methodKey.WriteString("callable:")
	}
	// Record host methods as ranges while building the interning key. The
	// destination is only known on an interning miss, after metaSlice.
	var copies []reflectionCopy
	runs := set.runs
	if e.wantMethods && len(runs) != 0 {
		copies = make([]reflectionCopy, 0, len(runs))
		methodKey.Grow(len(methods) + 16*len(runs))
	}
	var fullSignatures []*types.Signature
	for i := 0; i < len(methods); i++ {
		sel := methods[i]
		if e.wantMethods {
			adjusted := false
			if kind != reflect.Interface && e.guest && len(e.sharedReflectCalls) != 0 {
				// An adjusted host record already supplies the descriptor,
				// reflection signatures and both invoke handles.
				info, index := 0, 0
				var a *sharedAncestor
				count := 1
				if len(runs) != 0 && runs[0].start == i {
					a, count = runs[0].source, runs[0].count
					runs = runs[1:]
					// Reflection and the descriptor can be emitted in either
					// order. Resolve the adjustment once on the first use.
					if _, err := e.receiverAdjustment(sel, a); err != nil {
						return nil, err
					}
					info, index = a.records.metadata.Info, a.index
				} else if e.hasImportedAdapter(sel) {
					ancestor := e.firstSharedAncestor(sel)
					path, err := e.receiverAdjustment(sel, ancestor)
					if err != nil {
						return nil, err
					}
					adjusted = path != 0
					if adjusted {
						if source, ok := e.hostMethodRecord(sel, ancestor); ok {
							info, index = source.sourceInfo, source.sourceIndex
						}
					}
				}
				if info != 0 {
					if n := len(copies); n != 0 {
						last := &copies[n-1]
						if last.sourceInfo == info && last.sourceIndex+last.count == index && last.index+last.count == i {
							last.count += count
							methodKey.WriteString(strings.Repeat("+", count))
							i += count - 1
							continue
						}
					}
					copies = append(copies, reflectionCopy{sourceInfo: info, sourceIndex: index, index: i, count: count})
					if a != nil && a.key != "" {
						methodKey.WriteString(a.key)
					} else {
						key := "@host:" + strconv.Itoa(info) + "/" + strconv.Itoa(index) + ";"
						if a != nil {
							a.key = key
						}
						methodKey.WriteString(key)
					}
					if count > 1 {
						methodKey.WriteString(strings.Repeat("+", count-1))
						i += count - 1
					}
					continue
				}
			}
			sig := sel.Type().(*types.Signature)
			full := sig
			if kind != reflect.Interface {
				if adjusted {
					full, err = e.methodTemplate(t, sig)
					if err != nil {
						return nil, err
					}
				} else {
					full = e.methodSignature(t, sig)
				}
			}
			if fullSignatures == nil {
				fullSignatures = make([]*types.Signature, 0, len(set.local))
			}
			fullSignatures = append(fullSignatures, full)
		}
		methodKey.method(sel.Obj().(*types.Func))
		if e.wantMethods {
			methodKey.typ(fullSignatures[len(fullSignatures)-1])
		}
		methodKey.WriteByte(';')
	}
	if a, ok := e.reflectMethods[methodKey.String()]; ok {
		if len(methods) != 0 {
			e.metaRef(base-e.reflectOffset(92), a)
			e.metaWord(base-e.reflectOffset(92)-e.layout.LenOffset(), len(methods))
			e.metaWord(base-e.reflectOffset(92)-e.layout.CapOffset(), len(methods))
		}
		return r, nil
	}
	a := e.metaSlice(base-e.reflectOffset(92), len(methods), e.reflectMethodSize())
	if e.reflectMethods == nil {
		e.reflectMethods = make(map[string]int)
	}
	e.reflectMethods[methodKey.String()] = a
	stride := e.reflectMethodSize()
	for i := 0; i < len(methods); i++ {
		pos := a - stride*i
		if len(copies) != 0 && copies[0].index == i {
			source := copies[0]
			source.destination = pos
			e.reflectionCopies = append(e.reflectionCopies, source)
			copies = copies[1:]
			i += source.count - 1
			continue
		}
		sel := methods[i]
		m := sel.Obj().(*types.Func)
		e.Code, e.typeInit = e.typeInit, e.Code
		e.address(pos)
		e.methodID(m)
		e.Code.Mem(wasm.I64Store, 3, 0)
		e.typeInit, e.Code = e.Code, e.typeInit
		e.metaString(pos-e.reflectMethodOffset(8), m.Name())
		if !m.Exported() {
			e.metaString(pos-e.reflectMethodOffset(16), pkgPath(m.Pkg()))
		}
		e.metaWord(pos-e.reflectMethodOffset(28), i)
		if !e.wantMethods {
			continue
		}
		sig := sel.Type().(*types.Signature)
		bound := types.NewSignatureType(nil, nil, nil, sig.Params(), sig.Results(), sig.Variadic())
		boundRecord, boundErr := e.reflectType(bound, false)
		if boundErr != nil {
			return nil, boundErr
		}
		if !e.guest && len(e.sharedPaths) != 0 {
			e.canonicalTypeKey(bound, boundRecord)
		}
		e.metaRef(pos-e.reflectMethodOffset(32), boundRecord.info)
		child(pos-e.reflectMethodOffset(24), fullSignatures[0])
		fullSignatures = fullSignatures[1:]
		if !e.guest && len(e.sharedPaths) != 0 && kind != reflect.Interface {
			// Future guests use this receiver-independent record for promoted
			// methods, materializing their apparent receiver type on demand.
			template, templateErr := e.methodTemplate(t, sig)
			if templateErr != nil {
				return nil, templateErr
			}
			if _, templateErr = e.reflectType(template, false); templateErr != nil {
				return nil, templateErr
			}
		}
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
		if n, ok := receiver.(*types.Named); ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == p.hostPath {
			return
		}
	}
	p.reflectedValues[t] = true
	// A pointer produced by reflect.New or Addr can invoke both value
	// and pointer methods, including synthetic receiver wrappers.
	if n, ok := t.(*types.Named); ok {
		for _, sel := range p.localMethods(types.NewPointer(n)) {
			if !p.hasImportedAdapter(sel) {
				add(p.methodValue(sel))
			}
		}
	}
	for _, sel := range p.localMethods(t) {
		if !p.hasImportedAdapter(sel) {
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

func (e *emitter) reflectOffset(off int) int {
	if !e.layout.Wide() {
		return off
	}
	switch off {
	case 0:
		return 0
	case 4:
		return 4
	case 8:
		return 8
	case 12:
		return 16
	case 16:
		return 24
	case 20:
		return 32
	case 28:
		return 48
	case 36:
		return 64
	case 44:
		return 80
	case 48:
		return 84
	case 52:
		return 88
	case 56:
		return 96
	case 68:
		return 120
	case 80:
		return 144
	case 92:
		return 168
	case 104:
		return 192
	case 108:
		return 196
	case 112:
		return 200
	case 116:
		return 204
	case 120:
		return 208
	case 128:
		return 216
	case 132:
		return 224
	case 140:
		return 240
	}
	panic("reflect offset")
}
func (e *emitter) reflectSize() int {
	if e.layout.Wide() {
		return 248
	}
	return 144
}
func (e *emitter) reflectFieldSize() int {
	if e.layout.Wide() {
		return 64
	}
	return 36
}
func (e *emitter) reflectFieldOffset(off int) int {
	if !e.layout.Wide() {
		return off
	}
	switch off {
	case 0:
		return 0
	case 8:
		return 16
	case 12:
		return 24
	case 20:
		return 40
	case 28:
		return 56
	case 32:
		return 60
	}
	panic("reflect field offset")
}
func (e *emitter) reflectMethodSize() int {
	if e.layout.Wide() {
		return 64
	}
	return 40
}
func (e *emitter) reflectMethodOffset(off int) int {
	if !e.layout.Wide() {
		return off
	}
	switch off {
	case 0:
		return 0
	case 8:
		return 8
	case 16:
		return 24
	case 24:
		return 40
	case 28:
		return 48
	case 32:
		return 56
	}
	panic("reflect method offset")
}
