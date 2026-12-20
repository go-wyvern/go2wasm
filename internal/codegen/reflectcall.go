package codegen

import (
	"go/types"
	"maps"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// One trampoline per Wasm signature, regardless of how many distinct Go
// types use it. Go assignment and visibility checks stay in package reflect.
type reflectCall struct{ invoke, adapter int }

func reflectShape(f wasm.Function) string {
	return string(f.Params) + ">" + string(f.Results)
}

// Reserve function indices before emitting any indirect call sites.
func (p *program) prepareReflectCalls(funcs []*ssa.Function) error {
	var call, makeFunc bool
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
	shapes := make(map[string]wasm.Function)
	seen := make(map[types.Type]bool)
	var visit func(types.Type)
	visit = func(t types.Type) {
		if seen[t] {
			return
		}
		seen[t] = true
		if n, ok := t.(*types.Named); ok && p.wantMethods && p.wantPointers && n.Obj().Pkg() == p.root.Pkg {
			visit(types.NewPointer(n))
		}
		if p.wantMethods {
			if n, ok := t.(*types.Named); ok && p.wantPointers && n.Obj().Pkg() == p.root.Pkg {
				visit(types.NewPointer(n))
			}
			// A method value omits the receiver. Method.Func passes it as the
			// first argument. Visit both shapes and any function parameters.
			for _, sel := range p.interfaceMethods(t) {
				if !sel.Obj().Exported() {
					continue
				}
				sig := sel.Type().(*types.Signature)
				visit(sig)
				if !types.IsInterface(t) {
					if f, err := signature(sig); err == nil {
						if receiver, err := representation(t); err == nil {
							f.Params = append([]byte{receiver}, f.Params...)
							shapes[reflectShape(f)] = f
						}
					}
				}
			}
		}
		switch u := t.Underlying().(type) {
		case *types.Signature:
			if f, err := signature(u); err == nil {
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
	p.reflectCalls = make(map[string]reflectCall)
	m := p.module
	p.firstType += len(shapes)
	if call && makeFunc {
		p.firstType += len(shapes)
	}
	add := func(f wasm.Function) int {
		id := len(m.Imports) + len(m.Functions)
		m.Functions = append(m.Functions, f)
		return id
	}
	for _, key := range slices.Sorted(maps.Keys(shapes)) {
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
	f, err := signature(sig)
	if err != nil {
		return err
	}
	c := e.reflectCalls[reflectShape(f)]
	init := emitter{program: e.program}
	for i, id := range []int{c.invoke, c.adapter} {
		if id == 0 {
			continue
		}
		init.address(base - 104 - 4*i)
		if err := init.tableHandle(id); err != nil {
			return err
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
