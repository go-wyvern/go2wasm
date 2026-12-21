package go2wasm

import "testing"

// A shared package's long-lived workers should be started by the host before
// guests use them. A later guest call to sync.Once must see the same service,
// and detaching a caller must preserve the host worker's pending receive.
func TestLinkHostServiceSurvivesGuestUnload(t *testing.T) {
	for _, tc := range []struct {
		name string
		bits int
	}{{"wasm32", 32}, {"int64-pointer32", 64}} {
		t.Run(tc.name, func(t *testing.T) {
			e := New()
			e.IntBits = tc.bits
			e.Packages = map[string]map[string][]byte{"example.org/service": files(`package service
import "sync"
var once sync.Once
var requests chan func()
var starts, total int32
func Initialize() {
    once.Do(func(){
        starts++
        requests=make(chan func(),1)
        go func(){for f:=range requests{f()}}()
    })
}

func Submit(f func()){Initialize();requests<-f}
func Add(n int32){total+=n}
func Starts()int32{return starts}
func Total()int32{return total}
`)}
			host, err := e.CompileHostPackages(files(`package main
import "example.org/service"
func Setup(){service.Initialize()}
func Starts()int32{return service.Starts()}
func Total()int32{return service.Total()}
func Submit(n int32){service.Submit(func(){service.Add(n)})}
`), "example.org/service")
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import "example.org/service"
func Submit(n int32){service.Submit(func(){service.Add(n)})}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			if _, err := h.Call(t.Context(), "Setup"); err != nil {
				t.Fatal(err)
			}
			for i := uint64(1); i <= 2; i++ {
				g := loadGuest(t, h, guest)
				if _, err := g.Call(t.Context(), "Submit", i); err != nil {
					t.Fatal(err)
				}
				if err := h.Dispatch(t.Context(), 0, 0); err != nil {
					t.Fatal(err)
				}
				checkCall(t, h, "Total", i*(i+1)/2)
				checkCall(t, h, "Starts", 1)
				if err := g.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.Call(t.Context(), "Submit", 10); err != nil {
				t.Fatal(err)
			}
			if err := h.Dispatch(t.Context(), 0, 0); err != nil {
				t.Fatal(err)
			}
			checkCall(t, h, "Total", 13)
			checkCall(t, h, "Starts", 1)
		})
	}
}

func TestLinkCrossQueueChannelCycle(t *testing.T) {
	for _, tc := range []struct {
		name string
		bits int
	}{{"wasm32", 32}, {"int64-pointer32", 64}} {
		t.Run(tc.name, func(t *testing.T) {
			e := New()
			e.IntBits = tc.bits
			host, err := e.CompileHost(files(`package host
var request=make(chan int32)
var toHost=make(chan int32)
var toGuest=make(chan int32)
var reply=make(chan int32)
func Setup(){go func(){for n:=range toHost{toGuest<-n+1}}()}
func Request()<-chan int32{return request}
func Send(n int32){toHost<-n}
func Receive()int32{return <-toGuest}
func Reply(n int32){reply<-n}
func RoundTrip(n int32)int32{request<-n;return <-reply}
func Waiting()bool{select{case request<-0:return true;default:return false}}
`))
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import "host"
func Setup(){go func(){for n:=range host.Request(){host.Send(n+1);host.Reply(host.Receive()+1)}}()}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			if _, err := h.Call(t.Context(), "Setup"); err != nil {
				t.Fatal(err)
			}
			for turn := 0; turn < 2; turn++ {
				g := loadGuest(t, h, guest)
				if _, err := g.Call(t.Context(), "Setup"); err != nil {
					t.Fatal(err)
				}
				// Only the host is entered. Its synchronous request must pump
				// both owners, including the Host -> Guest -> Host reply cycle.
				checkCall(t, h, "RoundTrip", 42, 39)
				if err := g.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				// The suspended guest receive must have been unlinked. An old
				// channel cannot wake it after its function table was detached.
				checkCall(t, h, "Waiting", 0)
			}
		})
	}
}
