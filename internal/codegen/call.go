package codegen

import (
	"fmt"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func (e *emitter) helper(name string) {
	id, ok := e.helpers[name]
	if !ok {
		panic("codegen: missing runtime helper " + name)
	}
	e.Code.Op(wasm.Call)
	e.Code.Index(id)
}

func (e *emitter) call(x *ssa.Call) error {
	c := x.Common()
	if b, ok := c.Value.(*ssa.Builtin); ok {
		return e.builtin(b.Name(), c.Args)
	}
	fn := c.StaticCallee()
	if fn == nil {
		return fmt.Errorf("indirect calls are unsupported")
	}
	if e.intrinsics && fn.Blocks == nil {
		return e.intrinsic(fn.Name(), c.Args)
	}
	id, ok := e.indices[fn]
	if !ok {
		if fn.Pkg != nil && fn.Pkg.Pkg.Path() == "runtime" && fn.Name() == "GC" {
			e.helper("collect")
			return nil
		}
		return fmt.Errorf("unsupported call to %s", fn)
	}
	for _, v := range c.Args {
		if err := e.load(v); err != nil {
			return err
		}
	}
	e.Code.Op(wasm.Call)
	e.Code.Index(id)
	return nil
}

// Only declarations in the private embedded runtime are lowered here.
func (e *emitter) intrinsic(name string, args []ssa.Value) error {
	for i, v := range args {
		if name == "zero" && i == 1 {
			e.i32(0)
		}
		if err := e.load(v); err != nil {
			return err
		}
	}
	switch name {
	case "load":
		e.Code.Mem(wasm.I32Load, 2, 0)
	case "store":
		e.Code.Mem(wasm.I32Store, 2, 0)
	case "pages":
		e.Code.Op(wasm.MemorySize, 0)
	case "grow":
		e.Code.Op(wasm.MemoryGrow, 0)
	case "move":
		e.Code.Copy()
	case "zero":
		e.Code.Fill()
	case "trap":
		e.Code.Op(wasm.Unreachable)
	default:
		return fmt.Errorf("unknown runtime primitive %s", name)
	}
	return nil
}
