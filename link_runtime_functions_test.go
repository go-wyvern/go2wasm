package go2wasm

import (
	"testing"

	"github.com/go-wyvern/go2wasm/internal/linker"
)

func TestSharedRuntimePanicFunctions(t *testing.T) {
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			builder := New()
			builder.IntBits = bits
			builder.Packages = map[string]map[string][]byte{"example.org/service": files(`package service
import ("reflect";"runtime")
var saved runtime.Error
func Capture(fn func()) (ok bool) {
	defer func(){
		err,yes:=recover().(runtime.Error)
		if yes { saved=err;ok=reflect.TypeOf(err).PkgPath()=="runtime" }
	}()
	fn()
	return false
}
func Saved() bool {
	runtime.GC()
	return saved!=nil && saved.Error()=="runtime error: index out of range [1] with length 0"
}
`)}
			host, err := builder.CompileHostPackages(files(`package main
import "example.org/service"
func main(){}
func Saved() bool {return service.Saved()}
`), "example.org/service")
			if err != nil {
				t.Fatal(err)
			}
			contract, err := linker.Read(host, linker.Host)
			if err != nil {
				t.Fatal(err)
			}
			if len(contract.RuntimeFunctions) != 6 {
				t.Fatalf("runtime functions=%v", contract.RuntimeFunctions)
			}
			guest, err := New().CompileGuest(files(`package main
import ("example.org/service";"runtime")
func fault() {var data []byte;_ = data[1]}
func Run() bool {return service.Capture(fault)}
func Trace() (ok bool) {
	defer func(){
		_,file,line,yes:=runtime.Caller(2)
		ok=yes && file=="guest-panic.go" && line==41 && recover()=="trace"
	}()
//line guest-panic.go:41
	panic("trace")
}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			g := loadGuest(t, h, guest)
			checkCall(t, g, "Run", 1)
			checkCall(t, g, "Trace", 1)
			if err := g.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			checkCall(t, h, "Saved", 1)
		})
	}
}
