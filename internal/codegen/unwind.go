package codegen

import (
	"fmt"
	"go/types"
	"slices"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Each invocation owns a list of calls, a pending panic and (only when
// called by a defer) the right to recover its caller's panic. All three
// are ordinary GC roots saved with the other locals on event suspension.
type unwindState struct {
	fn                        *ssa.Function
	sites                     []*ssa.Defer
	head, failure, permission int
	exiting                   int // persistent across panicking and suspended defers
	drain, after              int
	faultBase                 int // first shared fault case, or zero for inline checks
	inDefer                   bool
	sharedHead                bool
	checkFault                bool
	exitDepth                 int
	faultExits                []int
}

func deferOwner(d *ssa.Defer) *ssa.Function {
	owner := d.Parent()
	for d.DeferStack != nil && owner.Recover == nil && owner.Parent() != nil {
		owner = owner.Parent()
	}
	return owner
}

func (e *emitter) handles() bool {
	return e.fn != nil && e.fn.Recover != nil
}

func (e *emitter) rootLocal() int {
	id := e.scratch()
	e.addRoot(id, types.NewPointer(types.Typ[types.Byte]))
	return id
}

func (e *emitter) prepareUnwind(fn *ssa.Function) {
	if e.panicFn == nil {
		return
	}
	if fn.Pkg == e.panicFn.Pkg && fn.Name() != "main" {
		// Panic construction cannot recursively enter its own unwinder.
		// Public runtime APIs are ordinary Go code, including their lexical
		// closures, and need the same defer/recover behavior as user code.
		file := fn.Prog.Fset.Position(fn.Pos()).Filename
		if fn.Name() == "drainGoexit" || !strings.HasSuffix(file, "api.go") {
			return
		}
	}
	e.fn = fn
	e.permission = -1
	if e.handles() {
		e.sites = e.deferSites[fn]
		for _, site := range e.sites {
			if site.DeferStack != nil {
				e.sharedHead = true
			}
			if b, ok := site.Call.Value.(*ssa.Builtin); ok && b.Name() == "recover" && e.permission < 0 {
				e.permission = e.rootLocal()
			}
		}
		e.head = e.rootLocal()
		e.failure = e.rootLocal()
		e.exiting = e.scratch()
		e.after = e.scratch()
	}
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if call, ok := inst.(ssa.CallInstruction); ok && e.permission < 0 {
				if b, ok := call.Common().Value.(*ssa.Builtin); ok && b.Name() == "recover" {
					e.permission = e.rootLocal()
				} else if fn := call.Common().StaticCallee(); fn != nil && fn.Pkg != nil && fn.Pkg.Pkg.Path() == "reflect" && fn.Name() == "relayRecover" {
					e.permission = e.rootLocal()
				}
			}
		}
	}
}

func (e *emitter) word(addr int) {
	e.i32(addr)
	e.Code.Mem(wasm.I32Load, 2, 0)
}

func (e *emitter) clearWord(addr int) {
	e.i32(addr)
	e.i32(0)
	e.Code.Mem(wasm.I32Store, 2, 0)
}

func (e *emitter) handlers(delta int) {
	e.i32(runtime.Handlers)
	e.word(runtime.Handlers)
	e.i32(delta)
	e.Code.Op(wasm.I32Add)
	e.Code.Mem(wasm.I32Store, 2, 0)
}

func (e *emitter) drainGoexit() {
	if e.drainExit != nil && e.Export != "" {
		e.Code.Op(wasm.Call)
		e.Code.Index(e.indices[e.drainExit])
	}
}

func (e *emitter) enterUnwind() {
	e.drainGoexit()
	if e.fn == nil {
		return
	}
	if e.handles() {
		e.handlers(1)
	}
	// A synthetic receiver adapter is transparent to recover. An ordinary
	// function must consume the permission even if it never calls recover.
	for _, prefix := range []string{"wrapper for ", "bound method wrapper for ", "thunk for "} {
		if strings.HasPrefix(e.fn.Synthetic, prefix) {
			return
		}
	}
	if e.permission >= 0 {
		e.word(runtime.Recovering)
		e.set(e.permission)
	}
	e.clearWord(runtime.Recovering)
}

func (e *emitter) recoverValue() {
	if e.fn == nil || e.permission < 0 {
		e.i32(0)
		return
	}
	// A zero permission points at the permanent nil interface. Copy the
	// header before clearing the panic cell so a second recover sees nil.
	e.local(wasm.LocalGet, e.permission)
	e.Code.Mem(wasm.I32Load, 2, 4)
	if e.inDefer {
		// A bare "defer recover()" cannot reach past an intervening
		// panic. After inner recovery it can see its caller's panic.
		e.Code.Op(wasm.I32Eqz, wasm.I32Eqz)
		e.local(wasm.LocalGet, e.failure)
		e.Code.Op(wasm.I32Eqz, wasm.I32And)
	}
	e.Code.Op(wasm.If, wasm.I32)
	e.local(wasm.LocalGet, e.permission)
	e.i32(8)
	e.helper("snapshot")
	e.local(wasm.LocalGet, e.permission)
	e.i32(0)
	e.i32(8)
	e.Code.Fill()
	e.Code.Op(wasm.Else)
	e.i32(0)
	e.Code.Op(wasm.End)
}

// One heap record per registration: next, site index, then the
// function/receiver and evaluated arguments in 8-byte slots. Capturing the
// same SSA register on different iterations must preserve different values.
func (e *emitter) pushDefer(x *ssa.Defer) error {
	index := slices.Index(e.deferSites[deferOwner(x)], x)
	if index < 0 || (x.DeferStack == nil && !e.handles()) {
		return fmt.Errorf("missing defer owner for %s", x)
	}
	if err := e.checkReceiver(&x.Call); err != nil {
		return err
	}
	args := callArgs(&x.Call)
	node := e.scratch()
	if off := e.deferEnv[x]; off != 0 {
		// An immediately deferred closure and its registration have
		// the same lifetime. Both pointers root the combined record.
		if err := e.load(x.Call.Value); err != nil {
			return err
		}
		e.i32(off)
		e.Code.Op(wasm.I32Add)
	} else {
		e.i32(8 + 8*len(args))
		e.helper("alloc")
	}
	e.local(wasm.LocalTee, node)
	if x.DeferStack != nil {
		if err := e.load(x.DeferStack); err != nil {
			return err
		}
		e.Code.Mem(wasm.I32Load, 2, 0)
	} else {
		e.local(wasm.LocalGet, e.head)
	}
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.local(wasm.LocalGet, node)
	e.i32(index)
	e.Code.Mem(wasm.I32Store, 2, 4)
	for i, v := range args {
		k, err := e.representation(v.Type())
		if err != nil {
			return err
		}
		e.local(wasm.LocalGet, node)
		if err := e.load(v); err != nil {
			return err
		}
		_, store, align := slotOps(k)
		e.Code.Mem(store, align, 8+i*8)
	}
	if x.DeferStack != nil {
		if err := e.load(x.DeferStack); err != nil {
			return err
		}
		e.local(wasm.LocalGet, node)
		e.Code.Mem(wasm.I32Store, 2, 0)
	} else {
		e.local(wasm.LocalGet, node)
		e.set(e.head)
	}
	return nil
}

func (e *emitter) deferHead() {
	e.local(wasm.LocalGet, e.head)
	if e.sharedHead {
		e.Code.Mem(wasm.I32Load, 2, 0)
	}
}

func (e *emitter) popDefer() {
	e.clearWord(runtime.Recovering)
	if e.sharedHead {
		e.local(wasm.LocalGet, e.head)
	}
	e.deferHead()
	e.Code.Mem(wasm.I32Load, 2, 0)
	if e.sharedHead {
		e.Code.Mem(wasm.I32Store, 2, 0)
	} else {
		e.set(e.head)
	}
}

// Jump to a dispatch case from inside extra nested Wasm constructs.
func (e *emitter) jumpPC(extra int) {
	e.local(wasm.LocalSet, e.pc)
	e.Code.Op(wasm.Br)
	e.Code.Index(e.cases - 1 - e.current + extra)
}

func (e *emitter) runDefers(after, extra int) {
	e.i32(after)
	e.local(wasm.LocalSet, e.after)
	e.i32(e.drain)
	e.jumpPC(extra)
}

// A panic crosses a call boundary using a single transient memory word.
// Only frames with registered defer sites can stop the propagation. At the
// outer boundary, trap after all Go cleanup has already run.
func (e *emitter) propagate() {
	// An unrecovered panic may cross several deferred calls. Forward
	// its original location before releasing the handler's trace frame.
	if e.handles() {
		e.rememberFault()
	}
	e.leaveFrame()
	if e.guestPanic != 0 && (e.drainExit == nil || e.Export == "") {
		e.Code.Op(wasm.Call)
		e.Code.Index(e.guestPanic)
	} else {
		e.checkUnhandled()
	}
	e.zeroReturn()
}

func (e *emitter) checkUnhandled() {
	e.word(runtime.Handlers)
	e.Code.Op(wasm.I32Eqz, wasm.If, wasm.Empty)
	e.word(runtime.Pending)
	e.i32(runtime.TaskExit)
	e.Code.Op(wasm.I32Ne, wasm.If, wasm.Empty, wasm.Unreachable, wasm.End)
	e.drainGoexit()
	e.Code.Op(wasm.End)
}

// A new panic supersedes any earlier one that reached this same frame.
// A caller's protected panic stays in its own frame until this one escapes.
func (e *emitter) acceptPanic(extra int) {
	if !e.handles() {
		e.branchOnFault(wasm.Br, 0, extra)
		return
	}
	if e.faultBase != 0 && !e.inDefer {
		e.branchToDeferFault(wasm.Br, deferPending, extra)
		return
	}
	e.drainPanic(extra)
}

func (e *emitter) drainPanic(extra int) {
	e.traceFault()
	e.word(runtime.Pending)
	e.set(e.failure)
	// A panic raised while running an exit defer can be recovered, but
	// recovery must then continue the interrupted exit.
	e.local(wasm.LocalGet, e.failure)
	e.i32(runtime.TaskExit)
	e.Code.Op(wasm.I32Eq)
	e.word(runtime.CarryExit)
	e.Code.Op(wasm.I32Or)
	e.local(wasm.LocalGet, e.exiting)
	e.Code.Op(wasm.I32Or)
	e.set(e.exiting)
	e.clearWord(runtime.CarryExit)
	e.clearWord(runtime.Pending)
	if e.inDefer {
		e.popDefer()
	}
	e.runDefers(e.starts[e.fn.Recover.Index], extra)
}

// A function without defer always leaves the frame on panic. Share one
// cold exit per kind of guard instead of emitting the entire propagation
// sequence after each call and pointer check. Zero denotes a pending
// panic already built by a callee or an inline check. Extra counts the
// nested blocks that surround an inline check.
func (e *emitter) branchOnFault(op byte, code, extra int) {
	label := slices.Index(e.faultExits, code)
	if label < 0 {
		label = len(e.faultExits)
		e.faultExits = append(e.faultExits, code)
	}
	e.Code.Op(op)
	e.Code.Index(e.exitDepth - e.current + extra + label)
}

func (e *emitter) emitFaultExits(body int) error {
	if len(e.faultExits) == 0 {
		return nil
	}
	// The first guard targets the innermost block. Wrap the dispatch
	// loop (including its suspension exit) only in labels actually used.
	// Each guard still constructs its own panic. All paths share the
	// same frame cleanup and propagation, just outside the final label.
	labels := len(e.faultExits)
	if labels > 1 {
		labels++
	}
	n := 2 * labels
	e.Code = append(e.Code, make([]byte, n)...)
	copy(e.Code[body+n:], e.Code[body:])
	for i := range labels {
		e.Code[body+2*i], e.Code[body+2*i+1] = wasm.Block, wasm.Empty
	}
	for i, code := range e.faultExits {
		e.Code.Op(wasm.End)
		if code != 0 {
			if err := e.makePanic(nil, code); err != nil {
				return err
			}
		}
		if remaining := len(e.faultExits) - 1 - i; remaining > 0 {
			e.Code.Op(wasm.Br)
			e.Code.Index(remaining)
		}
	}
	if len(e.faultExits) > 1 {
		e.Code.Op(wasm.End)
	}
	e.propagate()
	return nil
}

func (e *emitter) checkCall() {
	if e.fn == nil {
		return
	}
	e.word(runtime.Pending)
	if e.faultBase != 0 && !e.inDefer {
		e.branchToDeferFault(wasm.BrIf, deferPending, 0)
		return
	}
	if !e.handles() {
		e.branchOnFault(wasm.BrIf, 0, 0)
		return
	}
	e.Code.Op(wasm.If, wasm.Empty)
	e.acceptPanic(1)
	e.Code.Op(wasm.End)
}

// Raise either a user value (code zero) or a runtime.Error. Fault reports
// from scalar helpers are consumed before allocating the typed panic.
func (e *emitter) raise(v ssa.Value, code, extra int) error {
	if e.fn == nil {
		e.Code.Op(wasm.Unreachable)
		return nil
	}
	if err := e.makePanic(v, code); err != nil {
		return err
	}
	e.acceptPanic(extra)
	return nil
}

func (e *emitter) makePanic(v ssa.Value, code int) error {
	if !e.handles() {
		e.rememberFault()
	} else if code == 0 && e.traced {
		// newPanic returns a cell before running the deferred calls.
		// Preserve its logical frame above the user panic site while a
		// defer inspects its callers.
		e.i32(runtime.TraceFault)
		e.integer(wasm.I32, runtime.Named|int64(e.trace.entries[e.panicFn]))
		e.Code.Mem(wasm.I32Store, 2, 0)
		e.i32(runtime.TraceFaultModule)
		e.address(e.trace.address)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
	e.i32(runtime.Pending)
	if code == runtime.Fault {
		e.word(runtime.Fault)
		e.widenInt()
		e.word(runtime.FaultName)
		e.clearWord(runtime.Fault)
		e.clearWord(runtime.FaultName)
		e.Code.Op(wasm.Call)
		e.Code.Index(e.indices[e.panicFn.Pkg.Func("newFault")])
	} else {
		if v == nil {
			e.i32(0)
		} else if err := e.load(v); err != nil {
			return err
		}
		e.goInt(code)
		e.Code.Op(wasm.Call)
		e.Code.Index(e.indices[e.panicFn])
	}
	e.Code.Mem(wasm.I32Store, 2, 0)
	return nil
}

func (e *emitter) guard(code int) { e.guardAt(code, 0) }

// extra counts nested Wasm control constructs at the check site.
func (e *emitter) guardAt(code, extra int) {
	if e.fn != nil && !e.handles() {
		e.branchOnFault(wasm.BrIf, code, extra)
		return
	}
	if e.faultBase != 0 && !e.inDefer {
		switch code {
		case runtime.Fault:
			e.branchToDeferFault(wasm.BrIf, deferRuntime, extra)
			return
		case runtime.FaultNil:
			e.branchToDeferFault(wasm.BrIf, deferNil, extra)
			return
		}
	}
	e.Code.Op(wasm.If, wasm.Empty)
	e.raise(nil, code, extra+1)
	e.Code.Op(wasm.End)
}

func (e *emitter) faultGuard() {
	if !e.checkFault {
		return
	}
	e.checkFault = false
	e.word(runtime.Fault)
	e.guard(runtime.Fault)
}

const (
	deferRuntime = iota
	deferNil
	deferPending
	deferFaultCount
)

func (e *emitter) branchToDeferFault(op byte, target, extra int) {
	e.Code.Op(op)
	e.Code.Index(e.faultBase + target - 1 - e.current + extra)
}

// The final dispatch cases drain the per-invocation list. Normal returns
// continue just after RunDefers. Recovery resumes in SSA's Recover block,
// which reads named results and zero-initialized unnamed result cells.
func (e *emitter) deferCases() error {
	// Shared constructors join the same pending-panic path used by
	// callers. Keep this inside the loop so recovery may run defers,
	// suspend and resume using the original frame.
	if e.faultBase != 0 {
		for i, code := range [...]int{deferRuntime: runtime.Fault, deferNil: runtime.FaultNil} {
			e.Code.Op(wasm.End)
			e.current = e.faultBase + i
			if err := e.makePanic(nil, code); err != nil {
				return err
			}
			e.branchToDeferFault(wasm.Br, deferPending, 0)
		}
		e.Code.Op(wasm.End)
		e.current = e.faultBase + deferPending
		e.drainPanic(0)
	}

	e.Code.Op(wasm.End)
	e.current = e.drain
	e.deferHead()
	e.Code.Op(wasm.If, wasm.Empty)
	e.deferHead()
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.i32(e.drain + 1)
	e.Code.Op(wasm.I32Add)
	e.jumpPC(1)
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, e.failure)
	e.Code.Op(wasm.If, wasm.Empty)
	e.i32(runtime.Pending)
	e.local(wasm.LocalGet, e.failure)
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.i32(runtime.CarryExit)
	e.local(wasm.LocalGet, e.exiting)
	e.local(wasm.LocalGet, e.failure)
	e.i32(runtime.TaskExit)
	e.Code.Op(wasm.I32Ne, wasm.I32And)
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.propagate()
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, e.after)
	e.jumpPC(0)

	e.inDefer = true
	for _, site := range e.sites {
		e.Code.Op(wasm.End)
		e.current++
		if err := e.deferredCall(site); err != nil {
			return err
		}
	}
	return nil
}

func (e *emitter) deferredCall(site *ssa.Defer) error {
	// Scratch locals are reloaded from the still-rooted record on resume.
	// Never overwrite an SSA register used by the normal return path.
	saved := e.locals
	e.locals = make(map[ssa.Value]int)
	for i, v := range callArgs(&site.Call) {
		kind, err := e.representation(v.Type())
		if err != nil {
			return err
		}
		id := e.temp(kind)
		e.locals[v] = id
		e.deferHead()
		load, _, align := slotOps(kind)
		e.Code.Mem(load, align, 8+8*i)
		e.local(wasm.LocalSet, id)
	}
	e.i32(runtime.Recovering)
	e.local(wasm.LocalGet, e.failure)
	e.Code.Mem(wasm.I32Store, 2, 0)
	if err := e.call(&ssa.Call{Call: site.Call}); err != nil {
		return err
	}
	e.locals = saved
	for range site.Call.Signature().Results().Len() {
		e.Code.Op(wasm.Drop)
	}
	e.faultGuard()
	e.clearWord(runtime.Recovering)
	if e.callSuspends(&site.Call) {
		e.unwind(e.current)
	}
	e.checkCall()
	e.popDefer()
	// A successful recover cleared the caller-owned interface header.
	e.local(wasm.LocalGet, e.failure)
	e.Code.Mem(wasm.I32Load, 2, 4)
	e.Code.Op(wasm.I32Eqz, wasm.If, wasm.Empty)
	e.i32(runtime.TaskExit)
	e.i32(0)
	e.local(wasm.LocalGet, e.exiting)
	e.Code.Op(wasm.Select)
	e.set(e.failure)
	e.Code.Op(wasm.End)
	e.i32(e.drain)
	e.jumpPC(0)
	return nil
}
