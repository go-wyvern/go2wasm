package go2wasm

import "testing"

func TestDeferredScalarArguments(t *testing.T) {
	const source = `package probe
type state struct { offset int }
func deferred(s *state) (got int) {
	defer func(n int){got=n}(s.offset-1)
	s.offset=99
	return
}
func suspended(s *state) (got int) {
	ready:=make(chan bool,1)
	ready<-true
	defer func(n int){<-ready;got=n}(s.offset*3+1)
	s.offset=111
	return
}
func Check() bool {return deferred(&state{offset:9})==8 && suspended(&state{offset:7})==22}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			module, err := e.Compile("defer.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("Check=%v,%v", got, err)
			}
		})
	}
}

func TestScannerTokenStream(t *testing.T) {
	const source = `package probe
import ("go/scanner";"go/token")
func Check() bool {
	text:=[]byte("package main\n/* block */ var π = 3\n")
	fset:=token.NewFileSet()
	file:=fset.AddFile("scanner.go",-1,len(text))
	var s scanner.Scanner
	errors:=0
	s.Init(file,text,func(token.Position,string){errors++},scanner.ScanComments)
	want:=[]token.Token{token.PACKAGE,token.IDENT,token.SEMICOLON,token.COMMENT,token.VAR,token.IDENT,token.ASSIGN,token.INT,token.SEMICOLON,token.EOF}
	for i,t:=range want {
		pos,tok,lit:=s.Scan()
		if tok!=t {return false}
		if i==5 && (lit!="π" || fset.Position(pos).Line!=2) {return false}
	}
	return errors==0
}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			module, err := e.Compile("scan.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("Check=%v,%v", got, err)
			}
		})
	}
}
