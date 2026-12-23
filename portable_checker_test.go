package go2wasm_test

import (
	"testing"

	"github.com/go-wyvern/go2wasm"
)

// Run the portable checker inside Wasm. In particular, the cached checks
// must not hide a new field or method on a different concrete receiver.
func TestPortableCheckerCallsAndPromotion(t *testing.T) {
	engine := go2wasm.New()
	mod, err := engine.Compile("check.go", []byte(`package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

type imports struct{ pkg *types.Package }

func (i imports) Import(string) (*types.Package, error) { return i.pkg, nil }

func main() {
	fs := token.NewFileSet()
	methods, impl := "", "package base; type S struct{};"
	for i := 0; i < 18; i++ {
		m := "M" + strconv.Itoa(i) + "()"
		methods += m + ";"
		impl += "func(*S) " + m + "{};"
	}
	file, err := parser.ParseFile(fs, "base.go", impl, 0)
	if err != nil {
		panic(err)
	}
	conf := types.Config{}
	base, err := conf.Check("base", fs, []*ast.File{file}, nil)
	if err != nil {
		panic(err)
	}
	conf.Importer = imports{base}
	decl := "package p; import \"base\"; type I interface{" + methods + "Own()};" +
		"type A struct{base.S}; func(*A)Own(){};type B struct{base.S; X int};func(*B)Own(){};" +
		"type C struct{base.S; M2 int};func(*C)Own(){};type D struct{base.S};func(*D)Own(int){};" +
		"type E struct{base.S};func(*E)Own(){};func(*E)M3(int){};" +
		"type F struct{base.S; Other};type Other struct{};func(Other)M2(){};func(*F)Own(){};" +
		"type G struct{base.S};func(G)Own(){};type H struct{*base.S};func(H)Own(){};" +
		"func accept(I){};func number(int){};func identity[T any](v T)T{return v};" +
		"func apply(f func(int)int,x int)int{return f(x)};func pair()(int,int){return 1,2};func many(...int){};" +
		"func test(){accept(&A{});accept(&B{});"
	test := func(expr, want string) {
		f, err := parser.ParseFile(fs, "p.go", decl+expr+"}", 0)
		if err != nil {
			panic(err)
		}
		_, err = conf.Check("p", fs, []*ast.File{f}, nil)
		if want == "" {
			if err != nil {
				panic(err)
			}
			return
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			panic(expr)
		}
	}
	test("accept(H{});number(apply(identity,42));many(pair());many([]int{1}...);many();number(identity[int](1))", "")
	test("var a A; a.M1(); a.M1(); p:=&a; p.M1(); p.M1()", "")
    test("var a A; a.M1(); A{}.M1()", "pointer method")
    test("s:=make([]int,1); s=append(s,2); number(cap(s)); number(len(s)); copy(s,s); clear(s); _=new(int); _=min(1,2); _=max(1,2); m:=map[int]int{}; delete(m,0); c:=make(chan int); close(c); _=real(complex(1,2))", "")
    test("number(len(1))", "invalid argument")
    test("accept(&C{})", "field")
	test("accept(&D{})", "wrong type for method Own")
	test("accept(&E{})", "wrong type for method M3")
	test("accept(&F{})", "ambiguous selector")
	test("accept(G{})", "pointer receiver")
	test("var _ uint8 = 255;var _ float32 = 1.1; var _ any = 123;var _ int = (1+2); many(1,2,3)", "")
	test("var _ uint8 = 256", "overflows")
	test("var _ uint8 = 1 << 9", "overflows")
	test("var n uint; var _ float64 = 1 << n", "must be integer")
	test("many(1,true)", "argument to many")
	test("many(pair()...)", "cannot use ... with")
	test("number(identity)", "cannot infer")
	test("number(true)", "argument to number")
	test("number()", "not enough arguments")
	test("number(1.5)", "argument to number")
	test("number(1,2)", "too many arguments")
}
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Call(t.Context(), mod, "main"); err != nil {
		t.Fatal(err)
	}
}
