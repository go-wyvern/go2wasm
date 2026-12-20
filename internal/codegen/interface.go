package codegen

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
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

func (k *interfaceKey) path(pkg *types.Package) string {
	if pkg == nil {
		return ""
	}
	if pkg == k.root.Pkg {
		if k.guest {
			k.local = true
		} else if k.hostPath != "" {
			return k.hostPath
		}
	}
	return pkg.Path()
}

func (k *interfaceKey) name(obj types.Object) {
	if !obj.Exported() {
		fmt.Fprintf(&k.Builder, "%q.", k.path(obj.Pkg()))
	}
	k.WriteString(obj.Name())
}

func (k *interfaceKey) method(m *types.Func) {
	k.name(m)
	k.typ(m.Type())
}

func (k *interfaceKey) typ(t types.Type) {
	switch u := types.Unalias(t).(type) {
	case *types.Named:
		obj := u.Origin().Obj()
		fmt.Fprintf(&k.Builder, "%q.%s", k.path(obj.Pkg()), obj.Name())
		if pkg := obj.Pkg(); pkg != nil && obj.Parent() != pkg.Scope() {
			fmt.Fprintf(&k.Builder, "@%d", obj.Pos())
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
				fmt.Fprintf(&k.Builder, "#%d", k.localTypeIDs[obj])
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
		fmt.Fprintf(&k.Builder, "b%d", u.Kind())
	case *types.Pointer:
		k.WriteByte('*')
		k.typ(u.Elem())
	case *types.Array:
		fmt.Fprintf(&k.Builder, "[%d]", u.Len())
		k.typ(u.Elem())
	case *types.Chan:
		fmt.Fprintf(&k.Builder, "chan%d:", u.Dir())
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
			fmt.Fprintf(&k.Builder, "%q;", u.Tag(i))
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

// Dynamic values have a two-word header pointing to an eight-byte SSA
// payload and a descriptor. Modules with reflection share static type
// records. The compact backend can keep a descriptor inline instead.
func (e *emitter) makeInterface(x *ssa.MakeInterface) error {
	t := x.X.Type()
	kind, err := representation(t)
	if err != nil {
		return err
	}
	methods := e.interfaceMethods(t)
	base := e.scratch()
	size := 16
	if e.reflection == nil {
		size += 24 + 16*len(methods)
	}
	e.i32(size)
	e.helper("alloc")
	e.local(wasm.LocalSet, base)
	get := func() { e.local(wasm.LocalGet, base) }
	get()
	get()
	e.i32(8)
	e.Code.Op(wasm.I32Add)
	e.Code.Mem(wasm.I32Store, 2, 0)
	get()
	if err := e.load(x.X); err != nil {
		return err
	}
	_, store, align := slotOps(kind)
	e.Code.Mem(store, align, 8)
	get()
	if e.reflection != nil {
		rec, err := e.reflectType(t, true)
		if err != nil {
			return err
		}
		e.address(rec.desc)
	} else {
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
	get()
	return nil
}

// A descriptor holds a type ID, representation kind and method count,
// followed by 16-byte method entries and the aggregate key layout.
func (e *emitter) writeDescriptor(t types.Type, kind byte, methods []*types.Selection, get func()) error {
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
	for i, sel := range methods {
		get()
		e.methodID(sel.Obj().(*types.Func))
		e.Code.Mem(wasm.I64Store, 3, 16+i*16)
		get()
		if pkg, name := e.importedAdapter(sel); name != "" {
			index, found := slices.BinarySearch(e.publicSymbols(pkg), name)
			if !found {
				return fmt.Errorf("missing host wrapper %s", name)
			}
			e.i32(index + 1)
		} else {
			fn := e.root.Prog.MethodValue(sel)
			if fn == nil {
				return fmt.Errorf("missing concrete method %v", sel)
			}
			if err := e.rawCallback(fn); err != nil {
				return err
			}
		}
		e.Code.Mem(wasm.I32Store, 2, 24+i*16)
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
func (e *emitter) lookupMethod(desc int, m *types.Func) int {
	n, row, handle := e.scratch(), e.scratch(), e.scratch()
	e.i32(0)
	e.local(wasm.LocalSet, handle)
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
	e.methodID(m)
	e.Code.Op(wasm.I64Eq, wasm.If, wasm.Empty)
	e.local(wasm.LocalGet, row)
	e.Code.Mem(wasm.I32Load, 2, 8)
	e.local(wasm.LocalSet, handle)
	e.Code.Op(wasm.Br, 2, wasm.End)
	e.local(wasm.LocalGet, n)
	e.Code.Op(wasm.I32Const, 1, wasm.I32Sub)
	e.local(wasm.LocalSet, n)
	e.Code.Op(wasm.Br, 0, wasm.End, wasm.End)
	return handle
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
			handle := e.lookupMethod(desc, m)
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
	kind, err := representation(t)
	if err != nil {
		return err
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
			handle := e.lookupMethod(desc, target.Method(i))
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
	} else if aggregate(t) {
		if err := e.load(ssa.NewConst(nil, t)); err != nil {
			return err
		}
	} else {
		e.i32(0)
		load, _, align := slotOps(kind)
		e.Code.Mem(load, align, 0)
	}
	e.Code.Op(wasm.End)
	if x.CommaOk {
		e.local(wasm.LocalGet, ok)
	}
	return nil
}

// A method slot identifies a concrete receiver and its original Go signature.
// Select the right Wasm receiver type before the checked indirect call. The
// remaining arguments and results are fixed by the interface method.
func (e *emitter) invoke(c *ssa.CallCommon) error {
	sig, err := signature(c.Signature())
	if err != nil {
		return err
	}
	desc, err := e.descriptor(c.Value)
	if err != nil {
		return err
	}
	if e.fn != nil {
		e.local(wasm.LocalGet, desc)
		e.Code.Op(wasm.I32Eqz)
		e.guard(runtime.FaultNil)
	}
	handle := e.lookupMethod(desc, c.Method)
	results := make([]int, len(sig.Results))
	for i, t := range sig.Results {
		results[i] = e.temp(t)
	}
	e.Code.Op(wasm.Block, wasm.Empty)
	for _, kind := range boxKinds {
		load, _, align := slotOps(kind)
		e.local(wasm.LocalGet, desc)
		e.Code.Mem(wasm.I32Load8U, 0, 8)
		e.i32(int(kind))
		e.Code.Op(wasm.I32Eq, wasm.If, wasm.Empty)
		if err := e.load(c.Value); err != nil {
			return err
		}
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.Code.Mem(load, align, 0)
		for _, v := range c.Args {
			if err := e.load(v); err != nil {
				return err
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
	if err := e.load(x.X); err != nil {
		return err
	}
	if err := e.load(x.Y); err != nil {
		return err
	}
	e.helper("interfaceEqual")
	if x.Op == token.NEQ {
		e.Code.Op(wasm.I32Eqz)
	}
	return nil
}
