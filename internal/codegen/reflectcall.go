package codegen

import (
	"go/types"
	"maps"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// One trampoline per Wasm signature, regardless of how many distinct Go
// types use it. Go assignment and visibility checks stay in package reflect.
type reflectCall struct {
	invoke, adapter int
	external        bool // invoke and adapter are fixed host handles, not function indices
}

func reflectShape(f wasm.Function) string {
	return string(f.Params) + ">" + string(f.Results)
}

// Reserve function indices before emitting any indirect call sites.
func (p *program) prepareReflectCalls(funcs []*ssa.Function) error {
	var call, makeFunc bool
	// A linked host may be reflected by a guest even when its own source does
	// not import reflect.  Host-owned type descriptors therefore need the
	// invoke trampolines eagerly; otherwise a guest calling a method obtained
	// from an interface value sees a nil invoke handle and traps.  Standalone
	// modules and guests keep the existing demand-driven behavior.
	if p.hostPath != "" {
		call = true
		makeFunc = true
	}
	for _, fn := range funcs {
		if fn.Pkg != nil && fn.Pkg.Pkg.Path() == "reflect" {
			switch fn.Name() {
			case "callReflect":
				call = true
			case "MakeFunc":
				makeFunc = true
			}
		}
	}
	if !call && !makeFunc {
		return nil
	}
	resolver := emitter{program: p}
	shapes := make(map[string]wasm.Function)
	seen := make(map[types.Type]bool)
	var visit func(types.Type)
	visit = func(t types.Type) {
		if seen[t] {
			return
		}
		seen[t] = true
		if p.guest && (len(p.sharedTypes) != 0 || p.lookupType != nil) && len(p.sharedReflectCalls) != 0 {
			key := interfaceKey{emitter: &resolver}
			key.typ(t)
			if _, shared := p.sharedType(key.String()); shared {
				// reflectType reuses this complete host record, including its
				// invocation/binding handles. No guest trampoline or recursive
				// walk of the host package's fields and method sets is needed.
				return
			}
		}
		if n, ok := t.(*types.Named); ok && p.wantMethods && p.wantPointers && n.Obj().Pkg() == p.root.Pkg {
			visit(types.NewPointer(n))
		}
		if p.wantMethods {
			// A method value omits the receiver. Method.Func passes it as the
			// first argument. Visit both shapes and any function parameters.
			isInterface := types.IsInterface(t)
			for _, sel := range p.interfaceMethods(t) {
				if !sel.Obj().Exported() {
					continue
				}
				// A promoted method copied from a host descriptor already
				// carries its bound and unbound invocation handles.
				if p.guest && len(p.sharedReflectCalls) != 0 && len(sel.Index()) > 1 && !isInterface && p.hasImportedAdapter(sel) {
					if ancestor := resolver.firstSharedAncestor(sel); ancestor != nil && ancestor.depth != 0 {
						continue
					}
				}
				sig := sel.Type().(*types.Signature)
				visit(sig)
				if !isInterface {
					if f, err := p.signature(sig); err == nil {
						if receiver, err := p.representation(t); err == nil {
							f.Params = append([]byte{receiver}, f.Params...)
							shapes[reflectShape(f)] = f
						}
					}
				}
			}
		}
		switch u := t.Underlying().(type) {
		case *types.Signature:
			if f, err := p.signature(u); err == nil {
				shapes[reflectShape(f)] = f
			}
			for _, tup := range []*types.Tuple{u.Params(), u.Results()} {
				for i := range tup.Len() {
					visit(tup.At(i).Type())
				}
			}
		case *types.Struct:
			for i := range u.NumFields() {
				visit(u.Field(i).Type())
			}
		case *types.Map:
			visit(u.Key())
			visit(u.Elem())
		case *types.Pointer:
			visit(u.Elem())
		case *types.Array:
			visit(u.Elem())
		case *types.Slice:
			visit(u.Elem())
		case *types.Chan:
			visit(u.Elem())
		}
	}
	for _, fn := range funcs {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if x, ok := inst.(*ssa.MakeInterface); ok {
					visit(x.X.Type())
				}
			}
		}
	}
	// Host descriptors are emitted for each shared named type, including
	// types returned directly from public functions and never boxed by host
	// code. Reserve the same method/function shapes before those descriptors
	// are built so their reflect invocation and binding handles are usable by
	// future guests.
	if !p.guest && p.hostPath != "" {
		for _, pkg := range p.apiPackages() {
			for _, name := range pkg.Pkg.Scope().Names() {
				switch obj := pkg.Pkg.Scope().Lookup(name).(type) {
				case *types.TypeName:
					if n, ok := types.Unalias(obj.Type()).(*types.Named); ok && n.TypeParams().Len() == 0 && !types.IsInterface(n) {
						visit(n)
						visit(types.NewPointer(n))
					}
				case *types.Func:
					if obj.Signature().TypeParams().Len() == 0 {
						visit(obj.Type())
					}
				}
			}
		}
	}
	p.reflectCalls = make(map[string]reflectCall)
	m := p.module
	localShapes := 0
	for key := range shapes {
		shared, ok := p.sharedReflectCalls[key]
		if p.guest && ok && (!call || shared.Invoke != 0) && (!makeFunc || shared.Adapter != 0) {
			p.reflectCalls[key] = reflectCall{invoke: shared.Invoke, adapter: shared.Adapter, external: true}
		} else {
			localShapes++
		}
	}
	p.firstType += localShapes
	if call && makeFunc {
		p.firstType += localShapes
	}
	add := func(f wasm.Function) int {
		id := len(m.Imports) + len(m.Functions)
		m.Functions = append(m.Functions, f)
		return id
	}
	for _, key := range slices.Sorted(maps.Keys(shapes)) {
		if p.reflectCalls[key].external {
			continue
		}
		f := shapes[key]
		var c reflectCall
		if call {
			c.invoke = add(p.reflectInvoke(f))
		}
		if makeFunc {
			c.adapter = add(p.reflectAdapter(f))
		}
		p.reflectCalls[key] = c
	}
	return nil
}

func (e *emitter) bindReflectCall(base int, sig *types.Signature) error {
	if e.reflectCalls == nil {
		return nil
	}
	f, err := e.signature(sig)
	if err != nil {
		return err
	}
	c := e.reflectCalls[reflectShape(f)]
	init := emitter{program: e.program}
	for i, id := range []int{c.invoke, c.adapter} {
		if id == 0 {
			continue
		}
		init.address(base - e.reflectOffset(104) - 4*i)
		if c.external {
			init.i32(id)
		} else {
			if err := init.tableHandle(id); err != nil {
				return err
			}
		}
		if i == 0 {
			init.integer(wasm.I32, runtime.Named)
			init.Code.Op(wasm.I32Or)
		}
		init.Code.Mem(wasm.I32Store, 2, 0)
	}
	e.typeInit = append(e.typeInit, init.Code...)
	return nil
}

// Publish all host trampoline shapes, including ones not needed by the host's
// own values yet. Future guests can use the same handles for any compatible Go
// signature without adding module-local invocation and binding wrappers.
func (p *program) exportReflectCalls() (map[string]linker.ReflectCall, error) {
	if p.guest || len(p.sharedPaths) == 0 || len(p.reflectCalls) == 0 {
		return nil, nil
	}
	result := make(map[string]linker.ReflectCall, len(p.reflectCalls))
	for _, key := range slices.Sorted(maps.Keys(p.reflectCalls)) {
		c := p.reflectCalls[key]
		var exported linker.ReflectCall
		for i, id := range []int{c.invoke, c.adapter} {
			if id == 0 {
				continue
			}
			// tableHandle appends an undeclared function while respecting the
			// reserved guest group. Its emitted constant is intentionally unused.
			e := emitter{program: p}
			if err := e.tableHandle(id); err != nil {
				return nil, err
			}
			handle := slices.Index(p.module.Declared, id) + 1
			if i == 0 {
				exported.Invoke = handle
			} else {
				exported.Adapter = handle
			}
		}
		result[key] = exported
	}
	return result, nil
}

func (e *emitter) reflectIndirect(f wasm.Function) {
	e.helper("target")
	e.Code.Op(wasm.CallIndirect)
	e.Code.Index(e.firstType + len(e.module.Types))
	e.Code.Index(0)
	e.module.Types = append(e.module.Types, f)
}

// func(function word, slots unsafe.Pointer). The caller owns the slots,
// including all aggregate snapshots, until the typed callee returns.
func (p *program) reflectInvoke(f wasm.Function) wasm.Function {
	e := emitter{program: p}
	e.Params = []byte{wasm.I32, wasm.I32}
	for i, k := range f.Params {
		op, _, a := slotOps(k)
		e.local(wasm.LocalGet, 1)
		e.Code.Mem(op, a, 8*i)
	}
	e.local(wasm.LocalGet, 0)
	e.reflectIndirect(f)
	for i := len(f.Results) - 1; i >= 0; i-- {
		k := f.Results[i]
		id := e.temp(k)
		e.local(wasm.LocalSet, id)
		e.local(wasm.LocalGet, 1)
		e.local(wasm.LocalGet, id)
		_, op, a := slotOps(k)
		e.Code.Mem(op, a, 8*(len(f.Params)+i))
	}
	e.Code.Op(wasm.End)
	return e.Function
}

// A MakeFunc closure stores its typed dispatch handle followed by the
// ordinary Go closure implementing func(unsafe.Pointer) unsafe.Pointer.
// Returning the frame pointer also restores it after a callback suspends.
func (p *program) reflectAdapter(f wasm.Function) wasm.Function {
	e := emitter{program: p}
	e.Params = f.Params
	e.Results = f.Results
	ptr := e.temp(wasm.I32)
	e.i32(8 * max(1, len(f.Params)+len(f.Results)))
	e.helper("alloc")
	e.local(wasm.LocalSet, ptr)
	for i, k := range f.Params {
		_, op, a := slotOps(k)
		e.local(wasm.LocalGet, ptr)
		e.local(wasm.LocalGet, i)
		e.Code.Mem(op, a, 8*i)
	}
	e.local(wasm.LocalGet, ptr)
	e.word(runtime.Environment)
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.reflectIndirect(wasm.Function{Params: []byte{wasm.I32}, Results: []byte{wasm.I32}})
	e.local(wasm.LocalTee, ptr)
	e.Code.Op(wasm.I32Eqz, wasm.If, wasm.Empty)
	e.zeroReturn()
	e.Code.Op(wasm.End)
	for i, k := range f.Results {
		op, _, a := slotOps(k)
		e.local(wasm.LocalGet, ptr)
		e.Code.Mem(op, a, 8*(len(f.Params)+i))
	}
	e.Code.Op(wasm.End)
	return e.Function
}
