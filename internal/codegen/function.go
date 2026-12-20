package codegen

import (
	"fmt"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

type emitter struct {
	dead      map[ssa.Instruction][]int
	edgeDrops map[[2]int][]int
	wasm.Function
	unwindState
	*program
	tables            map[*ssa.Alloc]tableInit
	borrowed          map[*ssa.UnOp]bool
	locals            map[ssa.Value]int
	tuples            map[ssa.Value][]int
	roots             map[int]int // Wasm local index → byte offset in this shadow frame
	frame, pc, caller int
	traced            bool
	live              []byte // SSA registers saved at suspension (excludes compiler scratch)
	starts            []int
	cases, current    int
}

func (e *emitter) function(fn *ssa.Function) error {
	if e.guest {
		// A JavaScript caller may still hold an export or table reference after close.
		e.Code.Op(wasm.GlobalGet, dataBase)
		e.helper("nonnull")
		e.Code.Op(wasm.Drop)
	}
	for _, p := range fn.Params {
		t, err := representation(p.Type())
		if err != nil {
			return err
		}
		id := len(e.Params)
		e.locals[p] = id
		e.addRoot(id, p.Type())
		e.Params = append(e.Params, t)
	}
	results := fn.Signature.Results()
	for i := 0; i < results.Len(); i++ {
		t, err := representation(results.At(i).Type())
		if err != nil {
			return err
		}
		e.Results = append(e.Results, t)
	}
	for _, v := range fn.FreeVars {
		id, err := e.addLocal(v.Type())
		if err != nil {
			return err
		}
		e.locals[v] = id
	}
	// Allocate up front because a Phi can refer to a later block's result.
	for _, block := range fn.Blocks {
		for i := 0; i < len(block.Instrs); i++ {
			inst := block.Instrs[i]
			if x, ok := inst.(*ssa.UnOp); ok && i+1 < len(block.Instrs) && borrowHeader(x, block.Instrs[i+1]) {
				if e.borrowed == nil {
					e.borrowed = make(map[*ssa.UnOp]bool)
				}
				e.borrowed[x] = true
			}
			if alloc, ok := inst.(*ssa.Alloc); ok {
				i += e.matchTable(alloc, block.Instrs[i+1:])
			}
			v, ok := inst.(ssa.Value)
			if !ok {
				continue
			}
			if tuple, ok := v.Type().(*types.Tuple); ok {
				if next, ok := v.(*ssa.Next); ok {
					tuple = nextTuple(next)
				}
				for i := 0; i < tuple.Len(); i++ {
					id, err := e.addLocal(tuple.At(i).Type())
					if err != nil {
						return err
					}
					e.tuples[v] = append(e.tuples[v], id)
				}
				continue
			}
			typ := v.Type()
			if _, ok := v.(*ssa.Range); ok {
				// SSA uses an opaque iterator type. Its state lives on the GC heap.
				typ = types.NewPointer(types.Typ[types.Byte])
			}
			id, err := e.addLocal(typ)
			if err != nil {
				return fmt.Errorf("%s: %w", inst, err)
			}
			e.locals[v] = id
		}
	}
	e.prepareUnwind(fn)
	if e.suspends[fn] {
		e.live = append(append([]byte{}, e.Params...), e.Locals...)
	}
	if e.guest {
		// A host may wrap a script callback in its own closure. Associate
		// registrations with the calling guest, independent of code ownership.
		e.caller = e.scratch()
		e.i32(runtime.Owner)
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.local(wasm.LocalSet, e.caller)
		e.i32(runtime.Owner)
		e.Code.Op(wasm.GlobalGet, dataBase)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
	size := len(e.roots) * 4
	if e.trace != nil && e.trace.entries[fn] != 0 {
		size += 12
		if e.handles() {
			size += 12
		}
		e.traced = true
	}
	if size > 0 {
		e.frame = len(e.Params) + len(e.Locals)
		e.Locals = append(e.Locals, wasm.I32)
		e.i32(size)
		e.helper("enterFrame")
		e.local(wasm.LocalSet, e.frame)
		if e.traced {
			e.enterTrace(e.trace.entries[fn])
		}
	}
	for i, p := range fn.Params {
		if reference(p.Type()) || isFunc(p.Type()) || narrow(p.Type()) {
			e.local(wasm.LocalGet, i)
			e.normalize(p.Type())
			e.set(i)
		}
	}
	e.enterUnwind()
	e.captures(fn)
	return e.blocks(fn)
}

func (e *emitter) addLocal(t types.Type) (int, error) {
	kind, err := representation(t)
	if err != nil {
		return 0, err
	}
	id := len(e.Params) + len(e.Locals)
	e.Locals = append(e.Locals, kind)
	e.addRoot(id, t)
	return id, nil
}

func (e *emitter) addRoot(id int, t types.Type) {
	if reference(t) || isFunc(t) {
		e.roots[id] = len(e.roots) * 4
	}
}

func (e *emitter) local(op byte, id int) {
	e.Code.Op(op)
	e.Code.Index(id)
}

// Mirror reference locals into linear memory on every assignment, including
// loop back edges. The collector never needs access to the engine's own stack.
func (e *emitter) set(id int) {
	e.local(wasm.LocalSet, id)
	if off, ok := e.roots[id]; ok {
		e.local(wasm.LocalGet, e.frame)
		e.local(wasm.LocalGet, id)
		e.Code.Mem(wasm.I32Store, 2, off)
	}
}

func (e *emitter) instruction(block *ssa.BasicBlock, inst ssa.Instruction) error {
	if e.traced {
		if pc := e.trace.sites[inst]; pc != 0 {
			e.tracePC(pc)
		}
	}
	switch x := inst.(type) {
	case *ssa.Send:
		return e.send(x)
	case *ssa.Go:
		return e.spawn(x)
	case *ssa.Defer:
		return e.pushDefer(x)
	case *ssa.RunDefers:
		if e.handles() {
			e.runDefers(e.current+1, 0)
		}
		return nil
	case *ssa.Panic:
		return e.raise(x.X, 0, 0)
	case *ssa.Phi:
		return nil
	case *ssa.Return:
		// If only a synthetic yield closure contains defer, SSA may omit
		// RunDefers in the enclosing function. Drain the shared list and
		// reload the result cells in its recovery block before returning.
		if e.sharedHead && block != e.fn.Recover {
			e.deferHead()
			e.Code.Op(wasm.If, wasm.Empty)
			e.runDefers(e.starts[e.fn.Recover.Index], 1)
			e.Code.Op(wasm.End)
		}
		for _, v := range x.Results {
			if err := e.load(v); err != nil {
				return err
			}
		}
		e.leaveFrame()
		e.Code.Op(wasm.Return)
		return nil
	case *ssa.If:
		return e.branch(block, x.Cond)
	case *ssa.Jump:
		return e.branch(block, nil)
	case *ssa.MapUpdate:
		return e.mapUpdate(x)
	case *ssa.Store:
		return e.store(x)
	}
	v, ok := inst.(ssa.Value)
	if !ok {
		return fmt.Errorf("unsupported SSA instruction %T", inst)
	}
	if err := e.value(v); err != nil {
		return err
	}
	if ids, ok := e.tuples[v]; ok {
		for i := len(ids) - 1; i >= 0; i-- {
			e.set(ids[i])
		}
	} else if id, ok := e.locals[v]; ok {
		e.normalize(v.Type())
		e.set(id)
	}
	return nil
}

func (e *emitter) value(v ssa.Value) error {
	switch x := v.(type) {
	case *ssa.MakeChan:
		return e.makeChan(x)
	case *ssa.Select:
		return e.selectOp(x)
	case *ssa.MakeMap:
		return e.makeMap(x)
	case *ssa.Lookup:
		return e.mapLookup(x)
	case *ssa.Range:
		if !isString(x.X.Type()) {
			return e.mapRange(x)
		}
		if err := e.load(x.X); err != nil {
			return err
		}
		e.helper("stringRange")
	case *ssa.Next:
		if !x.IsString {
			return e.mapNext(x)
		}
		if err := e.load(x.Iter); err != nil {
			return err
		}
		e.helper("stringNext")
	case *ssa.MakeInterface:
		return e.makeInterface(x)
	case *ssa.ChangeInterface:
		return e.changeInterface(x)
	case *ssa.TypeAssert:
		return e.typeAssert(x)
	case *ssa.MakeClosure:
		return e.makeClosure(x)
	case *ssa.BinOp:
		if isString(x.X.Type()) {
			return e.stringBinary(x)
		}
		if isComplex(x.X.Type()) {
			return e.complexBinary(x)
		}
		if _, ok := x.X.Type().Underlying().(*types.Interface); ok {
			return e.interfaceCompare(x)
		}
		return e.binary(x)
	case *ssa.UnOp:
		if x.Op == token.ARROW {
			return e.receive(x)
		}
		if x.Op == token.MUL {
			if err := e.checkedPointer(x.X); err != nil {
				return err
			}
			if e.borrowed[x] {
				return nil
			}
			return e.read(x.Type())
		}
		if isComplex(x.X.Type()) {
			return e.complexUnary(x)
		}
		return e.unary(x)
	case *ssa.Convert:
		return e.convert(x.X, x.Type())
	case *ssa.ChangeType:
		return e.load(x.X)
	case *ssa.Call:
		return e.call(x)
	case *ssa.Extract:
		e.local(wasm.LocalGet, e.tuples[x.Tuple][x.Index])
	case *ssa.Alloc:
		sz, err := storageSize(x.Type().Underlying().(*types.Pointer).Elem())
		if err != nil {
			return err
		}
		if len(*x.Referrers()) == 0 {
			// SSA can conservatively mark even a discarded address as heap.
			// The local is never read, so its address is unobservable.
			e.i32(0)
			return nil
		}
		if sz == 0 || (sz <= runtime.ShadowBytes && readOnlyLocal(x)) {
			e.zeroSize = max(1, e.zeroSize, sz)
			e.address(e.zeroBase)
			return nil
		}
		e.i32(sz)
		if !e.guest && pointerFree(x.Type().Underlying().(*types.Pointer).Elem()) {
			e.helper("allocRaw")
		} else {
			e.helper("alloc")
		}
	case *ssa.FieldAddr:
		return e.field(x.X, x.Field, true)
	case *ssa.Field:
		return e.field(x.X, x.Field, false)
	case *ssa.IndexAddr:
		return e.index(x.X, x.Index, true)
	case *ssa.Index:
		return e.index(x.X, x.Index, false)
	case *ssa.MakeSlice:
		return e.makeSlice(x)
	case *ssa.Slice:
		return e.slice(x)
	case *ssa.SliceToArrayPointer:
		return e.sliceToArray(x)
	default:
		return fmt.Errorf("unsupported SSA instruction %T", v)
	}
	return nil
}

// An aggregate load normally takes a snapshot. The immediately following
// consumer can read a slice or string header in place if the header itself
// cannot escape or be mutated before the consumer has read its fields.
func borrowHeader(x *ssa.UnOp, next ssa.Instruction) bool {
	if x.Op != token.MUL || len(*x.Referrers()) != 1 || (*x.Referrers())[0] != next {
		return false
	}
	if _, slice := x.Type().Underlying().(*types.Slice); !slice && !isString(x.Type()) {
		return false
	}
	switch n := next.(type) {
	case *ssa.Index:
		return n.X == x
	case *ssa.IndexAddr:
		return n.X == x
	case *ssa.Call:
		b, ok := n.Call.Value.(*ssa.Builtin)
		return ok && (b.Name() == "len" || b.Name() == "cap")
	}
	return false
}

// A zero local whose address is only used to read fields or array
// elements can share the immutable zero region. Keep the normal index
// computation so dynamic out-of-range accesses still panic.
func readOnlyLocal(v ssa.Value) bool {
	for _, ref := range *v.Referrers() {
		switch x := ref.(type) {
		case *ssa.IndexAddr:
			if !readOnlyLocal(x) {
				return false
			}
		case *ssa.FieldAddr:
			if !readOnlyLocal(x) {
				return false
			}
		case *ssa.UnOp:
			if x.Op != token.MUL {
				return false
			}
		default:
			return false
		}
	}
	return true
}
