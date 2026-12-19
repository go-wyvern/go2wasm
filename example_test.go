package go2wasm_test

import (
	"context"
	"fmt"

	"github.com/go-wyvern/go2wasm"
)

func ExampleEngine_Compile() {
	e := go2wasm.New()
	m, err := e.Compile("calc.go", []byte(`package calc
func Add(x, y int32) int32 { return x+y }`))
	if err != nil {
		panic(err)
	}
	got, err := e.Call(context.Background(), m, "Add", 20, 22)
	if err != nil {
		panic(err)
	}
	fmt.Println(got[0])
	// Output: 42
}
