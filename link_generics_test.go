package go2wasm

import (
	"strings"
	"testing"
)

func TestLinkHostGenericInstances(t *testing.T) {
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			const path = "example.org/generic"
			builder := New()
			builder.IntBits = bits
			builder.Packages = map[string]map[string][]byte{path: files(`package generic
func Echo[T any](v T) T { return v }
func Add[T ~int32 | ~int64](a, b T) T { return a+b }
type Box[T any] struct { Value T }
func (b Box[T]) Read() T { return b.Value }
func (b *Box[T]) Set(v T) { b.Value = v }
func Prepared() int32 { return Echo[int32](1) + Add[int32](2, 3) + (Box[int32]{4}).Read() }
`)}
			host, err := builder.CompileHostPackages(files(`package main
import "example.org/generic"
func main() { _ = generic.Prepared() }
`), path)
			if err != nil {
				t.Fatal(err)
			}
			e := New()
			guest, err := e.CompileGuest(files(`package main
import ("example.org/generic"; "reflect")
func Run() int32 {
	identity := generic.Echo[int32]
	box := generic.Box[int32]{Value: 22}
	read := box.Read
	return generic.Add(identity(20), read())
}
func Interface() int32 {
	box := &generic.Box[int32]{Value: 41}
	box.Set(42)
	var value interface{Read() int32} = box
	return value.Read()
}
func Expression() int32 {
	fn := (*generic.Box[int32]).Read
	return fn(&generic.Box[int32]{Value:42})
}
func NilExpression() (ok bool) {
	defer func(){ok=recover()!=nil}()
	fn := (*generic.Box[int32]).Read
	fn(nil)
	return false
}
func Reflected() int32 {
	return int32(reflect.ValueOf(&generic.Box[int32]{Value:42}).MethodByName("Read").Call(nil)[0].Int())
}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			g := loadGuest(t, openHost(t, host), guest)
			for _, name := range []string{"Run", "Interface", "Expression", "Reflected"} {
				checkCall(t, g, name, 42)
			}
			checkCall(t, g, "NilExpression", 1)
			_, err = e.CompileGuest(files(`package main
import "example.org/generic"
func Run() int64 { return generic.Echo[int64](42) }
`), host)
			if err == nil || !strings.Contains(err.Error(), "host does not provide generic specialization") {
				t.Fatalf("missing specialization = %v", err)
			}
			_, err = e.CompileGuest(files(`package main
import "example.org/generic"
type Local int32
func Run() Local { return generic.Echo[Local](42) }
`), host)
			if err == nil || !strings.Contains(err.Error(), "guest-owned type arguments") {
				t.Fatalf("guest specialization = %v", err)
			}
		})
	}
}
