package go2wasm_test

import (
	"testing"

	memrt "github.com/go-wyvern/go2wasm/internal/runtime"
)

func TestBorrowedHeaders(t *testing.T) {
	m := gcModule(t, `package test

type buffer struct { data []int; elem any }
func reset(b *buffer) { b.data = b.data[:0] }
func resetAddr(p *[]int) { *p = (*p)[:0] }
func selectValue(b *buffer) int {
    switch x:=b.elem.(type){
    case string: return len(x)
    case int: return x
    }
    return -1
}
func replace(b *buffer) { b.elem = "replacement" }
func Check() bool {
    b:=buffer{[]int{1,2,3},7}
    initial:=b.data
    reset(&b)
    if len(b.data)!=0 || cap(b.data)!=3 || len(initial)!=3 {return false}
    b.data=append(b.data,8)
    if initial[0]!=8 {return false}
    resetAddr(&b.data)
    if len(b.data)!=0 || cap(b.data)!=3 {return false}
    b.data=nil
    reset(&b)
    if b.data!=nil || selectValue(&b)!=7 {return false}
    before:=b.elem
    replace(&b)
    return before.(int)==7 && selectValue(&b)==11
}
func Panic() (ok bool) {
    defer func(){ok=recover()!=nil}()
    reset(nil)
    return false
}`)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "Panic", 1)
}

func TestScalarStructLocals(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"
type point struct { x int8; y float64; n int64 }
type ref struct { data []int }
func wrap(s []int) ref { return ref{s} }
func addr(p *point) *int8 { return &p.x }
func run(i int) int64 {
    var p point
    if i%2==0 {p.x=int8(i)}
    p.y=float64(i)+0.5
    p.n=int64(i)<<36
    return p.n+int64(p.x)+int64(p.y)
}
func Check() bool {
    a:=wrap(nil)
    if a.data!=nil {return false}
    v:=[]int{1,2}
    r:=wrap(v)
    v=v[:1]
    var p point
    *addr(&p)=7
    if len(r.data)!=2 || p.x!=7{return false}
    var before,after runtime.MemStats
    runtime.ReadMemStats(&before)
    for i:=0;i<256;i++{
        var q point
        if i&1==0 { q.x=int8(i) }
        if run(i)!=int64(i)<<36+int64(q.x)+int64(i) || i&1!=0 && q.x!=0 {return false}
    }
    runtime.ReadMemStats(&after)
    return after.Mallocs==before.Mallocs
}`)
	gcCheck(t, m, "Check", 1)
}

func TestStructSnapshots(t *testing.T) {
	m := gcModule(t, `package example
import "runtime"
type box struct { data any }
type pair struct { a, b int32 }
func wrap(v any) box { return box{v} }
func (b box) read() any { return b.data }
func (b box) write(v int32) box { b.data=v; return b }
func addr(b box) *any { return &b.data }
func initPair(i int32) pair { return pair{i,i+1} }
func snapshots(p *pair) pair {
    old := *p
    p.b = 7
    return old
}
func Check() bool {
    v:=int32(42)
    b:=wrap(&v)
    p:=addr(b)
    *p=nil
    next:=b.write(9)
    a:=initPair(2)
    first:=snapshots(&a)
    runtime.GC()
    return *b.read().(*int32)==42 && next.read().(int32)==9 && *p==nil &&
            wrap(nil).read()==nil && a.b==7 && first.a==2 && first.b==3
}`)
	gcCheck(t, m, "Check", 1)
}

func TestNonEscapingHeaders(t *testing.T) {
	m := gcModule(t, `package example
import "runtime"
type cell struct{ value any }
func (c cell) Value() any {return c.value}
func (c cell) Escape() *any {return &c.value}
type buffer struct{ s []int }
func position(v int) int { return v-1 }
func index(v int) int {return position(v)}
func reset(b *buffer) int { b.s=[]int{99}; return 0 }
func alias(b *buffer) int { return reset(b) }
func recursive(n int,b *buffer) int { if n>0 {return recursive(n-1,b)}; return reset(b) }
func NoCopies() bool {
    c:=cell{42}
    b:=buffer{[]int{44}}
    var before,after runtime.MemStats
    runtime.ReadMemStats(&before)
    for i:=0;i<128;i++ {
        if c.Value().(int)!=42 || b.s[index(1)]!=44 {return false}
    }
    runtime.ReadMemStats(&after)
    return after.Mallocs-before.Mallocs<16
}
func Check() bool {
    n:=42
    c:=cell{&n}
    old:=c.Value()
    *c.Escape()=nil
    if c.Value()==nil {return false}
    c.value=nil
    runtime.GC()
    if *old.(*int)!=42 {return false}
    b:=buffer{make([]int,1,4)}
    b.s[0]=7
    b.s=append(b.s,index(10))
    if b.s[index(1)]!=7 || b.s[index(2)]!=9 {return false}
    saved:=b.s
    if b.s[alias(&b)]!=7 || b.s[0]!=99 {return false}
    b.s=saved
    b.s=append(b.s,alias(&b))
    if len(b.s)!=3 || b.s[0]!=7 || b.s[1]!=9 || b.s[2]!=0 {return false}
    if b.s[recursive(3,&b)]!=7 || b.s[0]!=99 {return false}
    return true
}`)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "NoCopies", 1)
}

func TestPrivateCellsAndConfinedArguments(t *testing.T) {
	m := gcModule(t, `package example
import "runtime"

type pair struct { x, y int }
func add(p *int, n int){ *p += n }
func change(p *pair) { add(&p.y, p.x+1) }
func update(x, y *int) int { *x = 41; *y++; return *x }
func NoAlloc() bool {
    var stats runtime.MemStats
    runtime.ReadMemStats(&stats)
    before:=stats.Mallocs
    for i:=0;i<256;i++ {
        p:=pair{x:i}
        change(&p)
        if p.y!=i+1 {return false}
        var a [2]int
        add(&a[1], i)
        if a[0]!=0 || a[1]!=i {return false}
        if update(&a[0], &a[0])!=42 {return false}
    }
    runtime.ReadMemStats(&stats)
    return stats.Mallocs==before
}
func save(p *pair) *int { return &p.y }
func leaked(n int) *int { p:=pair{y:n}; return save(&p) }
func sub(a []byte) []byte {return a[1:]}
func retained(n byte) []byte {var a [4]byte;a[1]=n;return sub(a[:])}
var saved *int
func put(a *int) { saved=a }
func capture() { i:=21; put(&i) }
func escape() bool {
    a:=leaked(11); b:=leaked(17); c:=retained(5); d:=retained(12)
    capture()
    runtime.GC()
    return *a==11 && *b==17 && *saved==21 && c[0]==5 && d[0]==12
}
func pause(ch chan int) { <-ch; runtime.GC() }
func delayed(ch chan int, p *int) (out *int) {
    defer pause(ch)
    return p
}
func Check() bool {
    ch:=make(chan int)
    go func(){runtime.GC();ch<-1}()
    n:=42
    return *delayed(ch,&n)==42 && escape()
}
`)
	gcCheck(t, m, "NoAlloc", 1)
	gcCheck(t, m, "Check", 1)
}

func TestRawAddressCellsDoNotPinObjects(t *testing.T) {
	m := gcModule(t, `package example
import ("runtime";"unsafe")
type address uintptr
func ref() address {
    b:=new([200000]byte)
    return address(uintptr(unsafe.Pointer(&b[0])))
}
func verify(q *address) bool {return *q!=0}
var hold []byte
func Check() bool {
    var cell struct { list [1]address }
    cell.list[0]=ref()
    for i:=0;i<70;i++ {hold=make([]byte,40000)}
    var m runtime.MemStats
    runtime.ReadMemStats(&m)
    return verify(&cell.list[0]) && m.NumGC>0 && m.HeapAlloc<200000
}`)
	gcCheck(t, m, "Check", 1)
}

func TestNonEscapingSliceArguments(t *testing.T) {
	m := gcModule(t, `package example
import "runtime"

func sum(nums ...int) int {
    total:=0
    for _,n:=range nums{total+=n}
    return total
}
func forward(nums ...int) int {return sum(nums...)}
func read(args ...any) int {return args[0].(int) + args[1].(int)}
func NoAlloc() bool {
    var stats runtime.MemStats
    runtime.ReadMemStats(&stats)
    before:=stats.Mallocs
    for i:=0;i<256;i++ {
        if forward(i,i+1,i+2)!=3*i+3 || sum([]int{1,2,3}...)!=6 || read(20,22)!=42 {return false}
    }
    runtime.ReadMemStats(&stats)
    return stats.Mallocs==before
}
// The three variadic calls share one 20-byte temporary per frame.
// Reserving roots for the stack addresses would add 24 bytes per frame.
func nested(n int) int {
    if n == 0 {return 0}
    return sum(1,2)+nested(n-1)+sum(3,4)+sum(5,6)
}
func Deep() int { return nested(128) }
func checkPtrs(s ...*int) *int {
    runtime.GC()
    if sum(1,2,3)!=6 || *s[1]!=12 {return nil}
    return s[0]
}
func newInt(n int)*int{return &n}
func slice(s ...int) []int {return s}
func retain(s ...int) []int {return slice(s...)}
func addr(s ...int) *int {return &s[1]}
func recursive(n int,s ...int) []int {if n>0{return recursive(n-1,s...)};return s}
func wait(ch chan int, args ...*int) int {
    <-ch
    runtime.GC()
    return *args[1]
}
func Suspended() bool {
    ch:=make(chan int)
    go func(){runtime.GC();ch<-1}()
    return wait(ch,newInt(4),newInt(8))==8
}
func Check() bool {
    p:=checkPtrs(newInt(9),newInt(12))
    a:=retain(1,2)
    b:=addr(3,4)
    c:=recursive(2,5,6)
    runtime.GC()
    return sum(8,9)==17 && *p==9 && a[0]==1 && *b==4 && c[1]==6
}
`)
	gcCheck(t, m, "NoAlloc", 1)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "Suspended", 1)
	if !m.Memory().WriteUint32Le(memrt.ShadowLimit, 4096) {
		t.Fatal("cannot constrain shadow stack")
	}
	for range 3 {
		gcCheck(t, m, "Deep", 128*21)
	}
}

func TestSingleAppend(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"

type pair struct { a, b *int }
var list []int
var edits int
func destination() []int {return list}
func replace() int {
    edits++
    list=[]int{12}
    runtime.GC()
    return 7
}
func Check() bool {
    list=make([]int,1,2)
    list[0]=5
    saved:=list[:2]
    list=append(destination(),replace())
    if edits!=1 || len(list)!=2 || list[0]!=5 || list[1]!=7 || saved[1]!=7{return false}
    list=append(list[:1],list[1])
    if list[1]!=7{return false}
    var p []pair
    var boxed []any
    for i:=0;i<1024;i++{
        a:=new(int)
        *a=i
        p=append(p,pair{a,a})
        boxed=append(boxed,a)
    }
    runtime.GC()
    for i,x:=range p {
        if *x.a!=i || x.a!=x.b || x.a!=boxed[i].(*int){return false}
    }
    return true
}
`)
	gcCheck(t, m, "Check", 1)
}

func TestAppendTemporaries(t *testing.T) {
	m := gcModule(t, `package test
 import "runtime"
 type buffer []byte
 func(b *buffer) put(x int) { *b=append(*b,byte(x),byte(x+1)) }
 func mutate(b *buffer) byte { *b=buffer{99};runtime.GC();return 7 }
 func Check() bool {
    var b buffer
    for i:=0;i<100;i++ { b.put(i) }
    for i:=0;i<100;i++ { if b[2*i]!=byte(i)||b[2*i+1]!=byte(i+1){return false} }
    saved:=b
    b=append(b,mutate(&b))
    if len(b)!=201||b[0]!=0||b[200]!=7||len(saved)!=200 {return false}
    b=append(b[:1],b[:3]...)
    if len(b)!=4||b[1]!=0||b[2]!=1||b[3]!=1 {return false}
    var refs []any
    for i:=0;i<30;i++ {v:=i;refs=append(refs,&v)}
    runtime.GC()
    for i,v:=range refs {if *v.(*int)!=i{return false}}
    return true
 }`)
	gcCheck(t, m, "Check", 1)
}

func TestBorrowedByteConversions(t *testing.T) {
	m := gcModule(t, `package main
import ("runtime"; "bytes")
func sum(s string) int {
    total:=0
    for _,v:=range []byte(s) { total+=int(v) }
    return total
}
func Check() bool {
    b:=[]byte("Go")
    c:=[]byte("Go")
    table:=map[string]int{"Go": 7}
    var m runtime.MemStats
    runtime.ReadMemStats(&m)
    before:=m.Mallocs
    for i:=0;i<20;i++ {
        if !bytes.Equal(b,c) || string(b)!="Go" || table[string(b)]!=7 ||
           sum("Go")!=182 || len(string(b))!=2 || []byte("Go")[0]!='G' {return false}
        runtime.KeepAlive(b)
        runtime.KeepAlive(float64(i))
    }
    runtime.ReadMemStats(&m)
    return before==m.Mallocs
}
func mutate(b []byte)string{b[0]='X';return "Go"}
func Snapshots() bool {
    b:=[]byte("Go")
    m:=map[string]int{}
    m[string(b)]=1
    saved:=string(b)+""
    if string(b)!=mutate(b) || m["Go"]!=1 || saved!="Go" {return false}
    runtime.GC()
    s:=string(b)
    c:=[]byte(s)
    c[0]='Y'
    empty:=[]byte("")
    return s=="Xo" && cap(c)>=2 && c[0]=='Y' && empty!=nil && string([]byte(nil))==""
}`)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "Snapshots", 1)
}

func TestByteViewLifetimes(t *testing.T) {
	m := gcModule(t, `package probe

import "runtime"

func prefix(a, b []byte) bool {
	return len(a) >= len(b) && string(a[:len(b)]) == string(b)
}

func first(b []byte) byte { return b[0] }
func forward(b []byte) byte { return first(b) }
func capacity(b []byte) int { return cap(b) }
func mutate(b []byte) { b[0] = '!' }

var held []byte

func keep(b []byte) { held = b }
func save(s string) string {
	runtime.GC()
	return s
}

func Check() bool {
	s := "alpha"
	data := []byte(s)
	if !prefix(data, []byte("al")) || prefix(data, []byte("zz")) ||
		forward([]byte(s)) != 'a' || capacity([]byte(s)) < len(s) {
		return false
	}
	mutate([]byte(s))
	keep([]byte(s))
	held[0] = '?'
	saved := save(string(data[1:3]))
	data[1] = '!'
	runtime.GC()
	return s[0] == 'a' && held[0] == '?' && saved == "lp" &&
		string(data[2:]) == "pha" && string(data[:1]) != "z"
}
`)
	gcCheck(t, m, "Check", 1)
}

func TestLocalInterfaces(t *testing.T) {
	m := gcModule(t, `package local
import "runtime"
type number int64
func take(v any) bool { return v.(string)=="constant" }
func NoAlloc() bool {
    var stats runtime.MemStats
    runtime.ReadMemStats(&stats)
    n:=stats.Mallocs
    for i:=0;i<200;i++ {
        a:=any(number(i))
        v,ok:=a.(number)
        zero,bad:=a.(int64)
        if !ok || bad || zero!=0 || int(v)!=i || a==nil || !take("constant") || any(float64(i)).(float64)!=float64(i) { return false }
    }
    runtime.ReadMemStats(&stats)
    return n==stats.Mallocs
}
func box() any {
    p:=new(int)
    *p=42
    return *p
}
func Check() bool {
    var p *int
    var a any=p
    if nil==a || !(a!=nil) || a.(*int)!=nil { return false }
    data:=[]int{1,2}
    b:=any(data)
    data[1]=9
    data=nil
    runtime.GC()
    v,ok:=b.([2]int)
    return !ok && v==[2]int{} && b.([]int)[1]==9 && box().(int)==42
}
func Panic() (ok bool) {
    defer func(){ok=recover()!=nil}()
    _=any(number(42)).(int64)
    return false
}`)
	gcCheck(t, m, "NoAlloc", 1)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "Panic", 1)
}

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

func TestNumericInterfaceBoxes(t *testing.T) {
	m := gcModule(t, `package main
import ("runtime";"math";_ "reflect")
type index int
func boxInt(v int) any {return v}
func boxFloat(v float64) any {return v}
func boxIndex(v index) any {return v}
func Check() bool {
    var m runtime.MemStats
    runtime.ReadMemStats(&m)
    n:=m.Mallocs
    for i:=0;i<128;i++{
        if boxInt(i%16).(int)!=i%16 || boxFloat(float64(i%16)).(float64)!=float64(i%16) {return false}
    }
    runtime.ReadMemStats(&m)
    if m.Mallocs!=n{return false}
    x:=boxIndex(3)
    if _,ok:=x.(int);ok || x.(index)!=3{return false}
    for _,v:=range []float64{math.Copysign(0,-1),math.NaN(),math.Inf(1),math.Inf(-1),0.5,-1,16,1e100}{
        if math.Float64bits(boxFloat(v).(float64))!=math.Float64bits(v){return false}
    }
    return boxInt(-1).(int)==-1 && boxInt(16).(int)==16
}`)
	gcCheck(t, m, "Check", 1)
}

func TestClosureStorage(t *testing.T) {
	m := gcModule(t, `package captures
import "runtime"
func makeRead(p *int, n int) func()int {
    return func()int {runtime.GC();return *p+n}
}
func makeWrite(n int) func()int {
    return func()int {n++;return n}
}
func makeAddress(n int)func()*int {
    return func()*int{return &n}
}
func registrations(p *int) {
    for i:=0;i<4;i++{
        n:=i+2
        defer func(j int){runtime.GC();*p=*p*10+j+n}(i)
    }
    runtime.GC()
}
func caught(n int)(result int) {
    defer func(){
        runtime.GC()
        if recover()!=nil {result=n}
    }()
    panic(42)
}
func Check() bool {
    value:=new(int)
    *value=1234
    read:=makeRead(value,33)
    write:=makeWrite(10)
    addr:=makeAddress(41)
    p:=addr()
    *p=42
    var total int
    registrations(&total)
    runtime.GC()
    return read()==1267 && write()==11 && write()==12 && *addr()==42 && addr()==p && total==8642 && caught(-1)==-1
}`)
	gcCheck(t, m, "Check", 1)
}

func TestPhiRootsAcrossSuspension(t *testing.T) {
	m := gcModule(t, `package main
import "runtime"
type box struct{ n int }
func pick(flag bool) *box {
    var value *box
    if flag { value = &box{11} } else { value = &box{22} }
    runtime.GC()
    return value
}
func Check() bool {
    ch := make(chan bool)
    go func(){
        a,b:=pick(true),pick(false)
        for i:=0;i<7;i++ {
            a,b=b,a
            runtime.GC()
            runtime.Gosched()
        }
        ch<-a.n==22 && b.n==11
    }()
    return <-ch
}`)
	gcCheck(t, m, "Check", 1)
}
