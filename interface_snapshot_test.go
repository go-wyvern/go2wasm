package go2wasm_test

import "testing"

func TestInterfaceSnapshotsSurviveMutation(t *testing.T) {
	m := gcModule(t, `package snapshots
import ("reflect";"runtime")
type item struct {v any}
func wrap(v any) item { return item{v} }
func (i item) read()any {return i.v}
func Probe() bool {
	list:=[]any{nil,42,"old",new(int),reflect.ValueOf(int64(-5)).Interface()}
	if wrap(list[0]).read()!=nil {return false}
	a,b,c,d:=list[1],list[2],list[3],list[4]
	*c.(*int)=17
	for i:=range list {list[i]=i}
	runtime.GC()
	return a==42 && b=="old" && *c.(*int)==17 && d==int64(-5)
}
`)
	gcCheck(t, m, "Probe", 1)
}

func TestWrapperAssertionAndIndexedSliceResume(t *testing.T) {
	m := gcModule(t, `package main
import "runtime"
type entry struct{ value any }
func pack(v any) entry { return entry{v} }
func (v entry) get() any { return v.value }
func extract(v any) any {
	if e,ok:=v.(entry);ok {return e.get()}
	return v
}
type values struct{ items []any }
func pair(v any) (any,bool) { return extract(v), v!=nil }
func sum(src *values, wait chan bool) int {
	n:=0
	for i, v:=range src.items {
		x, ok:=pair(v)
		if !ok{return -1}
		// Both the ranged slice and the extracted interface must
		// remain live after changing the source and parking the task.
		if i==0 {src.items=nil; <-wait}
		runtime.GC()
		n+=*x.(*int)
	}
	return n
}
func Check() bool {
	var v any
	if e,ok:=v.(entry);ok || e.get()!=nil {return false}
	if e,ok:=any("a").(entry);ok || e.get()!=nil {return false}
	if extract(pack(nil))!=nil || extract(pack(pack(3)))!=pack(3) {return false}
	var p *int
	if extract(pack(p))==nil || extract(pack(p)).(*int)!=nil{return false}
	src:=new(values)
	for i:=1;i<=4;i++ {a:=new(int);*a=i;src.items=append(src.items,pack(a))}
	c:=make(chan bool)
	go func(){runtime.GC(); c<-true}()
	return sum(src,c)==10 && src.items==nil
}`)
	gcCheck(t, m, "Check", 1)
}

func TestIndexedStringAndSliceFaults(t *testing.T) {
	m := gcModule(t, `package main
func failed(s string,i uint64)(ok bool) {
	defer func(){ok=recover()!=nil}()
	_ = s[i]
	return false
}
func bad(a []int,i int64)(ok bool) {
	defer func(){ok=recover()!=nil}()
	a[i]=1
	return false
}
func Check() bool {
	x := "ab"
	s:=x[1:1]
	a:=[]int{10,20}
	return s=="" && x!="x" && "ab"==x && s!="ab" && x[1]=='b' && a[1]==20 &&
	failed(s,0) && failed(x,1<<32) && bad(a,-1) && bad(a,1<<32) && bad(nil,0) && a[0]==10
}`)
	gcCheck(t, m, "Check", 1)
}
