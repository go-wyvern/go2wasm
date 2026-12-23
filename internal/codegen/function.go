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
	inlineCells     map[*ssa.Alloc]bool
	inlineScalars   map[ssa.Value]bool
	directLoop      bool
	checked         [4]ssa.Value
	numChecked      int
	checkedPointers map[ssa.Value]bool
	registerCells   map[*ssa.Alloc]bool
	frameCells      map[*ssa.Alloc]int
	frameBytes      int
	stackSnapshots  map[ssa.Value]int
	currentSnapshot int
	resultPlan      *resultCellPlan
	resultParam     int
	resultCalls     map[*ssa.Call]resultFrameCell
	resultRootSlots map[int]resultFrameCell
	deferEnv        map[*ssa.Defer]int
	unboxed         map[*ssa.MakeInterface]bool
	byteViews       map[*ssa.Convert]bool
	dead            map[ssa.Instruction][]int
	edgeDrops       map[[2]int][]int
	wasm.Function
	unwindState
	*program
	fields      map[*ssa.FieldAddr]int
	resets      map[*ssa.Alloc][]*ssa.FieldAddr
	wrappers    map[*ssa.Alloc]*ssa.Store
	tables      map[*ssa.Alloc]tableInit
	borrowed    map[*ssa.UnOp]bool
	truncations map[*ssa.Slice]bool
	paramInits  map[*ssa.Alloc]*ssa.Store
	sliceTemps  map[ssa.Value]*types.Array
	tempBoxes   map[*ssa.MakeInterface]int
	tempLengths map[*ssa.Call]int
	tempOffset  int
	tempSize    int
	locals      map[ssa.Value]int
	tuples      map[ssa.Value][]int
	bodyBuffers
	frame, pc, caller int
	traced            bool
	tracedPC          int // last explicit PC within this uninterrupted block
	cases, current    int
}

func (e *emitter) function(fn *ssa.Function) error {
	if e.resultPlan != nil {
		e.borrowed = make(map[*ssa.UnOp]bool, len(e.resultPlan.loads))
		for load := range e.resultPlan.loads {
			e.borrowed[load] = true
		}
	}
	if e.guest && e.guestEnter == 0 {
		// A JavaScript caller may still hold an export or table reference after close.
		e.Code.Op(wasm.GlobalGet, dataBase)
		e.helper("nonnull")
		e.Code.Op(wasm.Drop)
	}
	e.Params = make([]byte, 0, len(fn.Params))
	for _, p := range fn.Params {
		t, err := e.localRepresentation(p.Type())
		if err != nil {
			return err
		}
		id := len(e.Params)
		e.locals[p] = id
		e.addRoot(id, p.Type())
		e.Params = append(e.Params, t)
	}
	if e.resultPlan != nil {
		e.resultParam = len(e.Params)
		e.addRoot(e.resultParam, types.NewPointer(types.Typ[types.Byte]))
		e.Params = append(e.Params, wasm.I32)
	}
	results := fn.Signature.Results()
	e.Results = make([]byte, 0, results.Len())
	for i := 0; i < results.Len(); i++ {
		t, err := e.localRepresentation(results.At(i).Type())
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
	// Count resume cases while assigning locals. A folded initializer
	// has neither calls nor suspension points.
	unwind := e.usesUnwind(fn)
	handles := unwind && fn.Recover != nil
	e.starts = resizeBodyBuffer(e.starts, len(fn.Blocks))
	for _, block := range fn.Blocks {
		e.starts[block.Index] = e.cases
		e.cases++
		for i := 0; i < len(block.Instrs); i++ {
			inst := block.Instrs[i]
			if _, drain := inst.(*ssa.RunDefers); drain && handles || e.canSuspend(inst) {
				e.cases++
			}
			// Piggyback on the local assignment pass. Folded constant tables
			// contain no calls and may otherwise dominate the unwind scan.
			if !e.needsRecover && e.panicFn != nil {
				if call, ok := inst.(ssa.CallInstruction); ok {
					c := call.Common()
					if b, ok := c.Value.(*ssa.Builtin); ok && b.Name() == "recover" {
						e.needsRecover = true
					} else if target := c.StaticCallee(); target != nil && target.Pkg != nil && target.Pkg.Pkg.Path() == "reflect" && target.Name() == "relayRecover" {
						e.needsRecover = true
					}
				}
			}
			if x, ok := inst.(*ssa.Convert); ok && e.borrowBytes(x, block.Instrs[i+1:]) {
				if e.byteViews == nil {
					e.byteViews = make(map[*ssa.Convert]bool)
				}
				e.byteViews[x] = true
			}
			if x, ok := inst.(*ssa.UnOp); ok && i+1 < len(block.Instrs) &&
				(borrowHeader(x, block.Instrs[i+1]) || e.borrowArgument(x, block.Instrs[i+1:]) || e.borrowReadOnlyAggregate(x, block.Instrs[i+1:])) {
				if e.borrowed == nil {
					e.borrowed = make(map[*ssa.UnOp]bool)
				}
				e.borrowed[x] = true
			}
			if x, ok := inst.(*ssa.Slice); ok && i > 0 && truncateInPlace(x, block.Instrs[i-1:]) {
				if e.truncations == nil {
					e.truncations = make(map[*ssa.Slice]bool)
				}
				e.truncations[x] = true
			}
			if cl, ok := inst.(*ssa.MakeClosure); ok && i+1 < len(block.Instrs) {
				if d, ok := block.Instrs[i+1].(*ssa.Defer); ok && d.Call.Value == cl && len(*cl.Referrers()) == 1 {
					if e.deferEnv == nil {
						e.deferEnv = make(map[*ssa.Defer]int)
					}
					e.deferEnv[d] = 8 + 8*len(cl.Bindings)
				}
			}
			if alloc, ok := inst.(*ssa.Alloc); ok {
				if e.resultPlan != nil && e.resultPlan.allocs[alloc] {
					e.locals[alloc] = e.scratch()
					continue
				}
				if scalarCell(alloc) {
					id, err := e.addLocal(alloc.Type().Underlying().(*types.Pointer).Elem())
					if err != nil {
						return err
					}
					if e.registerCells == nil {
						e.registerCells = make(map[*ssa.Alloc]bool)
					}
					e.registerCells[alloc] = true
					e.locals[alloc] = id
					continue
				}
				if e.inlineCapture(alloc, block.Instrs[i+1:]) {
					if e.inlineCells == nil {
						e.inlineCells = make(map[*ssa.Alloc]bool)
					}
					e.inlineCells[alloc] = true
				}
				if !e.suspends[fn] && e.promoteFields(alloc) {
					continue
				}
				if store := readonlyParameter(alloc, block.Instrs[i+1:]); store != nil {
					if e.paramInits == nil {
						e.paramInits = make(map[*ssa.Alloc]*ssa.Store)
					}
					e.paramInits[alloc] = store
				} else if load := initializedStruct(alloc, block.Instrs[i+1:]); load != nil {
					if e.borrowed == nil {
						e.borrowed = make(map[*ssa.UnOp]bool)
					}
					e.borrowed[load] = true
					if init := e.wrapperInit(alloc, block.Instrs[i+1:]); init != nil {
						if e.wrappers == nil {
							e.wrappers = make(map[*ssa.Alloc]*ssa.Store)
						}
						e.wrappers[alloc] = init
					} else if !e.suspends[fn] && e.copiedSnapshot(load) && e.frameCell(alloc) {
						e.locals[alloc] = e.scratch()
						continue
					}
				} else {
					e.matchSliceTemp(alloc, block.Instrs[i+1:])
					i += e.matchTable(alloc, block.Instrs[i+1:])
					if !e.suspends[fn] && !e.inlineCells[alloc] && e.sliceTemps[alloc] == nil && e.frameCell(alloc) {
						e.locals[alloc] = e.scratch()
						continue
					}
				}
			}
			v, ok := inst.(ssa.Value)
			if !ok {
				continue
			}
			if tracePureScalar(inst) && e.inlineScalar(block, i, v) {
				continue
			}
			if e.sliceTemps[v] != nil {
				switch inst.(type) {
				case *ssa.IndexAddr:
					continue
				case *ssa.Alloc, *ssa.Slice:
					// Both addresses point inside this frame. The collector
					// scans the temporary itself, so mirroring the addresses
					// adds redundant roots at every level of a recursive call.
					// The call result can still point into the heap.
					e.locals[v] = e.scratch()
					continue
				}
			}
			if f, ok := inst.(*ssa.FieldAddr); ok {
				if _, promoted := e.fields[f]; promoted {
					continue
				}
			}
			if tuple, ok := v.Type().(*types.Tuple); ok {
				if next, ok := v.(*ssa.Next); ok {
					tuple = nextTuple(next)
				}
				if tuple.Len() == 0 {
					continue
				}
				if e.tuples == nil {
					e.tuples = make(map[ssa.Value][]int)
				}
				ids := make([]int, tuple.Len())
				for i := 0; i < tuple.Len(); i++ {
					id, err := e.addLocal(tuple.At(i).Type())
					if err != nil {
						return err
					}
					ids[i] = id
				}
				e.tuples[v] = ids
				continue
			}
			if e.suspends[fn] {
				// A resume can relocate a frame. An indexed slice header can
				// be rebased via resultRootSlots. Keep other snapshots local
				// to a single instruction that cannot suspend.
				refs := v.Referrers()
				immediate := refs != nil && len(*refs) == 1 && i+1 < len(block.Instrs) && (*refs)[0] == block.Instrs[i+1] && !e.canSuspend((*refs)[0])
				if immediate {
					if call, ok := v.(*ssa.Call); ok && !e.canSuspend(call) {
						e.matchResultCall(call)
					}
				}
				if immediate || indexedSliceHeader(v) {
					e.matchSnapshot(v)
				}
			} else {
				e.matchSnapshot(v)
				if call, ok := v.(*ssa.Call); ok {
					e.matchResultCall(call)
				}
			}
			if e.stackSnapshots[v] != 0 && pointerFree(v.Type()) {
				// This pointer-free value lives in the current shadow frame.
				// Mirroring its address cannot add a heap root.
				e.locals[v] = e.scratch()
				continue
			}
			typ := v.Type()
			if box, ok := v.(*ssa.MakeInterface); ok && localInterface(box) {
				if e.unboxed == nil {
					e.unboxed = make(map[*ssa.MakeInterface]bool)
				}
				e.unboxed[box] = true
				typ = box.X.Type()
			}
			var slot resultFrameCell
			if iter, ok := v.(*ssa.Range); ok {
				// A string range iterator is private to its loop. Its
				// only state is a string header and the next byte index.
				typ = types.NewPointer(types.Typ[types.Byte])
				size := e.layout.StringSize() + 4
				if !e.intrinsics && isString(iter.X.Type()) && size <= maxTempBytes-e.frameBytes {
					e.frameBytes += size
					slot = resultFrameCell{e.frameBytes, size}
				}
			}
			id, err := e.addLocal(typ)
			if err != nil {
				return fmt.Errorf("%s: %w", inst, err)
			}
			e.locals[v] = id
			if offset := e.stackSnapshots[v]; offset != 0 {
				slot = resultFrameCell{offset, e.layout.Size(v.Type())}
			} else if call, ok := v.(*ssa.Call); ok {
				slot = e.resultCalls[call]
			}
			if slot.size != 0 && !pointerFree(typ) {
				if e.resultRootSlots == nil {
					e.resultRootSlots = make(map[int]resultFrameCell)
				}
				e.resultRootSlots[id] = slot
			}
		}
	}
	leaf := e.registerLeaf(fn)
	if leaf {
		e.roots.reset()
	} else {
		e.elideTemporaryRoots(fn)
	}
	// Pointer-bearing result regions need the same last-use information as
	// their address registers, even inside an uninterrupted scalar region.
	for id := range e.resultRootSlots {
		if !e.roots.has(id) {
			e.roots.add(id)
		}
	}
	if unwind {
		e.prepareUnwind(fn)
	}
	if e.suspends[fn] {
		e.live = e.savedLocals(fn)
		e.shareBlockLocals(fn)
	}
	if e.guest {
		// A host may wrap a script callback in its own closure. Associate
		// registrations with the calling guest, independent of code ownership.
		e.caller = e.scratch()
		if e.guestEnter != 0 {
			e.Code.Op(wasm.Call)
			e.Code.Index(e.guestEnter)
		} else {
			e.switchOwner()
		}
		e.local(wasm.LocalSet, e.caller)
	}
	size := e.roots.bytes
	if !leaf && e.trace != nil && e.trace.entries[fn] != 0 {
		size += 12
		if e.handles() {
			size += 12
		}
		e.traced = true
	}
	e.tempOffset = size + e.frameBytes
	e.tempSize += e.frameBytes
	size += e.tempSize
	if size > 0 {
		e.frame = len(e.Params) + len(e.Locals)
		e.Locals = append(e.Locals, wasm.I32)
		e.enterFrame(size)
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
	if e.resultPlan != nil {
		e.local(wasm.LocalGet, e.resultParam)
		e.set(e.resultParam)
	}
	e.enterUnwind()
	e.captures(fn)
	return e.blocks(fn)
}

const smallFrameLimit = 128

func (e *emitter) enterFrame(size int) {
	if e.smallFrames == 0 || size > smallFrameLimit || size%4 != 0 {
		e.i32(size)
		e.helper("enterFrame")
	} else {
		e.Code.Op(wasm.Call)
		e.Code.Index(e.smallFrames + size/4 - 1)
	}
	e.local(wasm.LocalSet, e.frame)
}

func (e *emitter) smallFrame(size int) {
	// Check base <= limit-size before advancing the top. Even a zero
	// stack limit leaves the reserved static prefix below the stack.
	e.word(runtime.ShadowTop)
	e.local(wasm.LocalTee, e.frame)
	e.word(runtime.HeapBase)
	e.word(runtime.ShadowCapacity)
	e.Code.Op(wasm.I32Sub)
	e.word(runtime.ShadowLimit)
	e.Code.Op(wasm.I32Add)
	e.i32(size)
	e.Code.Op(wasm.I32Sub, wasm.I32GtU, wasm.If, wasm.Empty, wasm.Unreachable, wasm.End)
	e.i32(runtime.ShadowTop)
	e.local(wasm.LocalGet, e.frame)
	e.i32(size)
	e.Code.Op(wasm.I32Add)
	e.Code.Mem(wasm.I32Store, 2, 0)

	if size > 32 {
		e.local(wasm.LocalGet, e.frame)
		e.i32(0)
		e.i32(size)
		e.Code.Fill()
		return
	}
	off := 0
	for ; off+8 <= size; off += 8 {
		e.local(wasm.LocalGet, e.frame)
		e.integer(wasm.I64, 0)
		e.Code.Mem(wasm.I64Store, 2, off)
	}
	if off < size {
		e.local(wasm.LocalGet, e.frame)
		e.i32(0)
		e.Code.Mem(wasm.I32Store, 2, off)
	}
}

func (e *emitter) addLocal(t types.Type) (int, error) {
	kind, err := e.localRepresentation(t)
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
		e.roots.add(id)
	}
}

func (e *emitter) local(op byte, id int) {
	if uint(id) < 128 {
		e.Code = append(e.Code, op, byte(id))
		return
	}
	e.Code = append(e.Code, op)
	e.Code.Index(id)
}

// Mirror reference locals into linear memory on every assignment, including
// loop back edges. The collector never needs access to the engine's own stack.
func (e *emitter) set(id int) {
	e.local(wasm.LocalSet, id)
	if off, ok := e.roots.lookup(id); ok {
		e.local(wasm.LocalGet, e.frame)
		e.local(wasm.LocalGet, id)
		e.Code.Mem(wasm.I32Store, 2, off)
	}
}

func (e *emitter) instruction(block *ssa.BasicBlock, inst ssa.Instruction) error {
	if value, ok := inst.(ssa.Value); ok && e.inlineScalars[value] {
		return nil
	}
	if e.traced {
		if pc := e.trace.sites[inst]; pc != 0 {
			e.tracePC(pc)
		}
	}
	switch x := inst.(type) {
	case *ssa.Alloc:
		if e.resultPlan != nil && e.resultPlan.allocs[x] {
			e.local(wasm.LocalGet, e.resultParam)
			e.i32(0)
			e.i32(e.resultPlan.size)
			e.Code.Fill()
			e.local(wasm.LocalGet, e.resultParam)
			e.set(e.locals[x])
			return nil
		}
		if e.registerCells[x] {
			// Wasm locals start at zero, but a loop can execute an allocation repeatedly.
			if block.Index != 0 {
				t := x.Type().Underlying().(*types.Pointer).Elem()
				if err := e.load(ssa.NewConst(nil, t)); err != nil {
					return err
				}
				e.set(e.locals[x])
			}
			return nil
		}
		if e.inlineCells[x] {
			return nil
		}
		if fields, ok := e.resets[x]; ok {
			for _, f := range fields {
				if err := e.load(ssa.NewConst(nil, f.Type().Underlying().(*types.Pointer).Elem())); err != nil {
					return err
				}
				e.set(e.fields[f])
			}
			return nil
		}
	case *ssa.IndexAddr:
		if e.sliceTemps[x] != nil {
			return nil
		}
	case *ssa.FieldAddr:
		if _, ok := e.fields[x]; ok {
			return nil
		}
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
		if a, ok := x.Addr.(*ssa.Alloc); ok && (e.inlineCells[a] || e.registerCells[a]) {
			if err := e.load(x.Val); err != nil {
				return err
			}
			e.set(e.locals[a])
			return nil
		}
		if f, ok := x.Addr.(*ssa.FieldAddr); ok {
			if id, ok := e.fields[f]; ok {
				if err := e.load(x.Val); err != nil {
					return err
				}
				e.set(id)
				return nil
			}
			if a, ok := f.X.(*ssa.Alloc); ok && e.wrappers[a] == x {
				return nil
			}
		}
		if a, ok := x.Addr.(*ssa.Alloc); ok && e.paramInits[a] == x {
			return nil
		}
		if v, ok := x.Val.(*ssa.Slice); ok && e.truncations[v] {
			if err := e.checkedPointer(x.Addr); err != nil {
				return err
			}
			if e.layout.Wide() {
				e.integer(wasm.I64, 0)
				e.Code.Mem(wasm.I64Store, 3, e.layout.LenOffset())
			} else {
				e.i32(0)
				e.Code.Mem(wasm.I32Store, 2, e.layout.LenOffset())
			}
			return nil
		}
		return e.store(x)
	}
	v, ok := inst.(ssa.Value)
	if !ok {
		return fmt.Errorf("unsupported SSA instruction %T", inst)
	}
	e.currentSnapshot = e.stackSnapshots[v]
	if err := e.value(v); err != nil {
		return err
	}
	e.currentSnapshot = 0
	if ids, ok := e.tuples[v]; ok {
		for i := len(ids) - 1; i >= 0; i-- {
			e.set(ids[i])
		}
	} else if id, ok := e.locals[v]; ok {
		e.normalize(v.Type())
		e.set(id)
	}
	if field, ok := v.(*ssa.FieldAddr); ok {
		structure := field.X.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Struct)
		// Wide address lowering checks before adding an offset. A zero
		// offset preserves a checked address in either integer model.
		if e.layout.Wide() || e.structOffsets(structure)[field.Field] == 0 {
			e.noteCheckedPointer(v)
		}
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
		if slot, ok := e.resultRootSlots[e.locals[x]]; ok {
			e.tempAddress(-slot.offset)
			if err := e.load(x.X); err != nil {
				return err
			}
			e.i32(e.layout.StringSize())
			e.Code.Copy()
			e.tempAddress(-slot.offset)
			e.i32(0)
			e.Code.Mem(wasm.I32Store, 2, e.layout.StringSize())
			e.tempAddress(-slot.offset)
			return nil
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
			if a, ok := x.X.(*ssa.Alloc); ok && (e.registerCells[a] || e.inlineCells[a]) {
				return e.load(a)
			}
			if f, ok := x.X.(*ssa.FieldAddr); ok {
				if id, ok := e.fields[f]; ok {
					e.local(wasm.LocalGet, id)
					return nil
				}
			}
			if e.resultPlan != nil && e.resultPlan.copies[x] {
				e.local(wasm.LocalGet, e.resultParam)
				if err := e.checkedPointer(x.X); err != nil {
					return err
				}
				e.i32(e.resultPlan.size)
				e.Code.Copy()
				e.local(wasm.LocalGet, e.resultParam)
				return nil
			}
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
		if e.byteViews[x] {
			return e.load(x.X)
		}
		return e.convert(x.X, x.Type())
	case *ssa.ChangeType:
		return e.load(x.X)
	case *ssa.Call:
		if err := e.call(x); err != nil {
			return err
		}
		if array := e.sliceTemps[x]; array != nil {
			// Do not pin arguments in the caller's scanned scratch area.
			e.tempAddress(e.layout.SliceSize())
			e.i32(0)
			e.i32(max(e.tempLengths[x], e.layout.Size(array)))
			e.Code.Fill()
		}
	case *ssa.Extract:
		e.local(wasm.LocalGet, e.tuples[x.Tuple][x.Index])
	case *ssa.Alloc:
		if off, ok := e.frameCells[x]; ok {
			e.tempAddress(-off)
			if x.Block().Index != 0 {
				e.i32(0)
				e.i32(e.layout.Size(x.Type().Underlying().(*types.Pointer).Elem()))
				e.Code.Fill()
				e.tempAddress(-off)
			}
			return nil
		}
		if init := e.wrappers[x]; init != nil {
			return e.wrapperAddress(init.Val)
		}
		if e.sliceTemps[x] != nil {
			e.tempAddress(e.layout.SliceSize())
			return nil
		}
		if init := e.paramInits[x]; init != nil {
			return e.load(init.Val)
		}
		sz, err := e.allocationSize(x.Type().Underlying().(*types.Pointer).Elem())
		if err != nil {
			return err
		}
		if len(*x.Referrers()) == 0 {
			// SSA can conservatively mark even a discarded address as heap.
			// The local is never read, so its address is unobservable.
			e.i32(0)
			return nil
		}
		if sz == 0 || (sz <= runtime.ShadowBytes && readOnlyAfter(x, nil)) {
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
		if e.truncations[x] {
			return e.load(x.X)
		}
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
	if x.Op == token.MUL {
		if _, ok := x.Type().Underlying().(*types.Interface); ok {
			return directAssertions(x)
		}
	}
	if x.Op != token.MUL || len(*x.Referrers()) != 1 || (*x.Referrers())[0] != next {
		return false
	}
	if _, slice := x.Type().Underlying().(*types.Slice); !slice && !isString(x.Type()) {
		return false
	}
	switch n := next.(type) {
	case *ssa.Slice:
		return n.X == x && !isString(x.Type())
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

// A single-field aggregate parameter consumes an immutable SSA snapshot.
// readonlyParameter rules out writes and escaping field addresses. The field
// starts at offset zero, so forwarding its header also cannot pin siblings.
// For a slice loaded from mutable storage, only let a nonescaping consumer
// borrow the header across a proven read-only call.
func (e *emitter) borrowArgument(x *ssa.UnOp, tail []ssa.Instruction) bool {
	if x.Op != token.MUL {
		return false
	}
	if field, ok := x.X.(*ssa.FieldAddr); ok && field.Field == 0 {
		if a, ok := field.X.(*ssa.Alloc); ok && e.paramInits[a] != nil &&
			e.paramInits[a].Val.Type().Underlying().(*types.Struct).NumFields() == 1 && aggregate(x.Type()) {
			return true
		}
	}
	if _, ok := x.Type().Underlying().(*types.Slice); !ok || len(tail) < 2 || len(*x.Referrers()) != 1 {
		return false
	}
	use := (*x.Referrers())[0]
	// A nonempty fresh array is consumed by append immediately. Its
	// initialization cannot change the destination, and a nonempty append
	// always constructs an independent result header.
	// Scalar expressions such as byte(index) before the fresh array do
	// not touch memory or suspend. Never skip argument calls or stores.
	args := tail
	for len(args) > 0 && len(tail)-len(args) < 8 {
		if conv, ok := args[0].(*ssa.Convert); ok {
			x, xok := conv.X.Type().Underlying().(*types.Basic)
			y, yok := conv.Type().Underlying().(*types.Basic)
			if !xok || !yok || x.Info()&y.Info()&types.IsInteger == 0 {
				break
			}
		} else if !tracePureScalar(args[0]) {
			break
		}
		args = args[1:]
	}
	if len(args) > 0 {
		if a, ok := args[0].(*ssa.Alloc); ok {
			if s, c := sliceArgument(a, args[1:]); s != nil && use == c && appendSource(s, c) && c.Call.Args[0] == x {
				return true
			}
		}
	}
	call, ok := tail[0].(*ssa.Call)
	if !ok {
		return false
	}
	// In *p = append(*p, xs...), all arguments are already materialized.
	// The helper reads the destination before writing any elements, and
	// a zero-length append can return the original header to its own slot.
	if use == call && len(call.Call.Args) == 2 && call.Call.Args[0] == x {
		if b, ok := call.Call.Value.(*ssa.Builtin); ok && b.Name() == "append" {
			st, ok := tail[1].(*ssa.Store)
			return ok && st.Val == call && st.Addr == x.X && len(*call.Referrers()) == 1
		}
	}
	if use == tail[1] {
		if !borrowHeader(x, use) {
			return false
		}
	} else {
		// The variadic backing store is fresh, and the instruction
		// sequence admits only a single argument. A zero-length append can
		// return its input header and must not borrow from mutable storage.
		if len(tail) < 6 || use != tail[5] {
			return false
		}
		a, ok := tail[1].(*ssa.Alloc)
		if !ok {
			return false
		}
		if s, call := sliceArgument(a, tail[2:]); s == nil || !appendSource(s, call) {
			return false
		}
	}
	budget := 64
	return readOnlyCall(call, &budget)
}

// Bound work across the entire direct call tree. Unknown bodies, indirect
// calls, recursion past the budget, stores through aliases and operations
// that can yield must all retain the snapshot.
func readOnlyCall(call *ssa.Call, budget *int) bool {
	fn, ok := call.Call.Value.(*ssa.Function)
	if !ok || len(fn.Blocks) == 0 {
		return false
	}
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			*budget--
			if *budget < 0 {
				return false
			}
			switch x := inst.(type) {
			case *ssa.Alloc, *ssa.FieldAddr, *ssa.Field, *ssa.IndexAddr, *ssa.Index,
				*ssa.BinOp, *ssa.Convert, *ssa.ChangeType, *ssa.If, *ssa.Jump, *ssa.Phi, *ssa.Return,
				*ssa.TypeAssert, *ssa.Extract:
			case *ssa.UnOp:
				if x.Op == token.ARROW {
					return false
				}
			case *ssa.Store:
				if _, local := x.Addr.(*ssa.Alloc); !local {
					return false
				}
			case *ssa.Call:
				if !readOnlyCall(x, budget) {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// Only allow field/element reads after the optional initialization.
// Keep index checks, including for reads from the shared zero region.
func readOnlyAfter(v ssa.Value, init *ssa.Store) bool {
	for _, ref := range *v.Referrers() {
		if ref == init {
			continue
		}
		switch x := ref.(type) {
		case *ssa.IndexAddr:
			if !readOnlyAfter(x, nil) {
				return false
			}
		case *ssa.FieldAddr:
			if !readOnlyAfter(x, nil) {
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

// For concrete assertions the result comes from the boxed payload, so
// there is no need to copy the interface header itself. Only borrow across
// other pure tests on a single-predecessor path, never stores or calls.
func directAssertions(x *ssa.UnOp) bool {
	for _, use := range *x.Referrers() {
		test, ok := use.(*ssa.TypeAssert)
		if !ok {
			return false
		}
		if _, iface := test.AssertedType.Underlying().(*types.Interface); iface {
			return false
		}
		if !testPath(x, test) {
			return false
		}
	}
	return true
}

func testPath(x *ssa.UnOp, test *ssa.TypeAssert) bool {
	block := test.Block()
	// Cap the work on long switch chains.
	for range 8 {
		before := block != test.Block()
		for i := len(block.Instrs) - 1; i >= 0; i-- {
			inst := block.Instrs[i]
			if !before {
				before = inst == test
				continue
			}
			if inst == x {
				return true
			}
			switch inst.(type) {
			case *ssa.If, *ssa.Extract, *ssa.TypeAssert:
			default:
				return false
			}
		}
		if len(block.Preds) != 1 {
			return false
		}
		block = block.Preds[0]
	}
	return false
}

// A freshly constructed struct can itself serve as the immutable SSA
// result. Require a straight sequence of field initializers and one final
// load. Reject any other use of the allocation or of a field address.
func initializedStruct(a *ssa.Alloc, after []ssa.Instruction) *ssa.UnOp {
	if a.Heap || len(*a.Referrers()) < 2 {
		return nil
	}
	n := len(*a.Referrers()) - 1
	if len(after) < 2*n+1 {
		return nil
	}
	for i := range n {
		f, ok := after[i*2].(*ssa.FieldAddr)
		if !ok || f.X != a || len(*f.Referrers()) != 1 {
			return nil
		}
		s, ok := after[i*2+1].(*ssa.Store)
		if !ok || s.Addr != f {
			return nil
		}
	}
	if x, ok := after[n*2].(*ssa.UnOp); ok && x.Op == token.MUL && x.X == a {
		return x
	}
	return nil
}

// A range loop reads a stable copy of a slice header. Only the backing
// array (never the header address) can be aliased by an indexed element.
// Exclude phis, reslices and calls that could retain the header address.
func indexedSliceHeader(v ssa.Value) bool {
	x, ok := v.(*ssa.UnOp)
	if !ok || x.Op != token.MUL {
		return false
	}
	if _, ok := x.Type().Underlying().(*types.Slice); !ok {
		return false
	}
	for _, ref := range *x.Referrers() {
		switch use := ref.(type) {
		case *ssa.IndexAddr:
			if use.X != x {
				return false
			}
		case *ssa.Call:
			op, ok := use.Call.Value.(*ssa.Builtin)
			if !ok || (op.Name() != "len" && op.Name() != "cap") {
				return false
			}
		default:
			return false
		}
	}
	return true
}
