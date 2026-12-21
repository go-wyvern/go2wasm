package go2wasm

import "testing"

func TestTemporaryRootsAcrossSafePoints(t *testing.T) {
	const source = `package probe
import ("runtime";"unsafe")
type node struct { next *node; items [2]*node; value int }
func makeNode(v int) *node { return &node{value:v} }
func immediate(p *node) int {
	p.next.value += p.items[1].value
	return p.next.value
}
func retained() int {
	p:=makeNode(3)
	p.next=makeNode(17)
	q:=p.next
	p=nil
	runtime.GC()
	return q.value
}
func fromAddress(address uintptr) int {
	runtime.GC()
	for i:=0;i<8;i++ { p:=makeNode(i);runtime.KeepAlive(p) }
	return (*node)(unsafe.Pointer(address)).value
}
func addressRoot() int { return fromAddress(uintptr(unsafe.Pointer(makeNode(91)))) }
func snapshot() int {
	p:=makeNode(2)
	p.next=makeNode(29)
	copy:=*p
	p=nil
	runtime.GC()
	return copy.next.value
}
func acrossBlocks(flag bool) int {
	p:=makeNode(37)
	q:=p
	if flag { runtime.GC();q=makeNode(q.value+4) }
	runtime.GC()
	return q.value
}
func acrossSuspend() int {
	p:=makeNode(43)
	done:=make(chan bool)
	go func(){runtime.GC();done<-true}()
	<-done
	return p.value
}
func Check() bool {
	p:=&node{next:makeNode(5)}
	p.items[1]=makeNode(7)
	return immediate(p)==12 && retained()==17 && addressRoot()==91 && snapshot()==29 && acrossBlocks(true)==41 && acrossBlocks(false)==37 && acrossSuspend()==43
}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			module, err := e.Compile("roots.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("standalone=%v,%v", got, err)
			}
			e.Packages = map[string]map[string][]byte{"example.org/shared": files(`package shared
import "runtime"
type Node struct { value int }
func New(n int) *Node {return &Node{value:n}}
func Read(p *Node,n int) bool {runtime.GC();return p.value==n}
func Invoke(f func() bool) bool {runtime.GC();return f()}
`)}
			host, err := e.CompileHostPackages(files("package host\nimport _ \"example.org/shared\""), "example.org/shared")
			if err != nil {
				t.Fatal(err)
			}
			guestSource := files(source)
			guestSource["shared.go"] = []byte(`package probe
import "example.org/shared"
func CheckHostRoots() bool {
	p:=makeNode(59)
	return shared.Read(shared.New(61),61) && shared.Invoke(func()bool{return p.value==59})
}
`)
			guest, err := New().CompileGuest(guestSource, host)
			if err != nil {
				t.Fatal(err)
			}
			instance := loadGuest(t, openHost(t, host), guest)
			checkCall(t, instance, "Check", 1)
			checkCall(t, instance, "CheckHostRoots", 1)
		})
	}
}
