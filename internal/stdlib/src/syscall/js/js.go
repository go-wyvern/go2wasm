//go:build ignore

// Package js implements the synchronous syscall/js API for standalone
// and host modules. Handles belong to one JS realm and are traced by the Go heap.
package js

import (
	"runtime"
	"unsafe"
)

// These operation numbers are shared by internal/engine/javascript.go
// and web/javascript.js. Arguments and return values are wasm32 words.
// String operations, byte copies and synchronous arguments borrow buffers.
const (
	opString uint32 = iota + 1
	opNumber
	opType
	opFloat
	opUTF8
	opGet
	opSet
	opDelete
	opInvoke
	opNew
	opCall
	opCallback
	opRelease
	opEqual
	opInstanceOf
	opTruthy
	opStringify
	opCopyToGo
	opCopyToJS
)

// Replaced by the compiler with the go2wasm.js.call function import.
func hostCall(op, a, b, c, d uint32) uint32 { panic("syscall/js: missing host") }

func request(op, a, b, c, d uint32) uint32 {
	r := hostCall(op, a, b, c, d)
	const thrown = 1 << 31
	if r&thrown != 0 {
		ref := reference(r &^ thrown)
		panic(Error{Value{ref: ref}})
	}
	return r
}

// Browsers can borrow scalar arguments for one synchronous call. Register
// concrete descriptors, not just underlying kinds: ValueOf rejects named types.
// Runtimes without this extension continue to use the handle vector.
const (
	opScalars = 21 + iota
	opScalarInvoke
	opScalarSet
	opScalarNew
	opGetString
	slowPath = 1 << 21
)

// Keep compact inline descriptors alive for as long as the JS realm
// can compare their addresses, including after explicit collections.
var scalarTypes = [...]any{Value{}, float32(0), float64(0), int32(0), uint32(0), int(0), uint(0), false, ""}
var scalarCalls bool

func init() {
	scalarCalls = hostCall(opScalars, uint32(uintptr(unsafe.Pointer(&scalarTypes))),
		uint32(unsafe.Sizeof(scalarTypes[0])), uint32(unsafe.Sizeof(int(0))), uint32(len(scalarTypes))) == 1
}

type Type int

const (
	TypeUndefined Type = iota
	TypeNull
	TypeBoolean
	TypeNumber
	TypeString
	TypeSymbol
	TypeObject
	TypeFunction
)

func (t Type) String() string {
	switch t {
	case TypeUndefined:
		return "undefined"
	case TypeNull:
		return "null"
	case TypeBoolean:
		return "boolean"
	case TypeNumber:
		return "number"
	case TypeString:
		return "string"
	case TypeSymbol:
		return "symbol"
	case TypeObject:
		return "object"
	case TypeFunction:
		return "function"
	}
	panic("bad type")
}

type Value struct {
	_   [0]func()
	ref unsafe.Pointer
}

// Encode a realm-local ID as a non-dereferenceable pointer outside linear
// memory. The ordinary pointer rules now cover shadow slots, static roots,
// slices and suspended tasks, without allocating a finalizer per value.
// Match JSHandleTag in internal/runtime/source.go. The extra bit preserves
// the borrowed argument vector (1<<20) across nested callbacks.
const handleTag = 0x6a400000

func reference(id uint32) unsafe.Pointer {
	if id == 0 {
		return nil
	}
	return unsafe.Pointer(uintptr(handleTag | id))
}

func raw(p unsafe.Pointer) uint32 { return uint32(uintptr(p)) &^ handleTag }

type Error struct{ Value }

func (e Error) Error() string {
	if e.Type() == TypeObject {
		return "JavaScript error: " + e.Get("message").String()
	}
	return "JavaScript error: " + e.String()
}

type ValueError struct {
	Method string
	Type   Type
}

func (e *ValueError) Error() string {
	return "syscall/js: call of " + e.Method + " on " + e.Type.String()
}

func Undefined() Value             { return Value{} }
func Null() Value                  { return Value{ref: reference(1)} }
func Global() Value                { return Value{ref: reference(2)} }
func (v Value) IsUndefined() bool  { return raw(v.ref) == 0 }
func (v Value) IsNull() bool       { return raw(v.ref) == 1 }
func (v Value) IsNaN() bool        { return v.Type() == TypeNumber && !v.Equal(v) }
func (v Value) Type() Type         { return Type(request(opType, raw(v.ref), 0, 0, 0)) }
func (v Value) Equal(w Value) bool { return request(opEqual, raw(v.ref), raw(w.ref), 0, 0) != 0 }
func (v Value) Truthy() bool       { return request(opTruthy, raw(v.ref), 0, 0, 0) != 0 }
func (v Value) InstanceOf(t Value) bool {
	return request(opInstanceOf, raw(v.ref), raw(t.ref), 0, 0) != 0
}

func number(f float64) Value {
	id := reference(request(opNumber, uint32(uintptr(unsafe.Pointer(&f))), 0, 0, 0))
	runtime.KeepAlive(&f)
	return Value{ref: id}
}
func text(s string) Value {
	id := reference(request(opString, uint32(uintptr(unsafe.Pointer(unsafe.StringData(s)))), uint32(len(s)), 0, 0))
	runtime.KeepAlive(s)
	return Value{ref: id}
}
func ValueOf(x any) Value {
	switch x := x.(type) {
	case nil:
		return Null()
	case Value:
		return x
	case Func:
		return x.Value
	case bool:
		if x {
			return Value{ref: reference(3)}
		}
		return Value{ref: reference(4)}
	case string:
		return text(x)
	case int:
		return number(float64(x))
	case int8:
		return number(float64(x))
	case int16:
		return number(float64(x))
	case int32:
		return number(float64(x))
	case int64:
		return number(float64(x))
	case uint:
		return number(float64(x))
	case uint8:
		return number(float64(x))
	case uint16:
		return number(float64(x))
	case uint32:
		return number(float64(x))
	case uint64:
		return number(float64(x))
	case uintptr:
		return number(float64(x))
	case unsafe.Pointer:
		return number(float64(uintptr(x)))
	case float32:
		return number(float64(x))
	case float64:
		return number(x)
	case []any:
		v := Global().Get("Array").New(len(x))
		for i, el := range x {
			v.SetIndex(i, el)
		}
		return v
	case map[string]any:
		v := Global().Get("Object").New()
		for k, el := range x {
			v.Set(k, el)
		}
		return v
	}
	panic("ValueOf: invalid value")
}

func (v Value) require(method string, kind Type) {
	if t := v.Type(); t != kind && !(kind == TypeObject && t == TypeFunction) {
		panic(&ValueError{"Value." + method, t})
	}
}
func (v Value) Get(key string) Value {
	if scalarCalls {
		result := reference(request(opGetString, raw(v.ref), uint32(uintptr(unsafe.Pointer(unsafe.StringData(key)))), uint32(len(key)), 0))
		runtime.KeepAlive(key)
		if raw(result) != slowPath {
			return Value{ref: result}
		}
	}
	v.require("Get", TypeObject)
	k := text(key).ref
	return Value{ref: reference(request(opGet, raw(v.ref), raw(k), 0, 0))}
}
func (v Value) Set(key string, x any) {
	if scalarCalls {
		result := request(opScalarSet, raw(v.ref), uint32(uintptr(unsafe.Pointer(unsafe.StringData(key)))), uint32(len(key)), uint32(uintptr(unsafe.Pointer(&x))))
		runtime.KeepAlive(key)
		runtime.KeepAlive(&x)
		if result != slowPath {
			return
		}
	}
	v.require("Set", TypeObject)
	k := text(key).ref
	val := ValueOf(x).ref
	request(opSet, raw(v.ref), raw(k), raw(val), 0)
}
func (v Value) Delete(key string) {
	v.require("Delete", TypeObject)
	k := text(key).ref
	request(opDelete, raw(v.ref), raw(k), 0, 0)
}
func (v Value) Index(i int) Value {
	v.require("Index", TypeObject)
	k := number(float64(i)).ref
	return Value{ref: reference(request(opGet, raw(v.ref), raw(k), 0, 0))}
}
func (v Value) SetIndex(i int, x any) {
	v.require("SetIndex", TypeObject)
	k := number(float64(i)).ref
	val := ValueOf(x).ref
	request(opSet, raw(v.ref), raw(k), raw(val), 0)
}
func (v Value) Length() int {
	v.require("Length", TypeObject)
	return v.Get("length").Int()
}

func (v Value) invoke(op uint32, key unsafe.Pointer, args []any) Value {
	// Keep converted values rooted while later arguments are converted.
	refs := make([]unsafe.Pointer, len(args))
	for i, x := range args {
		refs[i] = ValueOf(x).ref
	}
	ptr, n := uint32(uintptr(unsafe.Pointer(unsafe.SliceData(refs)))), uint32(len(refs))
	var id unsafe.Pointer
	if op == opCall {
		id = reference(request(op, raw(v.ref), raw(key), ptr, n))
	} else {
		id = reference(request(op, raw(v.ref), ptr, n, 0))
	}
	runtime.KeepAlive(refs)
	return Value{ref: id}
}
func (v Value) Invoke(args ...any) Value {
	if scalarCalls {
		result := reference(request(opScalarInvoke, raw(v.ref), uint32(uintptr(unsafe.Pointer(unsafe.SliceData(args)))), uint32(len(args)), 0))
		runtime.KeepAlive(args)
		if raw(result) != slowPath {
			return Value{ref: result}
		}
	}
	v.require("Invoke", TypeFunction)
	return v.invoke(opInvoke, nil, args)
}
func (v Value) New(args ...any) Value {
	if scalarCalls && len(args) == 0 {
		result := reference(request(opScalarNew, raw(v.ref), 0, 0, 0))
		if raw(result) != slowPath {
			return Value{ref: result}
		}
	}
	v.require("New", TypeFunction)
	return v.invoke(opNew, nil, args)
}
func (v Value) Call(method string, args ...any) Value {
	v.require("Call", TypeObject)
	return v.invoke(opCall, text(method).ref, args)
}

func (v Value) float(method string) float64 {
	v.require(method, TypeNumber)
	var f float64
	request(opFloat, raw(v.ref), uint32(uintptr(unsafe.Pointer(&f))), 0, 0)
	return f
}
func (v Value) Float() float64 { return v.float("Float") }
func (v Value) Int() int       { return int(v.float("Int")) }
func (v Value) Bool() bool {
	// Both realms reserve the boolean handles at initialization.
	switch raw(v.ref) {
	case 3:
		return true
	case 4:
		return false
	default:
		panic(&ValueError{"Value.Bool", v.Type()})
	}
}

func utf8String(ref unsafe.Pointer) string {
	n := request(opUTF8, raw(ref), 0, 0, 0)
	buf := make([]byte, n)
	request(opUTF8, raw(ref), uint32(uintptr(unsafe.Pointer(unsafe.SliceData(buf)))), n, 0)
	return string(buf)
}
func (v Value) String() string {
	t := v.Type()
	switch t {
	case TypeString:
		return utf8String(v.ref)
	case TypeNumber, TypeBoolean:
		return "<" + t.String() + ": " + utf8String(reference(request(opStringify, raw(v.ref), 0, 0, 0))) + ">"
	}
	return "<" + t.String() + ">"
}
func CopyBytesToGo(dst []byte, src Value) int {
	n := request(opCopyToGo, uint32(uintptr(unsafe.Pointer(unsafe.SliceData(dst)))), uint32(len(dst)), raw(src.ref), 0)
	runtime.KeepAlive(dst)
	return int(n)
}
func CopyBytesToJS(dst Value, src []byte) int {
	n := request(opCopyToJS, raw(dst.ref), uint32(uintptr(unsafe.Pointer(unsafe.SliceData(src)))), uint32(len(src)), 0)
	runtime.KeepAlive(src)
	return int(n)
}

type Func struct {
	Value
	id uint32
}

var nextID uint32
var callbacks = make(map[uint32]func(Value, []Value) any)

func FuncOf(fn func(this Value, args []Value) any) Func {
	if fn == nil {
		panic("syscall/js: nil callback")
	}
	nextID++
	id := nextID
	v := Value{ref: reference(request(opCallback, id, 0, 0, 0))}
	callbacks[id] = fn
	return Func{v, id}
}
func (f Func) Release() {
	if _, ok := callbacks[f.id]; ok {
		delete(callbacks, f.id)
		request(opRelease, f.id, 0, 0, 0)
	}
}

// Exported only when FuncOf is reachable. Re-entry runs on the active
// Wasm task and uses the original Go heap, channels and closure environment.
func dispatch(id, this, array uint32) uint32 {
	receiver := reference(this)
	fn := callbacks[id]
	if fn == nil {
		panic("syscall/js: released function")
	}
	values := Value{ref: reference(array)}
	args := make([]Value, values.Length())
	for i := range args {
		args[i] = values.Index(i)
	}
	return raw(ValueOf(fn(Value{ref: receiver}, args)).ref)
}
