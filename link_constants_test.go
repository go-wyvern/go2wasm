package go2wasm

import "testing"

func TestLinkHostConstants(t *testing.T) {
	const hostSource = `package host
type mode int32
const Start mode = 40
const Offset = 2
const Fraction = 1.0 / 3
const Complex = 1.0/3 + 2i/7
const Rune = '世'
const Label = "hello\x00世界"
const Enabled = true
func Value(m mode) int32 {return int32(m)}
`
	e := New()
	host, err := e.CompileHost(files(hostSource))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "host"
func Result() int32 {return host.Value(host.Start) + host.Offset}
func Check() bool {
    var value any = host.Rune
    _, ok := value.(rune)
    return ok && host.Enabled && host.Fraction == 1.0/3 && host.Complex == 1.0/3+2i/7 && host.Label == "hello\x00世界"
}`), host)
	if err != nil {
		t.Fatal(err)
	}
	g := loadGuest(t, openHost(t, host), guest)
	checkCall(t, g, "Result", 42)
	checkCall(t, g, "Check", 1)
}
