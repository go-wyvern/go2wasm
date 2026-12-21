package go2wasm

import "testing"

func TestLinkHostGlobals(t *testing.T) {
	const service = `package service
import "runtime"
type state struct { Value int32; Next *state }
var Counter int32 = 1
var State = state{Value: 10}
var Values = []int32{2, 3}
var Lookup = map[string]int32{"score": 4}
var Queue = make(chan int32, 1)
var Callback = Increment
var Empty struct{}
var Saved any
var private int32
func init() { private++; Counter += private }
func Increment() int32 { Counter++; return Counter }
func CounterAddress() *int32 { return &Counter }
func EmptyAddress() *struct{} { return &Empty }
func Read() int32 {
    runtime.GC()
    return Counter + State.Value + State.Next.Value + Values[0] + Lookup["score"] + Saved.([]int32)[0]
}
func Receive() int32 { return <-Queue }
`
	// The concrete type of State is private to the host package. Guests can
	// still copy it, select its exported fields, and allocate through helpers.
	const guest = `package game
import ("host"; "runtime")
var initial = host.Counter
func Initial() int32 { return initial }
func Update() int32 {
    if &host.Counter != host.CounterAddress() || &host.Empty != host.EmptyAddress() {
        panic("host variable address changed")
    }
    host.Counter += 5
    host.State.Value++
    next := host.State
    next.Value = 12
    host.State.Next = &next
    host.Values = append(host.Values, 9)
    host.Values[0] = 20
    host.Lookup["score"] = 40
    host.Saved = []int32{6}
    host.Queue <- 42
    runtime.GC()
    return host.Callback()
}
func Observe() int32 { runtime.GC(); return host.Read() }
`
	e := New()
	host, err := e.CompileHost(files(service))
	if err != nil {
		t.Fatal(err)
	}
	wasm, err := e.CompileGuest(files(guest), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	a, b := loadGuest(t, h, wasm), loadGuest(t, h, wasm)
	checkCall(t, a, "Initial", 2)
	checkCall(t, b, "Initial", 2)
	checkCall(t, a, "Update", 8)
	checkCall(t, h, "Receive", 42)
	checkCall(t, b, "Observe", 97)
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 97)
	checkCall(t, b, "Observe", 97)
	checkCall(t, loadGuest(t, h, wasm), "Initial", 8)
}

func TestLinkApplicationHostGlobals(t *testing.T) {
	const path = "example.org/shared"
	e := New()
	e.Packages = map[string]map[string][]byte{
		path: files(`package shared
var Values = []int32{40}
var Count int32
func init() { Count++ }
`),
	}
	host, err := e.CompileHostPackage(files(`package main
import "example.org/shared"
func Read() int32 { return shared.Values[0] + shared.Count }
`), path)
	if err != nil {
		t.Fatal(err)
	}
	// Compiling through the saved declarations requires no package sources.
	wasm, err := New().CompileGuest(files(`package game
import "example.org/shared"
func Update() { shared.Values = append(shared.Values, 1); shared.Values[0]++; shared.Count++ }
`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	g := loadGuest(t, h, wasm)
	checkCall(t, h, "Read", 41)
	if _, err := g.Call(t.Context(), "Update"); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 43)
}
