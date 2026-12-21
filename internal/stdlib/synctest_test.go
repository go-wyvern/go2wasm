package stdlib_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm"
)

func TestSynctestClockAndWait(t *testing.T) {
	const source = `package probe
import("testing";"testing/synctest";"time")
func Check()int32{
    ok:=testing.RunTests(nil,[]testing.InternalTest{{Name:"bubble",F:func(t *testing.T){
        cleaned:=false
        synctest.Test(t,func(bt *testing.T){
            start:=time.Now()
            want:=time.Date(2000,1,1,0,0,0,0,time.UTC)
            if !start.Equal(want){bt.Errorf("initial clock: %v",start)}
            done:=false
            go func(){done=true}()
            synctest.Wait()
            if !done||!time.Now().Equal(start){bt.Error("Wait did not settle goroutines without advancing time")}
            expired:=false
            time.AfterFunc(0,func(){expired=true})
            synctest.Wait()
            if !expired||!time.Now().Equal(start){bt.Error("Wait did not settle an already expired timer")}
            c:=make(chan time.Time,1)
            go func(){time.Sleep(time.Second);c<-time.Now()}()
            synctest.Wait()
            if !time.Now().Equal(start){bt.Error("Wait advanced a future deadline")}
            time.Sleep(2*time.Second)
            synctest.Wait()
            if time.Since(start)!=2*time.Second||(<-c).Sub(start)!=time.Second {bt.Error("bubble deadline order")}
            ctx:=bt.Context()
            bt.Cleanup(func(){
                if ctx.Err()==nil{bt.Error("test context not canceled before cleanup")}
                if !time.Now().Equal(start.Add(2*time.Second)){bt.Error("cleanup escaped bubble clock")}
                cleaned=true
            })
        })
        if !cleaned{t.Error("cleanup did not run before Test returned")}
        synctest.Test(t,func(bt *testing.T){
            if time.Now().Year()!=2000{bt.Error("bubble clock leaked across tests")}
        })
    }}})
    if ok{return 1};return 0
}
`
	runSynctestCheck(t, source)
}

func TestSynctestDurableSynchronization(t *testing.T) {
	const source = `package probe
import("runtime";"sync";"testing";"testing/synctest";"time")
func Check()int32{
    ok:=testing.RunTests(nil,[]testing.InternalTest{{Name:"synchronization",F:func(t *testing.T){
        synctest.Test(t,func(bt *testing.T){
            start:=time.Now()
            wg:=new(sync.WaitGroup)
            n:=0
            wg.Go(func(){time.Sleep(time.Second);n++})
            wg.Wait()
            if n!=1||time.Since(start)!=time.Second{bt.Error("WaitGroup was not durable")}
            var mu sync.Mutex
            cond:=sync.NewCond(&mu)
            ready:=false
            go func(){time.Sleep(time.Second);mu.Lock();ready=true;cond.Signal();mu.Unlock()}()
            mu.Lock()
            for !ready{cond.Wait()}
            mu.Unlock()
            if time.Since(start)!=2*time.Second{bt.Error("Cond.Wait was not durable")}
        })
        for mode:=0;mode<3;mode++{
            var mu sync.Mutex
            var rw sync.RWMutex
            var outer sync.Locker=&mu
            var inner sync.Locker=&mu
            if mode==1{outer=&rw;inner=rw.RLocker()}
            if mode==2{outer=rw.RLocker();inner=&rw}
            outer.Lock()
            release:=make(chan struct{})
            released:=make(chan struct{})
            go func(){<-release;outer.Unlock();close(released)}()
            synctest.Test(t,func(bt *testing.T){
                start:=time.Now()
                locked:=false
                go func(){inner.Lock();locked=true;inner.Unlock()}()
                runtime.Gosched()
                timer:=time.AfterFunc(time.Hour,func(){bt.Error("timer advanced across a mutex wait")})
                close(release)
                synctest.Wait()
                if !locked||!time.Now().Equal(start){bt.Error("mutex treated as durable")}
                timer.Stop()
            })
            <-released
        }
    }}})
    if ok{return 1};return 0
}
`
	runSynctestCheck(t, source)
}

func TestSynctestIsolationAndRestrictions(t *testing.T) {
	const source = `package probe
import("testing";"testing/synctest";"time")
func panics(f func())(yes bool){defer func(){yes=recover()!=nil}();f();return}
func Check()int32{
    ok:=testing.RunTests(nil,[]testing.InternalTest{{Name:"isolation",F:func(t *testing.T){
        var channel chan int
        var timer *time.Timer
        var ticker *time.Ticker
        childDone:=false
        callback:=false
        synctest.Test(t,func(bt *testing.T){
            channel=make(chan int,1)
            channel<-7
            timer=time.NewTimer(time.Hour)
            ticker=time.NewTicker(time.Hour)
            time.AfterFunc(time.Hour,func(){callback=true})
            go func(){childDone=true}()
            if !panics(func(){bt.Run("forbidden",func(*testing.T){})}){bt.Error("Run allowed in bubble")}
            if !panics(func(){bt.Parallel()}){bt.Error("Parallel allowed in bubble")}
            if !panics(func(){bt.Deadline()}){bt.Error("Deadline allowed in bubble")}
        })
        if !childDone||callback{t.Error("Test did not wait for child goroutines or advanced after root exit")}
        if !panics(func(){select{case <-channel:default:}}){t.Error("outside receive accepted")}
        if !panics(func(){channel<-9}){t.Error("outside send accepted")}
        if !panics(func(){close(channel)}){t.Error("outside close accepted")}
        if !panics(func(){timer.Stop()}){t.Error("outside Timer.Stop accepted")}
        if !panics(func(){timer.Reset(time.Second)}){t.Error("outside Timer.Reset accepted")}
        if !panics(func(){ticker.Stop()}){t.Error("outside Ticker.Stop accepted")}
        if !panics(func(){synctest.Wait()}){t.Error("outside Wait accepted")}
        synctest.Test(t,func(bt *testing.T){
            if !panics(func(){select{case <-channel:default:}}){bt.Error("other bubble channel accepted")}
            if !panics(func(){synctest.Test(bt,func(*testing.T){})}){bt.Error("nested bubble accepted")}
        })
    }}})
    if ok{return 1};return 0
}
`
	runSynctestCheck(t, source)
}

func TestSynctestConcurrentBubbles(t *testing.T) {
	const source = `package probe
import("runtime";"testing";"testing/synctest";"time")
func Check()int32{
    ok:=testing.RunTests(nil,[]testing.InternalTest{{Name:"concurrent",F:func(t *testing.T){
        done:=make(chan struct{},2)
        for n:=1;n<=2;n++{go func(n int){
            synctest.Test(t,func(bt *testing.T){
                start:=time.Now()
                time.Sleep(time.Duration(n)*time.Second)
                if time.Now().Year()!=2000||time.Since(start)!=time.Duration(n)*time.Second{bt.Error("concurrent clocks interfered")}
            })
            done<-struct{}{}
        }(n)}
        <-done;<-done
        blocked:=make(chan struct{})
        synctest.Test(t,func(bt *testing.T){
            finished:=make(chan struct{})
            go func(){<-blocked}()
            go func(){synctest.Wait();close(finished)}()
            runtime.Gosched()
            rejected:=false
            func(){defer func(){rejected=recover()!=nil}();synctest.Wait()}()
            if !rejected{bt.Error("concurrent Wait accepted")}
            close(blocked)
            <-finished
        })
    }}})
    if ok{return 1};return 0
}
`
	runSynctestCheck(t, source)
}

func TestSynctestFinalizersOutsideBubble(t *testing.T) {
	const source = `package probe
import("runtime";"testing";"testing/synctest")
type object struct{data [128]byte}
func finalizer(done chan bool){p:=new(object);runtime.SetFinalizer(p,func(*object){done<-runtime.CurrentBubble()==0})}
func cleanup(done chan bool){p:=new(object);runtime.AddCleanup(p,func(done chan bool){done<-runtime.CurrentBubble()==0},done)}
func Check()int32{
    ok:=testing.RunTests(nil,[]testing.InternalTest{{Name:"lifetime",F:func(t *testing.T){
        done:=make(chan bool,1)
        synctest.Test(t,func(bt *testing.T){
            finalizer(done)
            runtime.GC()
            if !<-done{bt.Error("finalizer ran inside bubble")}
            cleanup(done)
            runtime.GC()
            if !<-done{bt.Error("cleanup ran inside bubble")}
        })
    }}})
    if ok{return 1};return 0
}
`
	runSynctestCheck(t, source)
}

func TestSynctestFailureAndGoexit(t *testing.T) {
	const source = `package probe
import("testing";"testing/synctest")
func Check()int32{
    after:=false
    ok:=testing.RunTests(nil,[]testing.InternalTest{{Name:"child_failure",F:func(t *testing.T){
        synctest.Test(t,func(bt *testing.T){go func(){bt.Error("failure after callback returned")}()})
        after=true
    }}})
    if ok||after{return 0}
    cleaned:=false
    ok=testing.RunTests(nil,[]testing.InternalTest{{Name:"goexit",F:func(t *testing.T){
        synctest.Test(t,func(bt *testing.T){bt.Cleanup(func(){cleaned=true});bt.FailNow()})
        after=true
    }}})
    if ok||after||!cleaned{return 0}
    return 1
}
`
	runSynctestCheck(t, source)
}

func TestSynctestRejectsDeadlocksAndMixedWaitGroups(t *testing.T) {
	for name, body := range map[string]string{
		"root_exited":  `synctest.Test(t,func(*testing.T){c:=make(chan struct{});go func(){<-c}()})`,
		"blocked_root": `synctest.Test(t,func(*testing.T){select{}})`,
		"outside_add":  `wg:=new(sync.WaitGroup);wg.Add(1);synctest.Test(t,func(*testing.T){wg.Add(1)})`,
		"inside_add":   `wg:=new(sync.WaitGroup);synctest.Test(t,func(*testing.T){wg.Add(1)});wg.Done()`,
	} {
		t.Run(name, func(t *testing.T) {
			source := `package probe
import("sync";"testing";"testing/synctest")
var _ sync.WaitGroup
func Check()int32{
 testing.RunTests(nil,[]testing.InternalTest{{Name:"negative",F:func(t *testing.T){` + body + `}}})
 return 1
}`
			for _, bits := range []int{32, 64} {
				t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
					e := go2wasm.New()
					e.IntBits = bits
					module, err := e.Compile("probe.go", []byte(source))
					if err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					if _, err := e.Call(ctx, module, "Check"); err == nil || ctx.Err() != nil {
						t.Fatalf("expected immediate rejection, got %v (context %v)", err, ctx.Err())
					}
				})
			}
		})
	}
}

func TestSynctestWallClockUsesBubbleTime(t *testing.T) {
	const source = `package probe
import("testing";"testing/synctest";"time")
func Check()int32{
 ok:=testing.RunTests(nil,[]testing.InternalTest{{Name:"wall",F:func(t *testing.T){
  synctest.Test(t,func(bt *testing.T){
   start:=time.Now();time.Sleep(time.Second)
   if start.Year()!=2000||time.Since(start)!=time.Second{bt.Error("wall clock escaped into bubble")}
  })
 }}})
 if ok{return 1};return 0
}`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := go2wasm.New()
			e.IntBits, e.WallClock = bits, true
			module, err := e.Compile("probe.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			result, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(result) != 1 || result[0] != 1 {
				t.Fatalf("bubble wall clock: %v %v", result, err)
			}
		})
	}
}

func runSynctestCheck(t *testing.T, source string) {
	t.Helper()
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := go2wasm.New()
			e.IntBits = bits
			var output bytes.Buffer
			e.Output = &output
			module, err := e.Compile("probe.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			result, err := e.Call(ctx, module, "Check")
			if err != nil || len(result) != 1 || result[0] != 1 {
				t.Fatalf("synctest: %v %v\n%s", result, err, &output)
			}
		})
	}
}
