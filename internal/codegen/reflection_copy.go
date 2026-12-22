package codegen

import (
	"encoding/binary"
	"go/types"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

type reflectionCopy struct {
	destination, sourceInfo, sourceIndex, index int
	count                                       int
}

type sharedAncestor struct {
	receiver types.Type
	fields   []int
	source   reflectionCopy
	metadata linker.Type
}

func (e *emitter) methodRecordKey(fn *types.Func) string {
	if key, ok := e.methodRecordKeys[fn]; ok {
		return key
	}
	key := interfaceKey{emitter: e}
	key.method(fn)
	key.WriteByte('/')
	key.typ(fn.Signature().Recv().Type())
	if e.methodRecordKeys == nil {
		e.methodRecordKeys = make(map[*types.Func]string)
	}
	result := key.String()
	e.methodRecordKeys[fn] = result
	return result
}

// Host records are indexed by the declaration objects already shared by
// go/types. Separate generic instantiations can have equivalent method
// declarations, so retain a canonical-key fallback for those selections.
type methodRecords struct {
	pointer  *types.Pointer
	metadata linker.Type
	index    map[*types.Func]int
	keys     map[string]int
}

func (e *emitter) sharedMethodRecord(named *types.Named, fn *types.Func) (reflectionCopy, *methodRecords, bool) {
	r, known := e.hostMethodRecords[named]
	if !known {
		if e.hostMethodRecords == nil {
			e.hostMethodRecords = make(map[*types.Named]*methodRecords)
		}
		ptr := types.NewPointer(named)
		key := interfaceKey{emitter: e}
		key.typ(ptr)
		if shared, ok := e.sharedType(key.String()); ok && shared.Info > 0 && shared.Boxed {
			set := e.interfaceMethods(ptr)
			r = &methodRecords{pointer: ptr, metadata: shared, index: make(map[*types.Func]int, len(set))}
			for i, sel := range set {
				r.index[sel.Obj().(*types.Func)] = i
			}
		}
		e.hostMethodRecords[named] = r
	}
	if r == nil {
		return reflectionCopy{}, nil, false
	}
	i, ok := r.index[fn]
	if !ok {
		if r.keys == nil {
			r.keys = make(map[string]int, len(r.index))
			for j, sel := range e.interfaceMethods(r.pointer) {
				r.keys[e.methodRecordKey(sel.Obj().(*types.Func))] = j
			}
		}
		i, ok = r.keys[e.methodRecordKey(fn)]
	}
	return reflectionCopy{sourceInfo: r.metadata.Info, sourceIndex: i}, r, ok
}

// Stop at the first shared embedded receiver whose method is the exact
// declaring Go method selected by the guest. A shadowing declaration with
// merely the same Wasm shape or Go signature cannot match this key.
func (e *emitter) firstSharedAncestor(sel *types.Selection) (*sharedAncestor, bool) {
	if !e.guest || e.typeMetadata < linker.TypeMetadataAncestors {
		return nil, false
	}
	if cached, ok := e.ancestorSelections[sel]; ok {
		return cached, cached != nil
	}
	if e.ancestorSelections == nil {
		e.ancestorSelections = make(map[*types.Selection]*sharedAncestor)
	}
	fn := sel.Obj().(*types.Func)
	fields := sel.Index()[:len(sel.Index())-1]
	current := sel.Recv()
	for depth := 0; depth <= len(fields); depth++ {
		namedType := types.Unalias(current)
		if pointer, ok := namedType.(*types.Pointer); ok {
			namedType = types.Unalias(pointer.Elem())
		}
		if named, ok := namedType.(*types.Named); ok && named.Obj().Pkg() != nil && e.sharedPackage(named.Obj().Pkg().Path()) {
			source, records, found := e.sharedMethodRecord(named, fn)
			if found && source.sourceIndex < len(records.metadata.Methods) && records.metadata.Methods[source.sourceIndex] > 0 {
				result := &sharedAncestor{receiver: records.pointer, fields: slices.Clone(fields[:depth]), source: source, metadata: records.metadata}

				e.ancestorSelections[sel] = result
				return result, true
			}
		}
		if depth == len(fields) {
			break
		}
		structureType := types.Unalias(current)
		if pointer, ok := structureType.(*types.Pointer); ok {
			structureType = types.Unalias(pointer.Elem())
		}
		structure, ok := structureType.Underlying().(*types.Struct)
		if !ok {
			break
		}
		current = structure.Field(fields[depth]).Type()
	}

	e.ancestorSelections[sel] = nil
	return nil, false
}

// A promoted method can reuse the complete immutable record belonging to a
// pointer to its declaring host type. The apparent function type is rebuilt
// lazily, and the receiver path still calls the actual declaring signature.
func (e *emitter) hostMethodRecord(sel *types.Selection) (reflectionCopy, bool) {
	if !e.guest || len(e.sharedReflectCalls) == 0 {
		return reflectionCopy{}, false
	}
	if kind, err := e.representation(sel.Recv()); err != nil || kind != wasm.I32 {
		return reflectionCopy{}, false
	}
	if ancestor, ok := e.firstSharedAncestor(sel); ok {
		return ancestor.source, true
	}
	fn := sel.Obj().(*types.Func)
	receiver := types.Unalias(fn.Signature().Recv().Type())
	if pointer, ok := receiver.(*types.Pointer); ok {
		receiver = types.Unalias(pointer.Elem())
	}
	named, ok := receiver.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || !e.sharedPackage(named.Obj().Pkg().Path()) {
		return reflectionCopy{}, false
	}
	source, _, ok := e.sharedMethodRecord(named, fn)
	return source, ok
}

func (p *program) prepareReflectionCopies() {
	p.prepareDescriptorCopies()
	if len(p.reflectionCopies) == 0 {
		return
	}
	stride := (&emitter{program: p}).reflectMethodSize()
	var runs []reflectionCopy
	for _, copy := range p.reflectionCopies {
		if len(runs) != 0 {
			last := &runs[len(runs)-1]
			if last.sourceInfo == copy.sourceInfo && last.sourceIndex+last.count == copy.sourceIndex && last.index+last.count == copy.index && last.destination-last.count*stride == copy.destination {
				last.count++
				continue
			}
		}
		copy.count = 1
		runs = append(runs, copy)
	}
	p.reflectionCopies = runs
	// Column order and destination deltas expose repeated method-set shapes
	// to the literal compressor without changing the initialized Go metadata.
	data := make([]byte, 20*len(p.reflectionCopies))
	previous := uint32(0)
	for i, copy := range p.reflectionCopies {
		destination := uint32(^copy.destination)
		columns := [...]uint32{destination - previous, uint32(copy.sourceInfo), uint32(copy.sourceIndex), uint32(copy.index), uint32(copy.count)}
		for column, value := range columns {
			binary.LittleEndian.PutUint32(data[4*(column*len(p.reflectionCopies)+i):], value)
		}
		previous = destination
	}
	e := emitter{program: p}
	p.reflectionCopyTable = e.literal(data)
}

// Apply copies after ordinary metadata fixups. Keeping them separate lets the
// constant-store compactor retain its exact handling of all other type data.
func (e *emitter) emitReflectionCopies() {
	if len(e.reflectionCopies) == 0 {
		e.emitDescriptorCopies()
		return
	}
	cursor, end, destination := e.scratch(), e.scratch(), e.scratch()
	count, index := e.scratch(), e.scratch()
	e.address(e.reflectionCopyTable)
	e.local(wasm.LocalTee, cursor)
	e.i32(4 * len(e.reflectionCopies))
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, end)
	e.Code.Op(wasm.GlobalGet)
	e.Code.Index(e.literalGlobal)
	e.local(wasm.LocalSet, destination)
	e.Code.Op(wasm.Loop, wasm.Empty)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 16*len(e.reflectionCopies))
	e.local(wasm.LocalSet, count)
	e.local(wasm.LocalGet, destination)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalTee, destination)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 4*len(e.reflectionCopies))
	e.Code.Mem(wasm.I32Load, 2, e.reflectOffset(92))
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 8*len(e.reflectionCopies))
	e.i32(e.reflectMethodSize())
	e.Code.Op(wasm.I32Mul, wasm.I32Add)
	e.local(wasm.LocalGet, count)
	e.i32(e.reflectMethodSize())
	e.Code.Op(wasm.I32Mul)
	e.Code.Copy()
	e.i32(0)
	e.local(wasm.LocalSet, index)
	e.Code.Op(wasm.Loop, wasm.Empty)
	e.local(wasm.LocalGet, destination)
	e.local(wasm.LocalGet, index)
	e.i32(e.reflectMethodSize())
	e.Code.Op(wasm.I32Mul, wasm.I32Add)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 12*len(e.reflectionCopies))
	e.local(wasm.LocalGet, index)
	e.Code.Op(wasm.I32Add)
	if e.layout.Wide() {
		e.Code.Op(wasm.I64ExtendI32U)
		e.Code.Mem(wasm.I64Store, 3, e.reflectMethodOffset(28))
	} else {
		e.Code.Mem(wasm.I32Store, 2, e.reflectMethodOffset(28))
	}
	e.local(wasm.LocalGet, index)
	e.i32(1)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalTee, index)
	e.local(wasm.LocalGet, count)
	e.Code.Op(wasm.I32LtU, wasm.BrIf, 0, wasm.End)
	e.local(wasm.LocalGet, cursor)
	e.i32(4)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalTee, cursor)
	e.local(wasm.LocalGet, end)
	e.Code.Op(wasm.I32LtU, wasm.BrIf, 0, wasm.End)
	e.emitDescriptorCopies()
}
