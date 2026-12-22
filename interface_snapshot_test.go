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
