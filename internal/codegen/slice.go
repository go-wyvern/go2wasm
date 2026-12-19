package codegen

import (
	"fmt"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Word offsets in the in-memory slice header are data=0, len=4, cap=8.
func (e *emitter) sliceWord(v ssa.Value, offset int) error {
	if err := e.load(v); err != nil {
		return err
	}
	e.Code.Mem(wasm.I32Load, 2, offset)
	return nil
}

func (e *emitter) makeSlice(x *ssa.MakeSlice) error {
	if err := e.count(x.Len); err != nil {
		return err
	}
	if err := e.count(x.Cap); err != nil {
		return err
	}
	e.i32(abi.Size(x.Type().Underlying().(*types.Slice).Elem()))
	e.helper("makeSlice")
	return nil
}

func (e *emitter) slice(x *ssa.Slice) error {
	if isString(x.X.Type()) {
		return e.subString(x)
	}
	var array *types.Array
	switch u := x.X.Type().Underlying().(type) {
	case *types.Pointer:
		array = u.Elem().Underlying().(*types.Array)
		if err := e.checkedPointer(x.X); err != nil {
			return err
		}
		e.i32(int(array.Len()))
	case *types.Slice:
		if err := e.sliceWord(x.X, 0); err != nil {
			return err
		}
		if err := e.sliceWord(x.X, 8); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported slice of %s", x.X.Type())
	}
	for i, bound := range []ssa.Value{x.Low, x.High, x.Max} {
		switch {
		case bound != nil:
			if err := e.count(bound); err != nil {
				return err
			}
		case i == 0:
			e.i32(0)
		case array != nil:
			e.i32(int(array.Len()))
		default:
			if err := e.sliceWord(x.X, 4*i); err != nil {
				return err
			}
		}
	}
	e.i32(abi.Size(x.Type().Underlying().(*types.Slice).Elem()))
	e.helper("subSlice")
	return nil
}

func (e *emitter) builtin(name string, args []ssa.Value) error {
	if len(args) == 0 {
		return fmt.Errorf("unsupported builtin %s", name)
	}
	if name == "complex" || name == "real" || name == "imag" {
		return e.complexBuiltin(name, args)
	}
	if isChan(args[0].Type()) {
		return e.channelBuiltin(name, args[0])
	}
	if isMap(args[0].Type()) {
		return e.mapBuiltin(name, args)
	}
	if name == "len" && isString(args[0].Type()) {
		return e.sliceWord(args[0], 4)
	}
	if name == "min" || name == "max" {
		return e.minMax(name, args)
	}
	t, ok := args[0].Type().Underlying().(*types.Slice)
	if !ok {
		return fmt.Errorf("unsupported builtin %s on %s", name, args[0].Type())
	}
	switch name {
	case "len":
		return e.sliceWord(args[0], 4)
	case "cap":
		return e.sliceWord(args[0], 8)
	case "copy", "append", "clear":
		for _, v := range args {
			if err := e.load(v); err != nil {
				return err
			}
		}
		e.i32(abi.Size(t.Elem()))
		e.helper(name + "Slice")
		return nil
	}
	return fmt.Errorf("unsupported builtin %s", name)
}
