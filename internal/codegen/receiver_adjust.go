package codegen

import (
	"fmt"
	"go/types"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

const (
	receiverCheck    = 1 << 30
	receiverDeref    = 1 << 31
	receiverNil      = 1 << 16
	receiverLazy     = 1 << 8
	receiverKey      = 1 << 16
	receiverAncestor = 1 << 17
)

type embeddedReceiver struct {
	receiver types.Type
	field    int
}

// Each method entry may carry a receiver path instead of a dedicated
// promoted-method wrapper. The path keeps the complete concrete method set
// while reusing the declaring method's callback slot.
func (e *emitter) receiverAdjustment(sel *types.Selection) (int, error) {
	if path, ok := e.receiverSelections[sel]; ok {
		return path, nil
	}
	// Keep the cached path hot without allocating a deferred closure
	// for every promoted method. Only successful resolutions are final.
	path, err := e.resolveReceiver(sel)
	if err != nil {
		return 0, err
	}
	if e.receiverSelections == nil {
		e.receiverSelections = make(map[*types.Selection]int)
	}
	e.receiverSelections[sel] = path
	return path, nil
}

func (e *emitter) resolveReceiver(sel *types.Selection) (int, error) {
	if pkg, _ := e.hostWrapper(sel); pkg != nil {
		return 0, nil // the imported host wrapper already adjusts its receiver
	}
	fn := sel.Obj().(*types.Func)
	declared := fn.Signature().Recv().Type()
	fieldPath := sel.Index()[:len(sel.Index())-1]
	ancestor, usesAncestor := e.firstSharedAncestor(sel)
	if usesAncestor {
		declared = ancestor.receiver
		fieldPath = ancestor.fields
		// A direct embedded field always has the same receiver path,
		// independent of which promoted method was selected.
		if len(fieldPath) == 1 {
			if path := e.ancestorPaths[embeddedReceiver{sel.Recv(), fieldPath[0]}]; path != 0 {
				return path, nil
			}
		}
	}
	if types.Identical(declared, sel.Recv()) {
		return 0, nil
	}
	current := sel.Recv()
	var steps []uint32
	address := false
	for _, index := range fieldPath {
		step := uint32(0)
		if pointer, ok := types.Unalias(current).(*types.Pointer); ok {
			step |= receiverCheck
			current = pointer.Elem()
		}
		structure, ok := current.Underlying().(*types.Struct)
		if !ok {
			return 0, fmt.Errorf("invalid promoted receiver path for %v", sel)
		}
		offset := e.structOffsets(structure)[index]
		if offset < 0 || offset >= receiverCheck {
			return 0, fmt.Errorf("promoted receiver offset exceeds linear memory for %v", sel)
		}
		step |= uint32(offset)
		current = structure.Field(index).Type()
		address = true
		if _, pointer := types.Unalias(current).(*types.Pointer); pointer {
			step |= receiverDeref
			address = false
		}
		steps = append(steps, step)
	}
	kind, err := e.representation(declared)
	if err != nil {
		return 0, err
	}
	load, snapshot := 0, 0
	if _, pointer := types.Unalias(declared).(*types.Pointer); !pointer {
		if aggregate(declared) {
			snapshot = e.layout.Size(declared)
		}
		if _, pointer := types.Unalias(current).(*types.Pointer); pointer {
			address = true
			load |= receiverNil
		}
		if address {
			if !aggregate(declared) {
				op, _, align := e.access(declared)
				load |= int(op) | int(align)<<8
			}
		}
	}
	var key strings.Builder
	keyed := e.guest && e.typeMetadata >= linker.TypeMetadataKeys
	fmt.Fprintf(&key, "%d/%d/%d/%s", kind, load, snapshot, genericTypeName(declared))
	if !usesAncestor {
		key.WriteByte('/')
		key.WriteString(genericTypeName(fn.Signature()))
	}
	if !keyed {
		key.WriteByte('/')
		key.WriteString(genericTypeName(sel.Recv()))
	}
	for _, step := range steps {
		key.WriteByte('/')
		key.WriteString(strconv.FormatUint(uint64(step), 10))
	}
	if e.receiverPaths == nil {
		e.receiverPaths = make(map[string]int)
	}
	if path := e.receiverPaths[key.String()]; path != 0 {
		// A second receiver can reuse a path interned for a different
		// type. Remember it for every subsequent method of this field.
		if usesAncestor && len(fieldPath) == 1 {
			e.cacheAncestor(sel, fieldPath[0], path)
		}
		return path, nil
	}
	lazy := e.guest && len(e.sharedReflectCalls) != 0
	size := 24 + 4*len(steps)
	if lazy && !keyed {
		size += 8 // canonical Go identity of the apparent function signature
	}
	path := e.typeStorage(size)
	e.receiverPaths[key.String()] = path

	if usesAncestor && len(fieldPath) == 1 {
		e.cacheAncestor(sel, fieldPath[0], path)
	}
	flags := int(kind)
	if usesAncestor {
		flags |= receiverAncestor
	}
	if lazy && keyed {
		flags |= receiverKey
	} else if lazy {
		flags |= receiverLazy
	}
	e.metaWord(path, flags)
	e.metaWord(path-4, load)
	e.metaWord(path-8, snapshot)
	e.metaWord(path-12, len(steps))
	for i, step := range steps {
		e.metaWord(path-24-4*i, int(step))
	}
	if e.reflection != nil {
		recv, err := e.reflectType(declared, false)
		if err != nil {
			return 0, err
		}
		e.metaRef(path-16, recv.info)
		if usesAncestor {
			return path, nil
		}
		params := []*types.Var{types.NewParam(0, nil, "", declared)}
		for i := range fn.Signature().Params().Len() {
			params = append(params, fn.Signature().Params().At(i))
		}
		signature := types.NewSignatureType(nil, nil, nil, types.NewTuple(params...), fn.Signature().Results(), fn.Signature().Variadic())
		function, err := e.reflectType(signature, false)
		if err != nil {
			return 0, err
		}
		e.metaRef(path-20, function.info)
		if lazy && !keyed {
			params[0] = types.NewParam(0, nil, "", sel.Recv())
			apparent := types.NewSignatureType(nil, nil, nil, types.NewTuple(params...), fn.Signature().Results(), fn.Signature().Variadic())
			init := emitter{program: e.program}
			init.address(path - 24 - 4*len(steps))
			init.typeID(apparent)
			init.Code.Mem(wasm.I64Store, 3, 0)
			e.typeInit = append(e.typeInit, init.Code...)
		}
	}
	return path, nil
}

func (e *emitter) cacheAncestor(sel *types.Selection, field, path int) {
	if e.ancestorPaths == nil {
		e.ancestorPaths = make(map[embeddedReceiver]int)
	}
	e.ancestorPaths[embeddedReceiver{sel.Recv(), field}] = path
}

// adjustReceiver leaves an address or pointer. The final scalar load is
// emitted by loadAdjustedReceiver for the method's actual Wasm parameter.
func (e *emitter) adjustReceiver(value, path, adjusted int, adapter bool) {
	count, index, step := e.scratch(), e.scratch(), e.scratch()
	e.local(wasm.LocalGet, value)
	e.local(wasm.LocalSet, adjusted)
	e.local(wasm.LocalGet, path)
	e.Code.Mem(wasm.I32Load, 2, 12)
	e.local(wasm.LocalSet, count)
	e.i32(0)
	e.local(wasm.LocalSet, index)
	e.Code.Op(wasm.Block, wasm.Empty, wasm.Loop, wasm.Empty)
	e.local(wasm.LocalGet, index)
	e.local(wasm.LocalGet, count)
	e.Code.Op(wasm.I32GeU, wasm.BrIf, 1)
	e.local(wasm.LocalGet, path)
	e.local(wasm.LocalGet, index)
	e.i32(2)
	e.Code.Op(wasm.I32Shl, wasm.I32Add)
	e.Code.Mem(wasm.I32Load, 2, 24)
	e.local(wasm.LocalSet, step)
	e.local(wasm.LocalGet, step)
	e.integer(wasm.I32, receiverCheck)
	e.Code.Op(wasm.I32And, wasm.If, wasm.Empty)
	e.local(wasm.LocalGet, adjusted)
	e.Code.Op(wasm.I32Eqz)
	e.receiverGuard(adapter, 4) // path, block, loop and step check
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, adjusted)
	e.local(wasm.LocalGet, step)
	e.i32(receiverCheck - 1)
	e.Code.Op(wasm.I32And, wasm.I32Add)
	e.local(wasm.LocalSet, adjusted)
	e.local(wasm.LocalGet, step)
	e.integer(wasm.I32, receiverDeref)
	e.Code.Op(wasm.I32And, wasm.If, wasm.Empty)
	e.local(wasm.LocalGet, adjusted)
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.local(wasm.LocalSet, adjusted)
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, index)
	e.i32(1)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, index)
	e.Code.Op(wasm.Br, 0, wasm.End, wasm.End)
	e.local(wasm.LocalGet, path)
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.i32(receiverNil)
	e.Code.Op(wasm.I32And, wasm.If, wasm.Empty)
	e.local(wasm.LocalGet, adjusted)
	e.Code.Op(wasm.I32Eqz)
	e.receiverGuard(adapter, 2) // path and final nil check
	e.Code.Op(wasm.End)
}

func (e *emitter) loadAdjustedReceiver(kind byte, path, adjusted int) {
	if kind == wasm.I32 {
		e.local(wasm.LocalGet, path)
		e.Code.Mem(wasm.I32Load, 2, 8)
		e.Code.Op(wasm.If, wasm.I32)
		e.local(wasm.LocalGet, adjusted)
		e.local(wasm.LocalGet, path)
		e.Code.Mem(wasm.I32Load, 2, 8)
		e.helper("snapshot")
		e.Code.Op(wasm.Else)
	}
	e.local(wasm.LocalGet, path)
	e.Code.Mem(wasm.I32Load8U, 0, 4)
	opcode := e.scratch()
	e.local(wasm.LocalSet, opcode)
	loads := []byte{wasm.I32Load, wasm.I32Load8S, wasm.I32Load8U, wasm.I32Load16S, wasm.I32Load16U}
	if kind != wasm.I32 {
		loads = []byte{map[byte]byte{wasm.I64: wasm.I64Load, wasm.F32: wasm.F32Load, wasm.F64: wasm.F64Load}[kind]}
	}
	for _, op := range loads {
		e.local(wasm.LocalGet, opcode)
		e.i32(int(op))
		e.Code.Op(wasm.I32Eq, wasm.If, kind)
		e.local(wasm.LocalGet, adjusted)
		e.Code.Mem(op, 0, 0)
		e.Code.Op(wasm.Else)
	}
	if kind == wasm.I32 {
		e.local(wasm.LocalGet, adjusted)
	} else {
		e.Code.Op(wasm.Unreachable)
	}
	for range loads {
		e.Code.Op(wasm.End)
	}
	if kind == wasm.I32 {
		e.Code.Op(wasm.End)
	}
}

// An adapter has no Go frame. Its outer block handles all nil paths
// by returning a flag so the caller can raise at the original call site.
func (e *emitter) receiverGuard(adapter bool, depth int) {
	if adapter {
		e.Code.Op(wasm.BrIf)
		e.Code.Index(depth)
		return
	}
	e.guardAt(runtime.FaultNil, depth)
}
