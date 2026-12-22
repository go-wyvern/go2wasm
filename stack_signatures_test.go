package go2wasm_test

import "testing"

func TestStackPrefixSeparatesFramesAndCallers(t *testing.T) {
	m := gcModule(t, `package probe
import ("runtime"; "strings")
func one(buf []byte) int { return runtime.Stack(buf,false) }
func two(buf []byte) int { return runtime.Stack(buf,false) }
func nested(buf []byte) int { return one(buf) }
func Check() bool {
	var large [1024]byte
	// The caller's line number is part of the result. Keep one call site
	// for the complete stack and all truncated copies.
	var line string
	for sz:=len(large);sz>=0;sz-- {
		if sz<len(large){large[sz]=0xff}
		got:=one(large[:sz])
		if sz==len(large) {
			line=string(large[:got])
			if !strings.Contains(line,"probe.one()") || !strings.Contains(line,"probe.Check()") {return false}
			sz=got+1
		} else if got!=sz || string(large[:got])!=line[:sz] || large[sz]!=0xff {return false}
	}
	n:=two(large[:])
	if !strings.Contains(string(large[:n]),"probe.two()") {return false}
	one(large[:])
	n=nested(large[:])
	if !strings.Contains(string(large[:n]),"probe.nested()") {return false}
	n=one(large[:])
	return !strings.Contains(string(large[:n]),"probe.nested()") && one(nil)==0
}`)
	gcCheck(t, m, "Check", 1)
}

func TestCanonicalSignaturesAcrossGC(t *testing.T) {
	m := gcModule(t, `package probe
import ("reflect"; "runtime")
type X int
func (x X) Add(n int) int {return int(x)+n}
func (x X) Other(n int) string {return "ok"}
func Check() bool {
	t:=reflect.TypeOf(X(0))
	a:=reflect.TypeOf(X.Add)
	b:=reflect.TypeOf(X.Other)
	for i:=1;i<=20;i++ {
		reflect.ArrayOf(i,t)
		ma:=t.Method(0)
		mb:=t.Method(1)
		runtime.GC()
		if ma.Type!=a || mb.Type!=b || t.Method(0).Type!=a || t.Method(1).Type!=b {return false}
		if reflect.ValueOf(X(i)).Method(0).Call([]reflect.Value{reflect.ValueOf(1)})[0].Int()!=int64(i+1) {return false}
	}
	return true
}`)
	gcCheck(t, m, "Check", 1)
}
