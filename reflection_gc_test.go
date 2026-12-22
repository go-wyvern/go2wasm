package go2wasm_test

import "testing"

func TestReflectConstructedTypesSurviveFunctionLookup(t *testing.T) {
	m := gcModule(t, `package probe

import (
	"reflect"
	"runtime"
)

type Token struct{ Number int32 }

func seed() {
	reflect.PointerTo(reflect.TypeOf(Token{}))
	for i := 1; i <= 64; i++ {
		reflect.ArrayOf(i, reflect.TypeOf(Token{}))
	}
	// Look up a static signature after constructing heap types.
	reflect.TypeOf((func(func(uint64)))(nil)).In(0)
}

var objects [][]byte

func Check() bool {
	seed()
	runtime.GC()
	for i := 0; i < 128; i++ {
		data := make([]byte, 160)
		for j := range data {
			data[j] = byte(i + 1)
		}
		objects = append(objects, data)
	}
	runtime.GC()
	elem := reflect.TypeOf(Token{})
	ptr := reflect.PointerTo(elem)
	if ptr.Kind() != reflect.Pointer || ptr.Elem() != elem {
		return false
	}
	for i := 1; i <= 64; i++ {
		a := reflect.ArrayOf(i, elem)
		if a.Len() != i || a.Elem() != elem {
			return false
		}
	}
	return true
}
`)
	gcCheck(t, m, "Check", 1)
}
