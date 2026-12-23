package codegen

import (
	"encoding/binary"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Only include source positions if reachable Go code inspects its stack.
// PCs are opaque indices, with the low bit distinguishing a return PC from
// the corresponding call instruction. The location table is relocatable.
type traceInfo struct {
	data    []byte
	address int
	entries map[*ssa.Function]int
	sites   map[ssa.Instruction]int
}

func (p *program) prepareTrace(funcs []*ssa.Function) []*ssa.Function {
	if p.intrinsics {
		return funcs
	}
	for _, f := range funcs {
		if f.Pkg != nil && f.Pkg.Pkg.Path() == "runtime" && (f.Name() == "MemProfile" || f.Name() == "Caller" || f.Name() == "Callers" || f.Name() == "Stack" || f.Name() == "lookupPC") {
			// Wrap only the externally exported entry. Recursive calls,
			// function values and goroutines still target the user's function.
			if main := p.root.Func("main"); main != nil && p.exports[main] == "main" {
				entry := f.Pkg.Func("main")
				delete(p.exports, main)
				p.exports[entry] = "main"
				funcs = append(funcs, entry)
				// The runtime entry was not present during reachability.
				if p.reflection != nil {
					for _, block := range entry.Blocks {
						for _, inst := range block.Instrs {
							if x, ok := inst.(*ssa.MakeInterface); ok {
								p.boxSites[entry] = append(p.boxSites[entry], x)
							}
						}
					}
				}
			}
			traceFuncs := funcs
			if p.guest && len(p.sharedRuntimeFunctions) != 0 && p.panicFn != nil {
				// The panic helper executes in the host, while the explicit
				// fault frame retains its source identity in this module.
				traceFuncs = append(slices.Clone(funcs), p.panicFn)
			}
			p.trace = makeTrace(traceFuncs)
			e := emitter{program: p}
			p.trace.address = e.literal(p.trace.data)
			break
		}
	}
	return funcs
}

func traceName(f *ssa.Function) string {
	name := f.Name()
	if f.Parent() != nil {
		suffix, _, _ := strings.Cut(strings.TrimPrefix(name, f.Parent().Name()+"$"), "[")
		if f.Parent().Parent() == nil {
			suffix = "func" + suffix
		}
		return traceName(f.Parent()) + "." + suffix
	}
	if r := f.Signature.Recv(); r != nil {
		name = types.TypeString(r.Type(), func(p *types.Package) string { return p.Name() }) + "." + name
		if strings.HasPrefix(name, "*") && f.Pkg != nil {
			pre := f.Pkg.Pkg.Name() + "."
			name = pre + "(*" + strings.TrimPrefix(strings.TrimSuffix(name, "."+f.Name()), "*"+pre) + ")." + f.Name()
		}
		return name
	}
	if f.Pkg != nil {
		return f.Pkg.Pkg.Name() + "." + name
	}
	return name
}

// Package variable initializers run in the synthetic init function.
// Calls in their expressions have source positions, while dependency
// initialization alone should not add a frame to runtime.Caller.
func initPosition(fn *ssa.Function) token.Pos {
	for _, b := range fn.Blocks {
		for _, ins := range b.Instrs {
			if _, ok := ins.(*ssa.Call); ok && ins.Pos().IsValid() {
				return ins.Pos()
			}
		}
	}
	return token.NoPos
}

func makeTrace(funcs []*ssa.Function) *traceInfo {
	t := &traceInfo{entries: map[*ssa.Function]int{}, sites: map[ssa.Instruction]int{}}
	type location struct {
		entry, line uint32
		name, file  string
	}
	var locs []location
	for _, fn := range funcs {
		if strings.Contains(fn.Synthetic, "wrapper") || fn.Pkg != nil && fn.Pkg.Pkg.Path() == "runtime" && fn.Name() == "word" {
			continue
		}
		pos := fn.Pos()
		if fn.Name() == "init" {
			pos = initPosition(fn)
			if !pos.IsValid() {
				continue
			}
		}
		name := traceName(fn)
		entry := 2 * (len(locs) + 1)
		byPos := map[token.Position]int{}
		add := func(pos token.Pos) int {
			at := fn.Prog.Fset.Position(pos)
			original := fn.Prog.Fset.PositionFor(pos, false)
			if original.Filename != at.Filename && !filepath.IsAbs(at.Filename) {
				at.Filename = strings.TrimPrefix(at.Filename, filepath.Dir(original.Filename)+string(filepath.Separator))
			}
			if at.Filename == "" {
				at.Filename = "??"
			}
			at.Column, at.Offset = 0, 0
			if pc := byPos[at]; pc != 0 {
				return pc
			}
			locs = append(locs, location{uint32(entry), uint32(at.Line), name, at.Filename})
			pc := 2 * len(locs)
			byPos[at] = pc
			return pc
		}
		t.entries[fn] = add(pos)
		for _, b := range fn.Blocks {
			for _, ins := range b.Instrs {
				if _, ok := ins.(*ssa.RunDefers); ok && fn.Syntax() != nil {
					t.sites[ins] = add(fn.Syntax().End() - 1)
				}
				if !ins.Pos().IsValid() {
					continue
				}
				if tracePureScalar(ins) {
					continue
				}
				switch ins.(type) {
				case *ssa.Alloc, *ssa.MakeSlice, *ssa.MakeMap, *ssa.MakeChan, *ssa.Call, *ssa.Send, *ssa.Panic, *ssa.Store, *ssa.FieldAddr, *ssa.Index, *ssa.IndexAddr, *ssa.Lookup, *ssa.MapUpdate, *ssa.SliceToArrayPointer, *ssa.UnOp, *ssa.BinOp, *ssa.Slice, *ssa.TypeAssert:
					t.sites[ins] = add(ins.Pos())
				}
			}
		}
	}
	data := make([]byte, 8+24*len(locs))
	binary.LittleEndian.PutUint32(data, uint32(len(locs)))
	index := map[string]uint32{}
	put := func(at int, s string) {
		if _, ok := index[s]; !ok {
			index[s] = uint32(len(data))
			data = append(data, s...)
		}
		binary.LittleEndian.PutUint32(data[at:], index[s])
		binary.LittleEndian.PutUint32(data[at+4:], uint32(len(s)))
	}
	for i, l := range locs {
		off := 8 + i*24
		binary.LittleEndian.PutUint32(data[off:], runtime.Named|l.entry)
		binary.LittleEndian.PutUint32(data[off+4:], l.line)
		put(off+8, l.name)
		put(off+16, l.file)
	}
	t.data = data
	return t
}

// A stack can only be inspected at calls, allocations and faults. Plain
// scalar arithmetic has none of these effects, including float NaNs. Keep
// divide, shifts, memory operations, strings and interface comparisons at
// their exact source position because they can fault or allocate.
func tracePureScalar(ins ssa.Instruction) bool {
	scalar := func(t types.Type) bool {
		b, ok := t.Underlying().(*types.Basic)
		return ok && b.Info()&(types.IsBoolean|types.IsInteger|types.IsFloat) != 0
	}
	switch x := ins.(type) {
	case *ssa.BinOp:
		if !scalar(x.X.Type()) || !scalar(x.Y.Type()) {
			return false
		}
		switch x.Op {
		case token.ADD, token.SUB, token.MUL, token.AND, token.OR, token.XOR, token.AND_NOT,
			token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
			return true
		}
	case *ssa.UnOp:
		return scalar(x.X.Type()) && (x.Op == token.SUB || x.Op == token.XOR || x.Op == token.NOT)
	}
	return false
}

// Trace records occupy three extra words at the end of an existing shadow
// frame. Suspended tasks rebuild their frames on resume, as for other roots.
func (e *emitter) enterTrace(pc int) {
	e.local(wasm.LocalGet, e.frame)
	e.word(runtime.TraceHead)
	e.Code.Mem(wasm.I32Store, 2, len(e.roots)*4)
	e.i32(runtime.TraceHead)
	e.local(wasm.LocalGet, e.frame)
	e.i32(len(e.roots) * 4)
	e.Code.Op(wasm.I32Add)
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.tracePC(pc)
	// PCs are module-relative. Stop unwinding at a host/guest boundary.
	e.local(wasm.LocalGet, e.frame)
	e.address(e.trace.address)
	e.Code.Mem(wasm.I32Store, 2, len(e.roots)*4+8)
}
func (e *emitter) tracePC(pc int) {
	if e.tracedPC == pc {
		return
	}
	e.tracedPC = pc
	e.local(wasm.LocalGet, e.frame)
	e.integer(wasm.I32, runtime.Named|int64(pc))
	e.Code.Mem(wasm.I32Store, 2, len(e.roots)*4+4)
}
func (e *emitter) leaveTrace() {
	e.i32(runtime.TraceHead)
	e.local(wasm.LocalGet, e.frame)
	e.Code.Mem(wasm.I32Load, 2, len(e.roots)*4)
	e.Code.Mem(wasm.I32Store, 2, 0)
}

// When a fault unwinds a callee, remember its source PC until a defer
// handler is reached. The original shadow frame will no longer exist.
func (e *emitter) rememberFault() {
	if !e.traced {
		return
	}
	e.i32(runtime.TraceFault)
	e.word(runtime.TraceHead)
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.i32(runtime.TraceFaultModule)
	e.address(e.trace.address)
	e.Code.Mem(wasm.I32Store, 2, 0)
}

func (e *emitter) traceFault() {
	if e.traced {
		e.word(runtime.TraceFaultModule)
		e.address(e.trace.address)
		e.Code.Op(wasm.I32Eq, wasm.If, wasm.Empty)
		// Preserve the caller's own PC as well as the fault location.
		off := len(e.roots)*4 + 12
		e.local(wasm.LocalGet, e.frame)
		e.local(wasm.LocalGet, e.frame)
		e.i32(len(e.roots) * 4)
		e.Code.Op(wasm.I32Add)
		e.Code.Mem(wasm.I32Store, 2, off)
		e.local(wasm.LocalGet, e.frame)
		e.word(runtime.TraceFault)
		e.Code.Mem(wasm.I32Store, 2, off+4)
		e.local(wasm.LocalGet, e.frame)
		e.address(e.trace.address)
		e.Code.Mem(wasm.I32Store, 2, off+8)
		e.i32(runtime.TraceHead)
		e.local(wasm.LocalGet, e.frame)
		e.i32(off)
		e.Code.Op(wasm.I32Add)
		e.Code.Mem(wasm.I32Store, 2, 0)
		e.Code.Op(wasm.End)
	}
	e.clearWord(runtime.TraceFaultModule)
}

// Function table slots become known only after all bodies have been emitted.
// Reuse each location record's entry column as a reverse index. A tagged
// entry identifies a source PC, while an untagged entry names a table slot.
// Guest generations are relocated at startup rather than baked into the data.
func (e *emitter) linkTrace() {
	if e.trace == nil || len(e.module.Declared) == 0 {
		return
	}
	byIndex := make(map[int]uint32, len(e.trace.entries))
	for f, entry := range e.trace.entries {
		byIndex[e.indices[f]] = runtime.Named | uint32(entry)
	}
	slots := make(map[uint32]uint32)
	for i, id := range e.module.Declared {
		if entry, ok := byIndex[id]; ok {
			slots[entry] = uint32(i + 1)
		}
	}
	data := e.module.Data[^e.trace.address:]
	count := int(binary.LittleEndian.Uint32(data))
	for i := range count {
		row := data[8+24*i:]
		if slot := slots[binary.LittleEndian.Uint32(row)]; slot != 0 {
			binary.LittleEndian.PutUint32(row, slot)
		}
	}
	if e.guest {
		e.address(e.trace.address)
		e.Code.Op(wasm.GlobalGet, tableBase)
		e.Code.Mem(wasm.I32Store, 2, 4)
	}
}

// A leaf made up entirely of register operations cannot observe its caller,
// trigger a collection, suspend, or unwind a panic. Keep its PC table (the
// function may be reflected), but omit the dynamic shadow frame.
func (e *emitter) registerLeaf(fn *ssa.Function) bool {
	if e.intrinsics || e.suspends[fn] || len(fn.FreeVars) != 0 || e.frameBytes != 0 || e.tempSize != 0 || e.resultPlan != nil {
		return false
	}
	for _, block := range fn.Blocks {
		for _, ins := range block.Instrs {
			switch x := ins.(type) {
			case *ssa.Jump, *ssa.If, *ssa.Extract:
			case *ssa.Return:
				for _, r := range x.Results {
					if _, ok := r.(*ssa.Function); ok {
						return false
					}
				}
			case *ssa.Phi:
				if isFunc(x.Type()) {
					return false
				}
			case *ssa.Convert:
				if !numericRegister(x.X.Type()) || !numericRegister(x.Type()) {
					return false
				}
			case *ssa.TypeAssert:
				if !x.CommaOk || types.IsInterface(x.AssertedType) {
					return false
				}
			case *ssa.Call:
				if !e.identityWrapper(x) && !e.scalarWrapper(x) {
					return false
				}
			default:
				if !tracePureScalar(ins) {
					return false
				}
			}
		}
	}
	return true
}

func numericRegister(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&(types.IsInteger|types.IsFloat) != 0
}
