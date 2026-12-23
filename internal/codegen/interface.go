package codegen

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// interfaceKey canonicalizes Go identities independently of the order in
// which host and guest encounter them. Signature parameter names and aliases
// do not affect identity. Only unexported methods include a package path.
type interfaceKey struct {
	*emitter
	strings.Builder
	local bool
}

type typeKey struct {
	text  string
	local bool
}

func (k *interfaceKey) path(pkg *types.Package) string {
	if pkg == nil {
		return ""
	}
	if k.hostAPI != nil && pkg == k.hostAPI.Pkg {
		return k.hostPath
	}
	if k.guest && pkg == k.root.Pkg {
		k.local = true
	}
	return pkg.Path()
}

func (k *interfaceKey) name(obj types.Object) {
	if !obj.Exported() {
		k.WriteString(strconv.Quote(k.path(obj.Pkg())))
		k.WriteByte('.')
	}
	k.WriteString(obj.Name())
}

func (k *interfaceKey) method(m *types.Func) {
	k.name(m)
	k.typ(m.Type())
}

func (k *interfaceKey) typ(t types.Type) {
	t = types.Unalias(t)
	if cached, ok := k.typeKeys[t]; ok {
		k.WriteString(cached.text)
		k.local = k.local || cached.local
		return
	}
	// Go type identity is immutable throughout one lowering. Cache a fragment
	// with its own locality flag so an earlier private parameter cannot mark
	// an unrelated shared type as guest-owned.
	fragment := interfaceKey{emitter: k.emitter}
	fragment.uncachedType(t)
	if k.typeKeys == nil {
		k.typeKeys = make(map[types.Type]typeKey)
	}
	key := typeKey{text: fragment.String(), local: fragment.local}
	k.typeKeys[t] = key
	k.WriteString(key.text)
	k.local = k.local || key.local
}

func (k *interfaceKey) uncachedType(t types.Type) {
	switch u := t.(type) {
	case *types.Named:
		obj := u.Origin().Obj()
		k.WriteString(strconv.Quote(k.path(obj.Pkg())))
		k.WriteByte('.')
		k.WriteString(obj.Name())
		if pkg := obj.Pkg(); pkg != nil && obj.Parent() != pkg.Scope() {
			k.WriteByte('@')
			k.WriteString(strconv.Itoa(int(obj.Pos())))
			// SSA clones function-local type declarations for each
			// instantiation, retaining the position but no parent scope.
			// Assign distinct IDs in deterministic emission order.
			if obj.Parent() == nil {
				if k.localTypeIDs == nil {
					k.localTypeIDs = make(map[*types.TypeName]int)
				}
				if k.localTypeIDs[obj] == 0 {
					k.localTypeIDs[obj] = len(k.localTypeIDs) + 1
				}
				k.WriteByte('#')
				k.WriteString(strconv.Itoa(k.localTypeIDs[obj]))
				k.local = k.local || k.guest
			}
		}
		if args := u.TypeArgs(); args.Len() > 0 {
			k.WriteByte('[')
			for i := range args.Len() {
				k.typ(args.At(i))
				k.WriteByte(',')
			}
			k.WriteByte(']')
		}
	case *types.Basic:
		k.WriteByte('b')
		k.WriteString(strconv.Itoa(int(u.Kind())))
	case *types.Pointer:
		k.WriteByte('*')
		k.typ(u.Elem())
	case *types.Array:
		k.WriteByte('[')
		k.WriteString(strconv.FormatInt(u.Len(), 10))
		k.WriteByte(']')
		k.typ(u.Elem())
	case *types.Chan:
		k.WriteString("chan")
		k.WriteString(strconv.Itoa(int(u.Dir())))
		k.WriteByte(':')
		k.typ(u.Elem())
	case *types.Map:
		k.WriteString("map[")
		k.typ(u.Key())
		k.WriteByte(']')
		k.typ(u.Elem())
	case *types.Slice:
		k.WriteString("[]")
		k.typ(u.Elem())
	case *types.Struct:
		k.WriteString("struct{")
		for i := range u.NumFields() {
			f := u.Field(i)
			if f.Embedded() {
				k.WriteByte('*')
			}
			k.name(f)
			k.WriteByte(' ')
			k.typ(f.Type())
			k.WriteString(strconv.Quote(u.Tag(i)))
			k.WriteByte(';')
		}
		k.WriteByte('}')
	case *types.Interface:
		k.WriteString("interface{")
		for i := range u.NumMethods() {
			k.method(u.Method(i))
			k.WriteByte(';')
		}
		k.WriteByte('}')
	case *types.Signature:
		k.WriteString("func")
		if u.Variadic() {
			k.WriteString("...")
		}
		for _, tuple := range []*types.Tuple{u.Params(), u.Results()} {
			k.WriteByte('(')
			for i := range tuple.Len() {
				k.typ(tuple.At(i).Type())
				k.WriteByte(',')
			}
			k.WriteByte(')')
		}
	default:
		k.WriteString(types.TypeString(u, k.path))
	}
}

func (k *interfaceKey) emit() {
	hash := sha256.Sum256([]byte(k.String()))
	k.integer(wasm.I64, int64(binary.LittleEndian.Uint64(hash[:8])))
	// Two separately loaded scripts may have identically named private
	// types with incompatible layouts. Qualify those by instance generation.
	if k.local {
		k.Code.Op(wasm.GlobalGet, tableBase, wasm.I64ExtendI32U, wasm.I64Xor)
	}
}

func (e *emitter) typeID(t types.Type) {
	key := interfaceKey{emitter: e}
	key.typ(t)
	key.emit()
}

func (e *emitter) methodID(m *types.Func) {
	key := interfaceKey{emitter: e}
	key.method(m)
	key.emit()
}

var boxKinds = [...]byte{wasm.I32, wasm.I64, wasm.F32, wasm.F64}

// A non-nil dynamic type suffices for nil tests, even for typed nils.
// Use a local of the concrete type for the payload so GC roots and
// suspended frames follow the original SSA lifetime of the interface.
// Keep a normal box for escaping values and failing single assertions
// whose panic needs the actual dynamic descriptor.
func localInterface(box *ssa.MakeInterface) bool {
	for _, use := range *box.Referrers() {
		switch u := use.(type) {
		case *ssa.Call:
			if !keepAlive(u) {
				return false
			}
		case *ssa.TypeAssert:
			if types.IsInterface(u.AssertedType) || !u.CommaOk && !types.Identical(box.X.Type(), u.AssertedType) {
				return false
			}
		case *ssa.BinOp:
			other := u.X
			if other == box {
				other = u.Y
			}
			if c, ok := other.(*ssa.Const); !ok || !c.IsNil() || u.Op != token.EQL && u.Op != token.NEQ {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type boxKey struct {
	typ   types.Type
	value string
	bits  uint64
}

func (e *emitter) makeInterface(x *ssa.MakeInterface) error {
	t := x.X.Type()
	// Register the concrete type in its declaring function even when the
	// payload lives in a local or is initialized at module start.
	var rec *typeRecord
	if e.reflection != nil {
		var err error
		rec, err = e.reflectType(t, true)
		if err != nil {
			return err
		}
	}
	if e.unboxed[x] {
		return e.load(x.X)
	}

	kind, err := e.representation(t)
	if err != nil {
		return err
	}
	var methods []*types.Selection
	size := 16
	if rec == nil {
		methods = e.interfaceMethods(t)
		size += 24 + 16*len(methods)
	}

	// Constants have immutable payloads and no pointers into the heap.
	// Build each box once in the module's relocatable literal segment.
	if c, ok := x.X.(*ssa.Const); ok && c.Value != nil {
		off, err := e.constantInterface(c)
		if err != nil {
			return err
		}
		e.address(off)
		return nil
	}

	if off := e.tempBoxes[x]; off != 0 && rec != nil {
		get := func() { e.tempAddress(off) }
		if err := e.writeBox(x.X, kind, rec, nil, get); err != nil {
			return err
		}
		get()
		return nil
	}
	if b, ok := types.Unalias(t).(*types.Basic); ok {
		if id, ok := e.smallBoxes[b]; ok {
			if err := e.load(x.X); err != nil {
				return err
			}
			e.Code.Op(wasm.Call)
			e.Code.Index(id)
			return nil
		}
	}
	if st, ok := t.Underlying().(*types.Struct); ok && rec != nil && st.NumFields() == 1 && types.IsInterface(st.Field(0).Type()) {
		return e.wrapperBox(x.X, rec)
	}
	return e.heapBox(x.X, kind, rec, methods, size)
}

// A one-field struct may reuse an immutable interface header as its
// SSA representation. Repeatedly converting this exact literal to an
// interface can reuse an outer box too. Only accept addresses in the
// module's own literal pool, never frame slots or pointers into the heap.
// Once populated, a slot is immutable: collisions use the normal allocator.
func (e *emitter) wrapperBox(v ssa.Value, rec *typeRecord) error {
	const count = 16
	if e.wrapperBoxes == nil {
		e.wrapperBoxes = make(map[*typeRecord]int)
		e.literalLimit = e.typeStorage(4)
	}
	start, ok := e.wrapperBoxes[rec]
	if !ok {
		start = e.typeStorage(16 * count)
		for j := range count {
			off := start - 16*j
			e.metaRef(off, off-8)
			e.metaRef(off-4, rec.desc)
		}
		e.wrapperBoxes[rec] = start
	}
	src, slot, prev := e.scratch(), e.scratch(), e.scratch()
	if err := e.load(v); err != nil {
		return err
	}
	e.local(wasm.LocalTee, src)
	e.Code.Op(wasm.GlobalGet)
	e.Code.Index(e.literalGlobal)
	e.Code.Op(wasm.I32Sub)
	e.address(e.literalLimit)
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.Code.Op(wasm.I32LtU)
	e.address(start)
	e.local(wasm.LocalGet, src)
	e.i32(16 * (count - 1))
	e.Code.Op(wasm.I32And, wasm.I32Add)
	e.local(wasm.LocalTee, slot)
	e.Code.Mem(wasm.I32Load, 2, 8)
	e.local(wasm.LocalTee, prev)
	e.Code.Op(wasm.I32Eqz)
	e.local(wasm.LocalGet, prev)
	e.local(wasm.LocalGet, src)
	e.Code.Op(wasm.I32Eq, wasm.I32Or, wasm.I32And, wasm.If, wasm.I32)
	e.local(wasm.LocalGet, slot)
	e.local(wasm.LocalGet, src)
	e.Code.Mem(wasm.I32Store, 2, 8)
	e.local(wasm.LocalGet, slot)
	e.Code.Op(wasm.Else)
	if err := e.heapBox(v, wasm.I32, rec, nil, 16); err != nil {
		return err
	}
	e.Code.Op(wasm.End)
	return nil
}

// Constant interface payloads are immutable and may be shared by ordinary
// boxing and static aggregate templates. Their containing Go arrays remain
// freshly allocated and independently mutable.
func (e *emitter) constantInterface(c *ssa.Const) (int, error) {
	key := boxKey{typ: types.Unalias(c.Type())}
	bits, scalar := literalBits(c)
	if scalar {
		key.bits = bits
	} else {
		key.value = c.Value.ExactString()
	}
	if off, ok := e.constantBoxes[key]; ok {
		return off, nil
	}
	if e.constantBoxes == nil {
		e.constantBoxes = make(map[boxKey]int)
	}
	var rec *typeRecord
	var err error
	if e.reflection != nil {
		rec, err = e.reflectType(c.Type(), true)
		if err != nil {
			return 0, err
		}
	}
	kind, err := e.representation(c.Type())
	if err != nil {
		return 0, err
	}
	size := 16
	var methods []*types.Selection
	if rec == nil {
		methods = e.interfaceMethods(c.Type())
		size += 24 + 16*len(methods)
	}
	off := e.typeStorage(size)
	// Scalar payloads are already final. Relocate only the two header
	// pointers, as for the prebuilt numeric boxes. The compact backend
	// still needs the dynamic descriptor and method initialization below.
	if scalar && rec != nil {
		e.metaRef(off, off-8)
		e.metaRef(off-4, rec.desc)
		if kind == wasm.I32 || kind == wasm.F32 {
			e.metaWord(off-8, int(bits))
		} else {
			binary.LittleEndian.PutUint64(e.module.Data[^off+8:], bits)
		}
		e.constantBoxes[key] = off
		return off, nil
	}
	init := emitter{program: e.program}
	if err := init.writeBox(c, kind, rec, methods, func() { init.address(off) }); err != nil {
		return 0, err
	}
	e.typeInit = append(e.typeInit, init.Code...)
	e.constantBoxes[key] = off
	return off, nil
}

func (e *emitter) heapBox(v ssa.Value, kind byte, rec *typeRecord, methods []*types.Selection, size int) error {
	base := e.scratch()
	e.i32(size)
	e.helper("alloc")
	e.local(wasm.LocalSet, base)
	get := func() { e.local(wasm.LocalGet, base) }
	if err := e.writeBox(v, kind, rec, methods, get); err != nil {
		return err
	}
	get()
	return nil
}

// Share one helper per numeric type instead of repeating both the
// range check and heap fallback at every dynamic conversion site.
// Reserve the helpers before assigning the module's user function IDs.
func (p *program) prepareNumericBoxes(funcs []*ssa.Function) error {
	for _, fn := range funcs {
		for _, block := range fn.Blocks {
			for _, i := range block.Instrs {
				x, ok := i.(*ssa.MakeInterface)
				if !ok {
					continue
				}
				if _, ok := x.X.(*ssa.Const); ok {
					continue
				}
				t, _ := types.Unalias(x.X.Type()).(*types.Basic)
				if p.layout.Wide() && t == types.Typ[types.Int] {
					continue
				}
				if t != types.Typ[types.Int] && t != types.Typ[types.Float64] {
					continue
				}
				if _, ok := p.smallBoxes[t]; ok || localInterface(x) {
					continue
				}
				if p.smallBoxes == nil {
					p.smallBoxes = make(map[*types.Basic]int)
				}
				e := emitter{program: p, locals: map[ssa.Value]int{x.X: 0}}
				if err := e.numericBox(x.X, t); err != nil {
					return err
				}
				p.smallBoxes[t] = len(p.module.Imports) + len(p.module.Functions)
				p.module.Functions = append(p.module.Functions, e.Function)
				if len(p.smallBoxes) == 2 {
					return nil
				}
			}
		}
	}
	return nil
}

// The immutable table stores only exact values of unnamed basic types.
// Aliases share their underlying type, but named types keep distinct boxes.
func (e *emitter) numericBox(v ssa.Value, t *types.Basic) error {
	const count = 16
	kind, err := e.scalar(t)
	if err != nil {
		return err
	}
	e.Params = []byte{kind}
	e.Results = []byte{wasm.I32}
	rec, err := e.reflectType(t, true)
	if err != nil {
		return err
	}
	start := e.typeStorage(16 * count)
	for i := range count {
		box := start - 16*i
		e.metaRef(box, box-8)
		e.metaRef(box-4, rec.desc)
		if t.Kind() == types.Float64 {
			binary.LittleEndian.PutUint64(e.module.Data[^box+8:], math.Float64bits(float64(i)))
		} else {
			e.metaWord(box-8, i)
		}
	}
	if err := e.load(v); err != nil {
		return err
	}
	idx := e.scratch()
	if t.Kind() == types.Float64 {
		// Convert without trapping. The bitwise round trip rejects
		// fractions, NaNs, infinities and negative zero.
		e.Code.Op(wasm.TruncSat, 3) // i32.trunc_sat_f64_u
		e.local(wasm.LocalTee, idx)
		e.Code.Op(wasm.F64ConvertI32U, wasm.I64ReinterpretF64)
		if err := e.load(v); err != nil {
			return err
		}
		e.Code.Op(wasm.I64ReinterpretF64, wasm.I64Eq)
		e.local(wasm.LocalGet, idx)
	} else {
		e.local(wasm.LocalTee, idx)
	}
	e.i32(count)
	e.Code.Op(wasm.I32LtU)
	if t.Kind() == types.Float64 {
		e.Code.Op(wasm.I32And)
	}
	e.Code.Op(wasm.If, wasm.I32)
	e.address(start)
	e.local(wasm.LocalGet, idx)
	e.i32(4)
	e.Code.Op(wasm.I32Shl, wasm.I32Add, wasm.Else)
	if err := e.heapBox(v, kind, rec, nil, 16); err != nil {
		return err
	}
	e.Code.Op(wasm.End, wasm.End)
	return nil
}

// Dynamic values have a two-word header pointing to an eight-byte SSA
// payload and a descriptor. Modules with reflection share static type
// records. The compact backend can keep a descriptor inline instead.
func (e *emitter) writeBox(v ssa.Value, kind byte, rec *typeRecord, methods []*types.Selection, get func()) error {
	get()
	get()
	e.i32(8)
	e.Code.Op(wasm.I32Add)
	e.Code.Mem(wasm.I32Store, 2, 0)
	get()
	if err := e.load(v); err != nil {
		return err
	}
	_, store, align := slotOps(kind)
	e.Code.Mem(store, align, 8)
	get()
	if rec != nil {
		e.address(rec.desc)
	} else {
		t := v.Type()
		desc := func() { get(); e.i32(16); e.Code.Op(wasm.I32Add) }
		if err := e.writeDescriptor(t, kind, methods, desc); err != nil {
			return err
		}
		if e.panicFn != nil {
			desc()
			e.stringLiteral(typeText(t))
			e.Code.Mem(wasm.I32Store, 2, 20+16*len(methods))
		}
		desc()
	}
	e.Code.Mem(wasm.I32Store, 2, 4)
	return nil
}

// A descriptor holds a type ID, representation kind and method count,
// followed by 16-byte method entries and the aggregate key layout.
func (e *emitter) writeDescriptor(t types.Type, kind byte, methods []*types.Selection, get func(), bases ...int) error {
	get()
	e.typeID(t)
	e.Code.Mem(wasm.I64Store, 3, 0)
	get()
	flags := int(kind)
	// The high byte selects the equality rule in runtime.mapInterface.
	switch {
	case !types.Comparable(t):
		flags |= 1 << 8
		// Uncomparable types have no aggregate key layout. Use that slot
		// for a diagnostic string, including on the compact backend.
		get()
		e.stringLiteral(typeText(t))
		e.Code.Mem(wasm.I32Store, 2, 16+16*len(methods))
	case isString(t):
		flags |= 2 << 8
	case isComplex(t):
		if componentKind(t) == wasm.F32 {
			flags |= 3 << 8
		} else {
			flags |= 4 << 8
		}
	case aggregate(t):
		flags |= 5 << 8
		get()
		if err := e.mapKeyKind(t); err != nil {
			return err
		}
		e.Code.Mem(wasm.I32Store, 2, 16+16*len(methods))
	}
	e.i32(flags)
	e.Code.Mem(wasm.I32Store, 2, 8)
	get()
	e.i32(len(methods))
	e.Code.Mem(wasm.I32Store, 2, 12)
	var sources []*sharedAncestor
	if len(bases) != 0 && bases[0] < 0 && len(methods) != 0 {
		sources = e.methodsFor(t).sources
	}
	for i, sel := range methods {
		if len(bases) != 0 && bases[0] < 0 {
			var ancestor *sharedAncestor
			if sources != nil {
				ancestor = sources[i]
			}
			if ancestor == nil {
				ancestor = e.firstSharedAncestor(sel)
			}
			if ancestor != nil {
				path, err := e.receiverAdjustment(sel, ancestor)
				if err != nil {
					return err
				}
				e.addDescriptorCopy(bases[0]-16-16*i, ancestor.records.metadata.Descriptor, ancestor.index, path)
				continue
			}
		}
		get()
		e.methodID(sel.Obj().(*types.Func))
		e.Code.Mem(wasm.I64Store, 3, 16+i*16)
		get()
		pkg, name := e.importedAdapter(sel)
		if name != "" {
			index, found := e.callbackSlot(pkg, name)
			if !found {
				return fmt.Errorf("missing host wrapper %s", name)
			}
			e.i32(index)
		} else {
			fn := e.methodValue(sel)
			if fn == nil {
				return fmt.Errorf("missing concrete method %v", sel)
			}
			if err := e.rawCallback(fn); err != nil {
				return err
			}
		}
		e.Code.Mem(wasm.I32Store, 2, 24+i*16)
		if name != "" {
			ancestor := e.firstSharedAncestor(sel)
			path, err := e.receiverAdjustment(sel, ancestor)
			if err != nil {
				return err
			}
			if path != 0 {
				get()
				e.address(path)
				e.Code.Mem(wasm.I32Store, 2, 28+i*16)
			}
		}
	}
	return nil
}

func (e *emitter) changeInterface(x *ssa.ChangeInterface) error {
	// The descriptor carries the complete method set of its concrete type.
	return e.load(x.X)
}

func (e *emitter) descriptor(v ssa.Value) (int, error) {
	if err := e.load(v); err != nil {
		return 0, err
	}
	desc := e.scratch()
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.local(wasm.LocalSet, desc)
	return desc, nil
}

// Look up a method from the end of the descriptor. A missing method (or
// a nil interface with a zero descriptor) yields handle zero.
func (e *emitter) lookupMethod(desc int, m *types.Func) (int, int) {
	n, row, handle, path := e.scratch(), e.scratch(), e.scratch(), e.scratch()
	e.i32(0)
	e.local(wasm.LocalSet, handle)
	e.i32(0)
	e.local(wasm.LocalSet, path)
	e.local(wasm.LocalGet, desc)
	e.Code.Mem(wasm.I32Load, 2, 12)
	e.local(wasm.LocalSet, n)
	e.Code.Op(wasm.Block, wasm.Empty, wasm.Loop, wasm.Empty)
	e.local(wasm.LocalGet, n)
	e.Code.Op(wasm.I32Eqz, wasm.BrIf, 1)
	e.local(wasm.LocalGet, desc)
	e.local(wasm.LocalGet, n)
	e.Code.Op(wasm.I32Const, 4, wasm.I32Shl, wasm.I32Add)
	e.local(wasm.LocalTee, row)
	e.Code.Mem(wasm.I64Load, 3, 0)
	if m == nil {
		e.local(wasm.LocalGet, 1) // method identity supplied to the shared adapter
	} else {
		e.methodID(m)
	}
	e.Code.Op(wasm.I64Eq, wasm.If, wasm.Empty)
	e.local(wasm.LocalGet, row)
	e.Code.Mem(wasm.I32Load, 2, 8)
	e.local(wasm.LocalSet, handle)
	e.local(wasm.LocalGet, row)
	e.Code.Mem(wasm.I32Load, 2, 12)
	e.local(wasm.LocalSet, path)
	e.Code.Op(wasm.Br, 2, wasm.End)
	e.local(wasm.LocalGet, n)
	e.Code.Op(wasm.I32Const, 1, wasm.I32Sub)
	e.local(wasm.LocalSet, n)
	e.Code.Op(wasm.Br, 0, wasm.End, wasm.End)
	return handle, path
}

func (e *emitter) wrapNilCheck(args []ssa.Value) error {
	v := args[0]
	if e.fn == nil {
		return e.checkedPointer(v)
	}
	t := v.Type().Underlying().(*types.Pointer).Elem()
	name := typeText(t)
	short := name
	if n, ok := types.Unalias(t).(*types.Named); ok && n.Obj().Pkg() != nil {
		short = strings.TrimPrefix(name, n.Obj().Pkg().Name()+".")
	}
	method := constant.StringVal(args[2].(*ssa.Const).Value)
	if err := e.load(v); err != nil {
		return err
	}
	e.Code.Op(wasm.I32Eqz, wasm.If, wasm.Empty)
	e.rememberFault()
	e.i32(runtime.Pending)
	e.stringLiteral("value method " + name + "." + method + " called using nil *" + short + " pointer")
	e.Code.Op(wasm.Call)
	e.Code.Index(e.indices[e.panicFn.Pkg.Func("newMethodPanic")])
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.acceptPanic(1)
	e.Code.Op(wasm.End)
	return e.load(v)
}

func (e *emitter) assertionPanic(x *ssa.TypeAssert, desc int, target *types.Interface) {
	if e.fn == nil {
		e.Code.Op(wasm.Unreachable)
		return
	}
	if !e.handles() {
		e.rememberFault()
	}
	e.i32(runtime.Pending)
	e.stringLiteral(typeText(x.X.Type()))
	e.local(wasm.LocalGet, desc)
	e.Code.Op(wasm.If, wasm.I32)
	e.local(wasm.LocalGet, desc)
	if e.reflection != nil {
		// A reflected descriptor is prefixed by its rtype pointer.
		e.i32(4)
		e.Code.Op(wasm.I32Sub)
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.i32(20)
		e.Code.Op(wasm.I32Add)
	} else {
		e.local(wasm.LocalGet, desc)
		e.Code.Mem(wasm.I32Load, 2, 12)
		e.i32(4)
		e.Code.Op(wasm.I32Shl, wasm.I32Add)
		e.Code.Mem(wasm.I32Load, 2, 20)
	}
	e.Code.Op(wasm.Else)
	e.i32(0)
	e.Code.Op(wasm.End)
	e.stringLiteral(typeText(x.AssertedType))
	e.i32(0)
	if target != nil {
		for i := target.NumMethods() - 1; i >= 0; i-- {
			m := target.Method(i)
			handle, _ := e.lookupMethod(desc, m)
			e.stringLiteral(m.Name())
			e.local(wasm.LocalGet, handle)
			e.Code.Op(wasm.Select)
		}
	}
	e.Code.Op(wasm.Call)
	e.Code.Index(e.indices[e.panicFn.Pkg.Func("newAssertionPanic")])
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.acceptPanic(1)
}

func (e *emitter) typeAssert(x *ssa.TypeAssert) error {
	t := x.AssertedType
	// A type used only as an assertion target must still be discoverable
	// by ArrayOf, MapOf and other runtime constructors.
	if e.reflectList != 0 {
		if _, err := e.reflectType(t, false); err != nil {
			return err
		}
	}
	kind, err := e.representation(t)
	if err != nil {
		return err
	}
	if box, ok := x.X.(*ssa.MakeInterface); ok && e.unboxed[box] {
		if !types.Identical(box.X.Type(), t) {
			if err := e.assertionZero(t, kind); err != nil {
				return err
			}
			e.i32(0)
			return nil
		}
		if err := e.load(box); err != nil {
			return err
		}
		if x.CommaOk {
			e.i32(1)
		}
		return nil
	}
	desc, err := e.descriptor(x.X)
	if err != nil {
		return err
	}
	e.local(wasm.LocalGet, desc)
	e.Code.Op(wasm.I32Eqz, wasm.I32Eqz)
	target, iface := t.Underlying().(*types.Interface)
	if iface {
		for i := range target.NumMethods() {
			handle, _ := e.lookupMethod(desc, target.Method(i))
			e.local(wasm.LocalGet, handle)
			e.Code.Op(wasm.I32Eqz, wasm.I32Eqz, wasm.I32And)
		}
	} else {
		e.local(wasm.LocalGet, desc)
		e.Code.Mem(wasm.I64Load, 3, 0)
		e.typeID(t)
		e.Code.Op(wasm.I64Eq, wasm.I32And)
	}
	ok := e.scratch()
	e.local(wasm.LocalTee, ok)
	e.Code.Op(wasm.If, kind)
	if err := e.load(x.X); err != nil {
		return err
	}
	if !iface {
		e.Code.Mem(wasm.I32Load, 2, 0)
		load, _, align := slotOps(kind)
		e.Code.Mem(load, align, 0)
	}
	e.Code.Op(wasm.Else)
	if !x.CommaOk {
		e.assertionPanic(x, desc, target)
	} else if err := e.assertionZero(t, kind); err != nil {
		return err
	}
	e.Code.Op(wasm.End)
	if x.CommaOk {
		e.local(wasm.LocalGet, ok)
	}
	return nil
}

func (e *emitter) assertionZero(t types.Type, kind byte) error {
	if aggregate(t) {
		return e.load(ssa.NewConst(nil, t))
	}
	e.i32(0)
	load, _, align := slotOps(kind)
	e.Code.Mem(load, align, 0)
	return nil
}

// A method slot identifies a concrete receiver and its original Go signature.
// Select the right Wasm receiver type before the checked indirect call. The
// remaining arguments and results are fixed by the interface method.
func (e *emitter) invoke(c *ssa.CallCommon) error {
	sig, err := e.signature(c.Signature())
	if err != nil {
		return err
	}
	if e.fn != nil && len(e.invokeAdapters) != 0 {
		if index, ok := e.invokeAdapters[reflectShape(sig)]; ok {
			if err := e.load(c.Value); err != nil {
				return err
			}
			e.methodID(c.Method)
			for _, v := range c.Args {
				if err := e.load(v); err != nil {
					return err
				}
			}
			e.Code.Op(wasm.Call)
			e.Code.Index(index)
			e.guard(runtime.FaultNil)
			return nil
		}
	}
	return e.invokeBody(sig, c)
}

// Large hosts can share receiver adjustment, method lookup and checked
// indirect calls across Go interfaces with the same Wasm calling convention.
// The caller keeps ownership of roots, panic handling, and the resume PC.
func (p *program) reserveInvokes(funcs []*ssa.Function) ([]wasm.Function, error) {
	if p.hostPath == "" || p.guest {
		return nil, nil
	}
	var adapters []wasm.Function
	p.invokeAdapters = make(map[string]int)
	for _, fn := range funcs {
		for _, b := range fn.Blocks {
			for _, ins := range b.Instrs {
				call, ok := ins.(ssa.CallInstruction)
				if !ok || !call.Common().IsInvoke() {
					continue
				}
				sig, err := p.signature(call.Common().Signature())
				if err != nil {
					return nil, err
				}
				key := reflectShape(sig)
				if _, ok := p.invokeAdapters[key]; !ok {
					p.invokeAdapters[key] = 0
					adapters = append(adapters, sig)
				}
			}
		}
	}
	p.firstType += len(adapters)
	return adapters, nil
}

func (p *program) invokeAdapter(sig wasm.Function) (wasm.Function, error) {
	a := emitter{program: p}
	a.Params = append([]byte{wasm.I32, wasm.I64}, sig.Params...)
	a.Results = append(slices.Clone(sig.Results), wasm.I32)
	a.Code.Op(wasm.Block, wasm.Empty)
	if err := a.invokeBody(sig, nil); err != nil {
		return wasm.Function{}, err
	}
	a.i32(0)
	a.Code.Op(wasm.Return, wasm.End)
	a.zeroValues(sig.Results)
	a.i32(1)
	a.Code.Op(wasm.End)
	return a.Function, nil
}

// A nil call denotes the shared adapter. Its first two arguments hold the
// interface and method identity. Its last result reports a nil receiver.
func (e *emitter) invokeBody(sig wasm.Function, c *ssa.CallCommon) error {
	loadValue := func() error {
		if c == nil {
			e.local(wasm.LocalGet, 0)
			return nil
		}
		return e.load(c.Value)
	}
	if err := loadValue(); err != nil {
		return err
	}
	desc := e.scratch()
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.local(wasm.LocalSet, desc)
	if c == nil || e.fn != nil {
		e.local(wasm.LocalGet, desc)
		e.Code.Op(wasm.I32Eqz)
		e.receiverGuard(c == nil, 0)
	}
	var method *types.Func
	if c != nil {
		method = c.Method
	}
	handle, receiverPath := e.lookupMethod(desc, method)
	adjusted := e.scratch()
	e.local(wasm.LocalGet, receiverPath)
	e.Code.Op(wasm.If, wasm.Empty)
	if err := loadValue(); err != nil {
		return err
	}
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.local(wasm.LocalSet, adjusted)
	e.adjustReceiver(adjusted, receiverPath, adjusted, c == nil)
	e.Code.Op(wasm.End)
	results := make([]int, len(sig.Results))
	for i, t := range sig.Results {
		results[i] = e.temp(t)
	}
	e.Code.Op(wasm.Block, wasm.Empty)
	for _, kind := range boxKinds {
		load, _, align := slotOps(kind)
		e.local(wasm.LocalGet, receiverPath)
		e.Code.Op(wasm.If, wasm.I32)
		e.local(wasm.LocalGet, receiverPath)
		e.Code.Mem(wasm.I32Load8U, 0, 0)
		e.Code.Op(wasm.Else)
		e.local(wasm.LocalGet, desc)
		e.Code.Mem(wasm.I32Load8U, 0, 8)
		e.Code.Op(wasm.End)
		e.i32(int(kind))
		e.Code.Op(wasm.I32Eq, wasm.If, wasm.Empty)
		e.local(wasm.LocalGet, receiverPath)
		e.Code.Op(wasm.If, kind)
		e.loadAdjustedReceiver(kind, receiverPath, adjusted)
		e.Code.Op(wasm.Else)
		if err := loadValue(); err != nil {
			return err
		}
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.Code.Mem(load, align, 0)
		e.Code.Op(wasm.End)
		if c == nil {
			for i := range sig.Params {
				e.local(wasm.LocalGet, i+2)
			}
		} else {
			for _, v := range c.Args {
				if err := e.load(v); err != nil {
					return err
				}
			}
		}
		e.local(wasm.LocalGet, handle)
		e.helper("slot")
		e.Code.Op(wasm.CallIndirect)
		e.Code.Index(e.firstType + len(e.module.Types))
		e.Code.Index(0)
		typ := sig
		typ.Params = append([]byte{kind}, sig.Params...)
		e.module.Types = append(e.module.Types, typ)
		for i := len(results) - 1; i >= 0; i-- {
			e.local(wasm.LocalSet, results[i])
		}
		e.Code.Op(wasm.Br, 1, wasm.End)
	}
	e.Code.Op(wasm.Unreachable, wasm.End)
	for _, id := range results {
		e.local(wasm.LocalGet, id)
	}
	return nil
}

// Both equality and map lookup must use the same dynamic type rules.
func (e *emitter) interfaceCompare(x *ssa.BinOp) error {
	for _, v := range []ssa.Value{x.X, x.Y} {
		if box, ok := v.(*ssa.MakeInterface); ok && e.unboxed[box] {
			if x.Op == token.NEQ {
				e.i32(1)
			} else {
				e.i32(0)
			}
			return nil
		}
	}
	// Comparing with nil examines only the dynamic descriptor. A
	// boxed nil pointer is still a non-nil interface.
	a, b := x.X, x.Y
	if _, ok := a.(*ssa.Const); ok {
		a, b = b, a
	}
	if c, ok := b.(*ssa.Const); ok && c.IsNil() {
		if err := e.load(a); err != nil {
			return err
		}
		e.Code.Mem(wasm.I32Load, 2, 4)
		e.Code.Op(wasm.I32Eqz)
	} else {
		if err := e.load(x.X); err != nil {
			return err
		}
		if err := e.load(x.Y); err != nil {
			return err
		}
		e.helper("interfaceEqual")
	}
	if x.Op == token.NEQ {
		e.Code.Op(wasm.I32Eqz)
	}
	return nil
}
