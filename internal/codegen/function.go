package codegen

import (
	"fmt"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

type emitter struct {
	wasm.Function
	indices map[*ssa.Function]int
	locals  map[ssa.Value]int
	pc      int
}

func (e *emitter) function(fn *ssa.Function) error {
	for _, p := range fn.Params {
		t, err := scalar(p.Type())
		if err != nil {
			return err
		}
		e.locals[p] = len(e.Params)
		e.Params = append(e.Params, t)
	}
	results := fn.Signature.Results()
	switch results.Len() {
	case 0:
	case 1:
		t, err := scalar(results.At(0).Type())
		if err != nil {
			return err
		}
		e.Results = []byte{t}
	default:
		return fmt.Errorf("multiple results are unsupported")
	}

	// Allocate up front because a Phi can refer to a later block's result.
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			v, ok := inst.(ssa.Value)
			if !ok {
				continue
			}
			if tuple, ok := v.Type().(*types.Tuple); ok && tuple.Len() == 0 {
				continue // void call
			}
			t, err := scalar(v.Type())
			if err != nil {
				return fmt.Errorf("%s: %w", inst, err)
			}
			e.locals[v] = len(e.Params) + len(e.Locals)
			e.Locals = append(e.Locals, t)
		}
	}

	return e.blocks(fn)
}

func (e *emitter) local(op byte, id int) {
	e.Code.Op(op)
	e.Code.Index(id)
}

func (e *emitter) instruction(block *ssa.BasicBlock, inst ssa.Instruction) error {
	switch x := inst.(type) {
	case *ssa.Phi:
		return nil // emitted on incoming edges
	case *ssa.Return:
		for _, v := range x.Results {
			if err := e.load(v); err != nil {
				return err
			}
		}
		e.Code.Op(wasm.Return)
		return nil
	case *ssa.If:
		return e.branch(block, x.Cond)
	case *ssa.Jump:
		return e.branch(block, nil)
	case *ssa.BinOp:
		if err := e.binary(x); err != nil {
			return err
		}
	case *ssa.UnOp:
		if err := e.unary(x); err != nil {
			return err
		}
	case *ssa.Convert:
		if err := e.convert(x.X, x.Type()); err != nil {
			return err
		}
	case *ssa.ChangeType:
		if err := e.load(x.X); err != nil {
			return err
		}
	case *ssa.Call:
		id, ok := e.indices[x.Common().StaticCallee()]
		if !ok {
			return fmt.Errorf("only direct calls to package functions are supported")
		}
		for _, v := range x.Common().Args {
			if err := e.load(v); err != nil {
				return err
			}
		}
		e.Code.Op(wasm.Call)
		e.Code.Index(id)
	default:
		return fmt.Errorf("unsupported SSA instruction %T", inst)
	}
	if id, ok := e.locals[inst.(ssa.Value)]; ok {
		e.local(wasm.LocalSet, id)
	}
	return nil
}
