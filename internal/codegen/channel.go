package codegen

import (
	"fmt"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func (e *emitter) makeChan(x *ssa.MakeChan) error {
	if err := e.checkedCount(x.Size, runtime.FaultMakeChan); err != nil {
		return err
	}
	if e.layout.Size(x.Type().Underlying().(*types.Chan).Elem()) == 0 {
		e.i32(1)
	} else {
		e.i32(0)
	}
	e.helper("makeChan")
	return nil
}

func (e *emitter) channelBuiltin(name string, ch ssa.Value) error {
	switch name {
	case "len":
		if err := e.sliceWord(ch, runtime.ChanLen); err != nil {
			return err
		}
		e.widenInt()
		return nil
	case "cap":
		if err := e.sliceWord(ch, runtime.ChanCap); err != nil {
			return err
		}
		e.widenInt()
		return nil
	case "close":
		if err := e.load(ch); err != nil {
			return err
		}
		e.helper("closeChan")
		return nil
	}
	return fmt.Errorf("unsupported channel builtin %s", name)
}

// Operand evaluation has already happened in SSA order, including send
// values on disabled cases. On resumption the runtime supplies the original
// operation with the winning value, without re-evaluating any operands.
func (e *emitter) communicate(states []*ssa.SelectState, blocking bool) (int, error) {
	op := e.scratch()
	e.i32(len(states))
	e.helper("beginComm")
	e.local(wasm.LocalTee, op)
	e.Code.Op(wasm.If, wasm.Empty)
	for i, s := range states {
		base := runtime.CommHeader + i*runtime.CaseBytes
		e.local(wasm.LocalGet, op)
		if err := e.load(s.Chan); err != nil {
			return 0, err
		}
		e.Code.Mem(wasm.I32Store, 2, base+runtime.CaseChannel)
		if s.Dir == types.SendOnly {
			e.local(wasm.LocalGet, op)
			e.i32(1)
			e.Code.Mem(wasm.I32Store, 2, base+runtime.CaseSend)
			kind, err := e.representation(s.Send.Type())
			if err != nil {
				return 0, err
			}
			e.local(wasm.LocalGet, op)
			if err := e.load(s.Send); err != nil {
				return 0, err
			}
			_, store, align := slotOps(kind)
			e.Code.Mem(store, align, base+runtime.CaseValue)
		}
	}
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, op)
	if blocking {
		e.i32(1)
	} else {
		e.i32(0)
	}
	e.helper("communicate")
	e.local(wasm.LocalSet, op)
	e.faultGuard()
	return op, nil
}

func (e *emitter) send(x *ssa.Send) error {
	_, err := e.communicate([]*ssa.SelectState{{Dir: types.SendOnly, Chan: x.Chan, Send: x.X}}, true)
	return err
}

func (e *emitter) received(op int) {
	e.local(wasm.LocalGet, op)
	e.Code.Mem(wasm.I32Load, 2, runtime.CommStatus)
	e.i32(runtime.CommOK)
	e.Code.Op(wasm.I32Eq)
}

func (e *emitter) receivedValue(op, index int, ch ssa.Value) error {
	t := ch.Type().Underlying().(*types.Chan).Elem()
	kind, err := e.representation(t)
	if err != nil {
		return err
	}
	load, _, align := slotOps(kind)
	e.local(wasm.LocalGet, op)
	e.Code.Mem(load, align, runtime.CommHeader+index*runtime.CaseBytes+runtime.CaseValue)
	// An unchosen or closed receive has a zero slot. A struct or array
	// may be larger than the reserved zero header at address zero.
	switch t.Underlying().(type) {
	case *types.Struct, *types.Array:
		ptr := e.scratch()
		e.local(wasm.LocalTee, ptr)
		e.zeroSize = max(e.zeroSize, e.layout.Size(t), 1)
		e.address(e.zeroBase)
		e.local(wasm.LocalGet, ptr)
		e.Code.Op(wasm.Select)
	}
	return nil
}

func (e *emitter) receive(x *ssa.UnOp) error {
	op, err := e.communicate([]*ssa.SelectState{{Dir: types.RecvOnly, Chan: x.X}}, true)
	if err != nil {
		return err
	}
	if err := e.receivedValue(op, 0, x.X); err != nil {
		return err
	}
	if x.CommaOk {
		e.received(op)
	}
	return nil
}

// SSA orders the tuple as (state index, receive OK, one slot per receive).
// The first index counts sends too. A default selection has index -1.
func (e *emitter) selectOp(x *ssa.Select) error {
	op, err := e.communicate(x.States, x.Blocking)
	if err != nil {
		return err
	}
	e.local(wasm.LocalGet, op)
	e.Code.Mem(wasm.I32Load, 2, runtime.CommIndex)
	if e.layout.Wide() {
		e.Code.Op(wasm.I64ExtendI32S)
	}
	e.received(op)
	for i, s := range x.States {
		if s.Dir == types.RecvOnly {
			if err := e.receivedValue(op, i, s.Chan); err != nil {
				return err
			}
		}
	}
	return nil
}

// Reflect's cases are dynamic. Stage them in the same traced operation
// record used by SSA select. A suspended task resumes from its saved record
// and must not inspect or enqueue the cases a second time.
func (e *emitter) reflectSelect(cases, blocking ssa.Value) error {
	op := e.scratch()
	if err := e.sliceWord(cases, 4); err != nil {
		return err
	}
	e.helper("beginComm")
	e.local(wasm.LocalTee, op)
	e.Code.Op(wasm.If, wasm.Empty)
	e.local(wasm.LocalGet, op)
	e.i32(runtime.CommHeader)
	e.Code.Op(wasm.I32Add)
	if err := e.sliceWord(cases, 0); err != nil {
		return err
	}
	if err := e.sliceWord(cases, 4); err != nil {
		return err
	}
	e.i32(runtime.CaseBytes)
	e.Code.Op(wasm.I32Mul)
	e.Code.Copy()
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, op)
	if err := e.load(blocking); err != nil {
		return err
	}
	e.helper("communicate")
	e.local(wasm.LocalSet, op)
	e.faultGuard()

	// Copy the winning slot into the rooted input array before another
	// allocation can reuse the shadow frame or reclaim the saved record.
	e.received(op)
	e.Code.Op(wasm.If, wasm.Empty)
	offset := e.scratch()
	e.local(wasm.LocalGet, op)
	e.Code.Mem(wasm.I32Load, 2, runtime.CommIndex)
	e.i32(runtime.CaseBytes)
	e.Code.Op(wasm.I32Mul)
	e.local(wasm.LocalSet, offset)
	if err := e.sliceWord(cases, 0); err != nil {
		return err
	}
	e.local(wasm.LocalGet, offset)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalGet, op)
	e.local(wasm.LocalGet, offset)
	e.Code.Op(wasm.I32Add)
	e.Code.Mem(wasm.I64Load, 3, runtime.CommHeader+runtime.CaseValue)
	e.Code.Mem(wasm.I64Store, 3, runtime.CaseValue)
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, op)
	e.Code.Mem(wasm.I32Load, 2, runtime.CommIndex)
	if e.layout.Wide() {
		e.Code.Op(wasm.I64ExtendI32S)
	}
	e.received(op)
	return nil
}
