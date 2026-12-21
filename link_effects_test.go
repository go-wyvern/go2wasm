package go2wasm

import (
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/linker"
)

func TestLinkSharedPackageSuspensionEffects(t *testing.T) {
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits = bits
		e.Packages = map[string]map[string][]byte{
			"example.org/first": files(`package first; func Value()int32{return 1}`),
			"example.org/second": files(`package second
import "github.com/go-wyvern/go2wasm/event"
func Wait()int32{event.Wait(6);return 42}
func Echo(n int32)int32{return n}
`),
		}
		host, err := e.CompileHostPackages(files(`package main
import (_ "example.org/first"; _ "example.org/second")
func main(){}
`), "example.org/first", "example.org/second")
		if err != nil {
			t.Fatal(err)
		}
		c, err := linker.Read(host, linker.Host)
		if err != nil {
			t.Fatal(err)
		}
		var wait, echo bool
		for name, mayWait := range c.Suspends {
			if strings.HasSuffix(name, "example.org/second.Wait") {
				wait = mayWait
			}
			if strings.HasSuffix(name, "example.org/second.Echo") {
				echo = !mayWait
			}
		}
		if !wait || !echo {
			t.Fatal("host must distinguish blocking and nonblocking package calls")
		}
		guest, err := New().CompileGuest(files(`package main
import("example.org/second";"github.com/go-wyvern/go2wasm/event")
var value int32
func Setup(){event.Once(1,func(){value=second.Wait()+second.Echo(1)})}
func Value()int32{return value}
`), host)
		if err != nil {
			t.Fatal(err)
		}
		g := loadGuest(t, openHost(t, host), guest)
		if _, err := g.Call(t.Context(), "Setup"); err != nil {
			t.Fatal(err)
		}
		if err := g.Dispatch(t.Context(), 1, 0); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "Value", 0)
		if err := g.Dispatch(t.Context(), 6, 0); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "Value", 43)
	}
}
