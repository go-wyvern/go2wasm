package go2wasm

import "testing"

func TestScalarLifetimes(t *testing.T) {
	const src = `package sample
 import ("runtime"; "sync"; "unsafe";"path/filepath")
 type Pair struct{ X,Y float64 }
 type Array [2]float64
 func (p *Pair) array() Array {return *(*Array)(unsafe.Pointer(p))}
 func from(a Array) Pair {return *(*Pair)(unsafe.Pointer(&a))}
 func copyPair(p *Pair) Pair {return *p}
 func sum(p Pair) float64{return p.X+p.Y}
 func change(a Array) Array {a[0]++;return a}
 func Check()bool{
   p:=Pair{3,4}
   a:=p.array()
   after:=change(a)
   q:=copyPair(&p)
   p.X=99
   runtime.GC()
   if a[0]!=3 || after[0]!=4 || sum(from(a))!=7||sum(q)!=7 {return false}
   var m sync.Map
   m.Store(uint64(10),p)
   if !m.CompareAndSwap(uint64(10),p,q){return false}
   m.Range(func(k,v any) bool {m.Store("second",7);m.Delete(k);return true})
   if _,ok:=m.Load(uint64(10));ok {return false}
   if v,ok:=m.Load("second");!ok||v.(int)!=7{return false}
   m.Clear()
   if v,ok:=m.LoadOrStore(42,nil);ok||v!=nil{return false}
   if v,ok:=m.LoadAndDelete(42);!ok||v!=nil{return false}
   m.Store(42,p)
   if !m.CompareAndDelete(42,p){return false}
   c:=make(chan struct{},1)
   for i:=0;i<32;i++ {select{case <-c:return false;default:}}
   c<-struct{}{}
   select {case _,ok:=<-c:if !ok{return false};default:return false}
   close(c)
   select {case _,ok:=<-c:if ok{return false};default:return false}
   return filepath.Clean("/a/b.c")=="/a/b.c" && filepath.Clean("a/../b/./c/")=="b/c" && filepath.Clean("//") == "/" && filepath.Clean("")=="."
 }
 func Fault()(ok bool) {defer func(){ok=recover()!=nil}();return sum(copyPair(nil))==0}
 func captures(n int32)(func()int32,func()int32){
    p:=new(int32)
    *p=n
    read:=func() int32{return *p+n}
    runtime.Gosched()
    if n>0 {*p++}
    return read,func()int32{runtime.GC();return *p-n}
 }
 func Captures()bool{
    a,b:=captures(3)
    x:=int32(3)
    read:=func()int32{return x}
    write:=func(){x++}
    write()
    return read()==4 && b()==1 && a()==7
 }
 func IDs()bool{
    id:=runtime.GoroutineID()
    c:=make(chan uint64)
    go func(){a:=runtime.GoroutineID();runtime.Gosched();if a!=runtime.GoroutineID(){a=0}; c<-a}()
    other:=<-c
    return other!=0 && other!=id && id!=0 && runtime.GoroutineID()==id
 }`
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits = bits
		code, err := e.Compile("check.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Check", "Fault", "IDs", "Captures"} {
			got, err := e.Call(t.Context(), code, name)
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("int%d %s = %v, %v", bits, name, got, err)
			}
		}
	}
}

func TestSharedScalarKeys(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
import "runtime"
func ID()uint64{return runtime.GoroutineID()}
func Box(n uint64)any{return n}
func Pick(m map[any]int,k uint64)int{return m[k]}
`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := New().CompileGuest(files(`package main
 import("host";"runtime")
 func Check()bool {
  if host.ID()!=runtime.GoroutineID(){return false}
  m:=map[any]int{}
  for i:=0;i<350;i++ {m[host.Box(uint64(i)<<32)]=i+1}
  runtime.GC()
  for i:=0;i<350;i++ {k:=uint64(i)<<32;if m[k]!=i+1||host.Pick(m,k)!=i+1{return false}}
  return true
 }`), host)
	if err != nil {
		t.Fatal(err)
	}
	checkCall(t, loadGuest(t, openHost(t, host), guest), "Check", 1)
}
