//go:build !js

package engine

import (
	"context"
	"encoding/binary"
	"math"
	"reflect"

	"github.com/go-wyvern/go2wasm/internal/wasm"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// InstallJS gives one standalone or host instance its own ECMAScript realm.
// Activate it for each top-level call with the context of that invocation.
// No Go objects or host capabilities are published on the global object.
func InstallJS(ctx context.Context, rt wazero.Runtime) (func(context.Context) func(), error) {
	vm := goja.New()
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	vm.SetMaxCallStackSize(1024)
	js := &jsRealm{
		vm:        vm,
		ids:       make(map[any]uint32),
		callbacks: make(map[uint32]*goja.Object),
	}
	js.stringify, _ = goja.AssertFunction(vm.Get("String"))
	// Reflect.set and deleteProperty ignore failed assignments, whereas
	// goja.Object.Set and Delete have strict-mode throwing semantics.
	props := vm.Get("Reflect").ToObject(vm)
	js.get, _ = goja.AssertFunction(props.Get("get"))
	js.set, _ = goja.AssertFunction(props.Get("set"))
	js.del, _ = goja.AssertFunction(props.Get("deleteProperty"))
	// Reserved refs match syscall/js and the browser Worker.
	js.ref(goja.Undefined())
	js.ref(goja.Null())
	js.ref(vm.GlobalObject())
	js.ref(vm.ToValue(true))
	js.ref(vm.ToValue(false))
	_, err := rt.NewHostModuleBuilder(wasm.JSModule).
		NewFunctionBuilder().WithFunc(js.call).Export("call").
		NewFunctionBuilder().WithFunc(js.sweep).Export("sweep").
		NewFunctionBuilder().WithFunc(func(uint32) {}).Export("traceGC").
		Instantiate(ctx)
	if err != nil {
		return nil, err
	}
	// wazero can interrupt Wasm, but an active JavaScript call runs inside
	// the host until it returns or the JS engine receives an interrupt.
	return func(ctx context.Context) func() {
		js.ctx = ctx
		if ctx.Done() == nil {
			return func() { js.ctx = nil }
		}
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			vm.Interrupt(ctx.Err())
			close(done)
		})
		return func() {
			if !stop() {
				// If cancellation raced with normal completion, never
				// deliver a stale interrupt to the next host call.
				<-done
				vm.ClearInterrupt()
			}
			js.ctx = nil
		}
	}, nil
}

const jsHandleLimit = 1 << 20

type jsRealm struct {
	callbackArgs  goja.Value
	ctx           context.Context // current entry, not the one that registered a callback
	vm            *goja.Runtime
	stringify     goja.Callable
	get, set, del goja.Callable
	refs          []goja.Value
	free          []uint32
	ids           map[any]uint32
	callbacks     map[uint32]*goja.Object
}

func jsKey(v goja.Value) any {
	// goja Unicode strings may contain slices. Keep them out of map keys.
	// Number bits distinguish signed zeros and allow NaNs as keys.
	var key any = v
	switch {
	case goja.IsString(v):
		key = v.String()
	case goja.IsNumber(v):
		key = math.Float64bits(v.ToFloat())
	}
	return key
}

// Intern until the Wasm collector has traced all Go references, including
// the suspended frames of nested callbacks.
func (j *jsRealm) ref(v goja.Value) uint32 {
	if v == nil {
		return 0
	}
	key := jsKey(v)
	if id, ok := j.ids[key]; ok && j.refs[id].SameAs(v) {
		return id
	}
	if n := len(j.free); n != 0 {
		id := j.free[n-1]
		j.free = j.free[:n-1]
		j.refs[id] = v
		j.ids[key] = id
		return id
	}
	if len(j.refs) >= jsHandleLimit {
		panic("syscall/js: reference table full")
	}
	id := uint32(len(j.refs))
	j.refs = append(j.refs, v)
	j.ids[key] = id
	return id
}

func (j *jsRealm) sweep(_ context.Context, m api.Module, ptr uint32) {
	marks := jsBytes(m, ptr, jsHandleLimit/8)
	for id := 5; id < len(j.refs); id++ {
		v := j.refs[id]
		if v == nil || marks[id>>3]&(1<<(id&7)) != 0 {
			continue
		}
		// Two distinct JS strings can have the same Go representation.
		if key := jsKey(v); j.ids[key] == uint32(id) {
			delete(j.ids, key)
		}
		j.refs[id] = nil
		j.free = append(j.free, uint32(id))
	}
}

func (j *jsRealm) value(id uint32) goja.Value {
	if id == jsHandleLimit && j.callbackArgs != nil {
		return j.callbackArgs
	}
	if id >= uint32(len(j.refs)) || j.refs[id] == nil {
		panic("syscall/js: invalid reference")
	}
	return j.refs[id]
}

func jsMemory(m api.Module) api.Memory {
	mem := m.ExportedMemory(wasm.MemoryName)
	if mem == nil {
		panic("syscall/js: missing memory")
	}
	return mem
}

func jsBytes(m api.Module, ptr, n uint32) []byte {
	b, ok := jsMemory(m).Read(ptr, n)
	if !ok {
		panic("syscall/js: memory out of bounds")
	}
	return b
}

func (j *jsRealm) args(m api.Module, ptr, n uint32) []goja.Value {
	if n > 1<<20 {
		panic("syscall/js: too many arguments")
	}
	src := jsBytes(m, ptr, 4*n)
	args := make([]goja.Value, n)
	for i := range args {
		args[i] = j.value(binary.LittleEndian.Uint32(src[4*i:]) &^ 0x6a400000)
	}
	return args
}

func (j *jsRealm) callback(m api.Module, id uint32) uint32 {
	var fn *goja.Object
	fn = j.vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if j.callbacks[id] != fn {
			panic(j.vm.NewTypeError("syscall/js: released function"))
		}
		items := make([]any, len(call.Arguments))
		for i, v := range call.Arguments {
			items[i] = v
		}
		// Get a fresh wazero function handle for every re-entry. A callback
		// can itself invoke JavaScript and synchronously trigger another.
		dispatch := m.ExportedFunction(wasm.JSCallback)
		if dispatch == nil {
			panic("syscall/js: missing callback export")
		}
		// The private argument array never escapes syscall/js.dispatch.
		// Borrow a handle until return, including across nested callbacks.
		prev := j.callbackArgs
		j.callbackArgs = j.vm.NewArray(items...)
		defer func() { j.callbackArgs = prev }()
		res, err := dispatch.Call(j.ctx, uint64(id), uint64(j.ref(call.This)), jsHandleLimit)
		if err != nil {
			panic(err)
		}
		if len(res) != 1 {
			panic("syscall/js: invalid callback result")
		}
		return j.value(uint32(res[0]))
	}).ToObject(j.vm)
	j.callbacks[id] = fn
	return j.ref(fn)
}

// Exceptions thrown by JS are returned as tagged references for js.Error.
// Keep Wasm traps, os.Exit and context cancellation on the engine error path.
func (j *jsRealm) call(_ context.Context, m api.Module, op, a, b, c, d uint32) (result uint32) {
	if ex := j.vm.Try(func() {
		result = j.dispatch(m, op, a, b, c, d)
	}); ex != nil {
		return 1<<31 | j.ref(ex.Value())
	}
	return
}

func jsBool(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}

func (j *jsRealm) valueType(v goja.Value) uint32 {
	switch {
	case goja.IsUndefined(v):
		return 0
	case goja.IsNull(v):
		return 1
	case goja.IsNumber(v):
		return 3
	case goja.IsString(v):
		return 4
	case goja.IsBigInt(v):
		panic(j.vm.NewTypeError("syscall/js: unsupported BigInt"))
	}
	switch v.(type) {
	case *goja.Symbol:
		return 5
	case *goja.Object:
		if _, ok := goja.AssertFunction(v); ok {
			return 7
		}
		return 6
	}
	return 2
}

func jsApply(fn goja.Callable, this goja.Value, args ...goja.Value) goja.Value {
	result, err := fn(this, args...)
	if err != nil {
		panic(err)
	}
	return result
}

func (j *jsRealm) invoke(v, this goja.Value, args []goja.Value) uint32 {
	fn, ok := goja.AssertFunction(v)
	if !ok {
		panic(j.vm.NewTypeError("not a function"))
	}
	return j.ref(jsApply(fn, this, args...))
}

func (j *jsRealm) bytes(id uint32) []byte {
	val := j.value(id)
	// Both Uint8Array and Uint8ClampedArray export byte slices, preserving
	// the offset and length when JavaScript passes a subarray.
	if val.ExportType() != reflect.TypeFor[[]byte]() {
		panic(j.vm.NewTypeError("expected Uint8Array or Uint8ClampedArray"))
	}
	return val.Export().([]byte)
}

// The opcode order is shared with the bundled syscall/js package.
func (j *jsRealm) dispatch(m api.Module, op, a, b, c, d uint32) uint32 {
	switch op {
	case 21: // Scalar arguments are only accelerated in the browser.
		return 0
	case 1: // string from UTF-8
		return j.ref(j.vm.ToValue(string(jsBytes(m, a, b))))
	case 2: // number
		f, ok := jsMemory(m).ReadFloat64Le(a)
		if !ok {
			panic("syscall/js: invalid number address")
		}
		return j.ref(j.vm.ToValue(f))
	case 3: // Type
		return j.valueType(j.value(a))
	case 4: // Float
		if !jsMemory(m).WriteFloat64Le(b, j.value(a).ToFloat()) {
			panic("syscall/js: invalid number address")
		}
	case 5: // UTF-8 size query or copy
		s := j.value(a).String()
		if uint32(len(s)) <= c {
			copy(jsBytes(m, b, uint32(len(s))), s)
		}
		return uint32(len(s))
	case 6: // Get
		return j.ref(jsApply(j.get, goja.Undefined(), j.value(a), j.value(b)))
	case 7: // Set
		jsApply(j.set, goja.Undefined(), j.value(a), j.value(b), j.value(c))
	case 8: // Delete
		jsApply(j.del, goja.Undefined(), j.value(a), j.value(b))
	case 9: // Invoke
		return j.invoke(j.value(a), goja.Undefined(), j.args(m, b, c))
	case 10: // New
		obj, err := j.vm.New(j.value(a), j.args(m, b, c)...)
		if err != nil {
			panic(err)
		}
		return j.ref(obj)
	case 11: // Call
		this := j.value(a)
		args := j.args(m, c, d) // A getter may re-enter Go and run GC.
		fn := jsApply(j.get, goja.Undefined(), this, j.value(b))
		return j.invoke(fn, this, args)
	case 12: // FuncOf
		return j.callback(m, a)
	case 13: // Release
		delete(j.callbacks, a)
	case 14: // Equal
		return jsBool(j.value(a).StrictEquals(j.value(b)))
	case 15: // InstanceOf
		right, ok := j.value(b).(*goja.Object)
		if !ok {
			panic(j.vm.NewTypeError("expected instanceof object"))
		}
		return jsBool(j.vm.InstanceOf(j.value(a), right))
	case 16: // Truthy
		return jsBool(j.value(a).ToBoolean())
	case 17: // String
		return j.ref(jsApply(j.stringify, goja.Undefined(), j.value(a)))
	case 18: // CopyBytesToGo
		src := j.bytes(c)
		return uint32(copy(jsBytes(m, a, min(b, uint32(len(src)))), src))
	case 19: // CopyBytesToJS
		dst := j.bytes(a)
		return uint32(copy(dst, jsBytes(m, b, min(c, uint32(len(dst))))))
	default:
		panic("syscall/js: invalid operation")
	}
	return 0
}
