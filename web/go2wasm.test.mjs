// Run with node web/go2wasm.test.mjs <dist-directory> and playwright-core.
// Set CHROME_PATH to use a locally installed Chrome.
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { readFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium } from 'playwright-core'

const dist = process.argv[2]
if (!dist) throw Error('Expected the directory containing go2wasm.js')

// Serve the real distribution on loopback. Record requests at the server so
// the cold-path check covers nested worker fetches and importScripts, too.
const requests = []
let saved, savedJS, holdCompiler
const server = createServer(async (req, res) => {
  const path = new URL(req.url, 'http://localhost').pathname
  requests.push(path)
  res.setHeader('Cache-Control', 'no-store')
  if (path === '/') {
    res.setHeader('Content-Type', 'text/html')
    return res.end('<!doctype html><title>Browser SDK test</title>')
  }
  if (path === '/index.html' || path === '/play.css' || path === '/mark.svg') {
    const type = {'/index.html':'text/html', '/play.css':'text/css', '/mark.svg':'image/svg+xml'}
    res.setHeader('Content-Type', type[path])
    return res.end(await readFile(join(dist, path)))
  }
  const binary = path === '/saved.wasm' ? saved : path === '/bridge.wasm' ? savedJS : undefined
  if (binary) {
    res.setHeader('Content-Type', 'application/wasm')
    return res.end(binary)
  }
  if (path === '/compiler.wasm.gz' && holdCompiler) {
    holdCompiler() // Keep this request pending until the test aborts the worker.
    return
  }
  if (/^\/[\w.-]+\.(js|gz)$/.test(path)) {
    try {
      const data = await readFile(join(dist, path))
      res.setHeader('Content-Type', path.endsWith('.js') ? 'text/javascript' : 'application/gzip')
      return res.end(data)
    } catch {}
  }
  res.writeHead(404).end()
})

// Worker shutdown notifications from Chrome arrive asynchronously.
async function workers(page, count = 0) {
  for (let i = 0; i < 250 && page.workers().length !== count; i++) await delay(20)
  assert.deepEqual(page.workers().map(w => new URL(w.url()).pathname),
    Array(count).fill('/runtime.worker.js'))
}

const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH })
const deadline = setTimeout(() => browser.close(), 90_000)
try {
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const url = `http://127.0.0.1:${server.address().port}/`
  const page = await browser.newPage()
  await page.goto(url)
  await page.evaluate(async () => {
    window.sdk = await import('./go2wasm.js')
    window.project = {
      files: { 'main.go': `package main
import "example.org/rules"
func Score(n int32) int32 { return rules.Bonus(n) }
func Spin() { for {} }` },
      packages: { 'example.org/rules': { 'rule.go': 'package rules; func Bonus(n int32) int32 { return n*2 }' } },
      entry: 'Score', args: [7],
    }
  })

  const pending = new Promise(resolve => { holdCompiler = resolve })
  await page.evaluate(() => {
    window.controller = new AbortController()
    window.attempt = sdk.run({ ...project, signal: controller.signal }).then(() => 'ran', e => e.name)
  })
  await Promise.race([pending, page.evaluate(() => attempt).then(status => { throw Error(status) })])
  holdCompiler = null
  assert.equal(await page.evaluate(() => { controller.abort(); return attempt }), 'AbortError')
  await workers(page)
  await assert.rejects(page.evaluate(() => sdk.run({ files: { 'bad.go': 'package main; func' } })), /bad\.go/)
  await workers(page)

  // Compile, edit a dependency and rebuild. The compiler must be gone by
  // the time each runtime is ready. Retain the first binary across stop.
  for (const factor of [2, 3]) {
    const result = await page.evaluate(async n => {
      const rules = project.packages['example.org/rules']
      rules['rule.go'] = rules['rule.go'].replace('n*2', 'n*' + n)
      window.session = await sdk.run(project)
      return { result: session.result, bytes: Array.from(session.wasm) }
    }, factor)
    assert.equal(result.result, 7 * factor)
    await workers(page, 1)
    if (factor === 2) saved = Uint8Array.from(result.bytes)
    await page.evaluate(() => session.stop())
    await workers(page)
  }

  const walk = await page.evaluate(async source => {
    const session = await sdk.run({ files: { 'walk.go': source }, entry: 'Walk', args: [2] })
    const result = { value: session.result, bytes: Array.from(session.wasm) }
    session.stop()
    return result
  }, await readFile(join(dist, 'walk.go.txt'), 'utf8'))
  assert.equal(walk.value, 40)
  assert.deepEqual(WebAssembly.Module.imports(new WebAssembly.Module(Uint8Array.from(walk.bytes))), [])
  await workers(page)

  // A recovered panic must leave the instance usable for normal returns
  // and later panics. Check both orders across a cold reload.
  const unwind = await page.evaluate(async source => {
    const session = await sdk.run({ files: { 'unwind.go': source }, entry: 'Timeout', args: [0] })
    const values = [session.result, await session.call('Timeout', 2), await session.call('Timeout', 61)]
    session.stop()
    return { values, bytes: Array.from(session.wasm) }
  }, await readFile(join(dist, 'unwind.go.txt'), 'utf8'))
  assert.deepEqual(unwind.values, [5000, 2000, 5000])
  assert.deepEqual(WebAssembly.Module.imports(new WebAssembly.Module(Uint8Array.from(unwind.bytes))), [])
  await workers(page)

  const stdlib = await page.evaluate(async source => {
    const output = []
    const session = await sdk.run({ files: { 'main.go': source }, entry: 'Score', args: [7],
      onOutput: s => output.push(s) })
    const values = [session.result, await session.call('Score', 0)]
    session.stop()
    return { values, output, bytes: Array.from(session.wasm) }
  }, await readFile(join(dist, 'stdlib.go.txt'), 'utf8'))
  assert.deepEqual(stdlib.values, [6, 4])
  assert.deepEqual(stdlib.output, ['samples [2 5 7 9]\nmean 5.75\n', 'samples [0 2 5 9]\nmean 4.00\n'])
  assert.deepEqual(WebAssembly.Module.imports(new WebAssembly.Module(Uint8Array.from(stdlib.bytes))), [])
  await workers(page)

  // The compiler Worker and the execution Worker use the same type graph.
  // No host imports are needed for the virtual disk or cooperative timers.
  assert.deepEqual(await page.evaluate(async () => {
    let output = ''
    const session = await sdk.run({ files: { 'main.go': `package main
import ("encoding/json"; "fmt"; "os"; "reflect"; "runtime"; "time")
type Row struct { N int }
func main() {
    now := time.Now()
    if now.Year() < 2020 { panic("missing clock seed") }
    var r Row
    reflect.ValueOf(&r).Elem().Field(0).SetInt(7)
    data,err:=json.Marshal(r)
    if err!=nil{panic(err)}
    if err:=os.WriteFile("/tmp/test", data, 0600);err!=nil{panic(err)}
    runtime.GC()
    b,err:=os.ReadFile("/tmp/test")
    if err!=nil{panic(err)}
    var decoded struct { N json.RawMessage }
    if err=json.Unmarshal(b, &decoded);err!=nil{panic(err)}
    time.Sleep(time.Second)
    fmt.Printf("%+v %s %v", r, decoded.N, time.Since(now))
}` }, onOutput: s => { output += s } })
    const imports = WebAssembly.Module.imports(new WebAssembly.Module(session.wasm))
    session.stop()
    return [output, imports]
  }), ['{N:7} 7 1s', []])
  await workers(page)

  // A deferred cancel must unblock reflect.Select even though Goexit
  // terminates the sending task. Repeat in a fresh execution Worker.
  const cancellation = await page.evaluate(async () => {
    let output = ''
    const session = await sdk.run({ files: { 'worker.go': `package main

import (
	"context"
	"log"
	"reflect"
	"runtime"
	"runtime/debug"
)

func main() {
	log.SetFlags(0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer cancel()
		runtime.Goexit()
	}()
	_, _, ok := reflect.Select([]reflect.SelectCase{
		{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ctx.Done())},
	})
	if ok || ctx.Err() != context.Canceled || len(debug.Stack()) == 0 {
		panic("unexpected exit")
	}
	log.Print("worker stopped")
}` },
      onOutput: s => { output += s } })
    session.stop()
    return { output, bytes: Array.from(session.wasm) }
  })
  assert.equal(cancellation.output, 'worker stopped\n')
  assert.deepEqual(WebAssembly.Module.imports(new WebAssembly.Module(Uint8Array.from(cancellation.bytes))), [])
  await workers(page)

  // A standalone module can read Web Crypto during initialization and
  // after memory growth, without opting into arbitrary JavaScript access.
  assert.deepEqual(await page.evaluate(async () => {
    const session = await sdk.run({ entry: 'Check', files: { 'random.go': `package random
import ("bytes"; "crypto/rand")
var token = rand.Text()
func Check() bool {
    b:=make([]byte,65536+32)
    n,err:=rand.Read(b)
    return len(token)>=26 && token!=rand.Text() && err==nil && n==len(b) &&
        !bytes.Equal(b[65536:],make([]byte,32))
}` } })
    const imports = WebAssembly.Module.imports(new WebAssembly.Module(session.wasm))
    session.stop()
    const saved = await sdk.run({ entry: 'Check', wasm: session.wasm })
    saved.stop()
    return [session.result, saved.result, imports]
  }), [1, 1, [{ module: 'go2wasm.random', name: 'fill', kind: 'function' }]])
  await workers(page)

  // Linked hosts can request Web Crypto without access to syscall/js.
  assert.deepEqual(await page.evaluate(async () => {
    const host = await sdk.compile({ mode: 'host', files: { 'host.go': `package host
import "crypto/rand"
var token = rand.Text()
func Check() bool {
    b:=make([]byte,65536+32)
    n,err:=rand.Read(b)
    return n==len(b) && err==nil && len(token)>=26 && token!=rand.Text()
}` } })
    const session = await sdk.run({ host, entry: 'Check', files: { 'guest.go': `package main
import "host"
func Check() bool { return host.Check() }` } })
    session.stop()
    const { instantiateHost } = await import('./javascript.js')
    const parent = await instantiateHost(host)
    return [session.result, parent.exports.Check()]
  }), [1, 1])
  await workers(page)

  // Use the real Worker JavaScript engine during package initialization,
  // then call a Go function with a receiver and UTF-8 arguments.
  const javascript = await page.evaluate(async () => {
    const session = await sdk.run({
      javascript: true, entry: 'RoundTrip', args: [3],
      files: { 'bridge.go': `package main

import (
    "os"
    "runtime"
    "syscall/js"
)

var apply = js.Global().Get("Function").New("cb", "x", "return cb.call({n:6}, x, '水') + 1")

func RoundTrip(x int) int {
    result := make(chan int, 1)
    cb := js.FuncOf(func(this js.Value, args []js.Value) any {
        runtime.GC()
        if len(args) != 2 || args[1].String() != "水" { panic("invalid callback arguments") }
        n := this.Get("n").Int() * args[0].Int()
        result <- n
        return n
    })
    defer cb.Release()
    if x == 3 { return apply.Invoke(cb.Value, x).Int() + <-result }
    return apply.Invoke(cb, x).Int() + <-result
}

// Exceed the handle table capacity with short-lived distinct values.
// The callback and retained object must still work after slot reuse.
func Churn() int {
    obj := js.Global().Get("Object").New()
    obj.Set("n", 17)
    obj.Set("水", "abc")
    obj.Set("flag", true)
    if !obj.Get("flag").Bool() || obj.Get("水").String() != "abc" { panic("invalid values") }
    check := js.Global().Get("Function").New("o", "x", "y", "z", "w", "return o.n+x+y+z+w")
    for i := 0; i < 20; i++ {
        if check.Invoke(obj, int32(i), float64(i), float32(i), i).Int() != 17+4*i { panic("invalid scalars") }
        runtime.GC()
    }
    for i := 0; i < (1<<20)+32; i++ {
        if js.ValueOf(i).Int() != i { panic("stale handle") }
        if i%8192 == 0 { runtime.GC() }
    }
    return obj.Get("n").Int()
}

func Exit() {
    cb := js.FuncOf(func(js.Value, []js.Value) any { os.Exit(7); return nil })
    js.Global().Get("Function").New("cb", "try { cb() } catch {}").Invoke(cb)
}` }
    })
    const values = [session.result, await session.call('Churn'), await session.call('RoundTrip', 4)]
    session.stop()
    return { values, bytes: Array.from(session.wasm) }
  })
  assert.deepEqual(javascript.values, [37, 17, 49])
  savedJS = Uint8Array.from(javascript.bytes)
  await workers(page)

  // os.Exit flushes the console and terminates the worker, even for exit(0).
  assert.deepEqual(await page.evaluate(async () => {
    const wasm = await sdk.compile({ files: { 'stop.go': `package main
import "os"
func Stop(code int) {
    defer println("bad")
    os.Stdout.WriteString("out")
    os.Stderr.WriteString("err")
    os.Exit(code)
}` } })
    const results = []
    for (const code of [0, 7]) {
      let output = ''
      try {
        await sdk.run({ wasm, entry: 'Stop', args: [code], onOutput: s => { output += s } })
        results.push([0, output])
      } catch (err) {
        results.push([err.exitCode, output])
      }
    }
    return results
  }), [[0, 'outerr'], [7, 'outerr']])
  await workers(page)

  // Run multiple jobs without dispatching any external events. Channel
  // wakeups must be driven by the scheduler inside the compiled module.
  const channels = await page.evaluate(async source => {
    const session = await sdk.run({ files: { 'channels.go': source }, entry: 'Pipeline', args: [4] })
    const values = [session.result, await session.call('Pipeline', 5), await session.call('Pipeline', 1)]
    session.stop()
    return { values, bytes: Array.from(session.wasm) }
  }, await readFile(join(dist, 'channels.go.txt'), 'utf8'))
  assert.deepEqual(channels.values, [30, 55, 1])
  assert.deepEqual(WebAssembly.Module.imports(new WebAssembly.Module(Uint8Array.from(channels.bytes))), [])
  await workers(page)

  const pair = await page.evaluate(async () => {
    const host = await sdk.compile({ mode: 'host', hostPath: 'example.org/host',
      files: { 'host.go': `package host
import "runtime"
func Receive(c <-chan int32) int32 {
    n:=<-c
    print("host")
    runtime.GC()
    return n
}
func Add(m map[string]int32, key string) int32 {
    m[key]++
    runtime.GC()
    return m[key]
}` } })
    const session = await sdk.run({ host, files: { 'guest.go': `package main
import ("example.org/host"; "github.com/go-wyvern/go2wasm/event")
var count int32
func RoundTrip(n int32) int32 {
    q:=make(chan int32)
    go func(){ q<-n+1 }()
    print("[")
    n=host.Receive(q)
    print("]")
    return n
}
func main() {
    event.Once(8,func() {
        scores:=make(map[string]int32)
        for _,r:=range "水水" {
            count=host.Add(scores,string(r))
            if count==1 && event.Wait(9)!=-1.5 { return }
        }
    })
}
func Count() int32 { return count }` } })
    const guest = Array.from(session.wasm)
    session.stop()
    return { guest, host: Array.from(host) }
  })
  await workers(page)
  const compilePair = wallClock => page.evaluate(async wallClock => {
    const host = await sdk.compile({ mode: 'host', wallClock, files: { 'host.go': `package host
import ("runtime"; "syscall/js"; "crypto/rand"; "time"; "github.com/go-wyvern/go2wasm/event")
var boot = time.Now()
func Started() int64 { return boot.Unix() }
func Deadline() bool {
    start := time.Now()
    for i:=0; i<100000; i++ {
        if time.Since(start) >= time.Millisecond { return true }
    }
    return false
}
func Advance() bool {
    start := time.Now()
    time.Sleep(time.Hour)
    return time.Since(start) >= time.Hour
}
var token = rand.Text()
var total = js.Global().Get("Number").Invoke("40").Int()
var callback = js.FuncOf(func(this js.Value, args []js.Value) any {
    total += args[0].Int()
    return total
})
func init() {
    if len(token)<26 || token==rand.Text() {panic("missing random service")}
    js.Global().Set("onSample", callback)
    event.Once(5, func() {
        event.Wait(6)
        js.Global().Call("dispatchOther", 7, 100)
        total += int(event.Wait(8))
    })
    event.Once(5, func() { total += int(event.Wait(6)) })
}
func Step(v int32) int32 { runtime.GC(); return int32(callback.Invoke(v).Int()) }
func Release() { callback.Release() }` } })
    const wasm = await sdk.compile({ host, files: { 'guest.go': `package main
import ("host"; "github.com/go-wyvern/go2wasm/event")
func init() { event.Once(5, func() { host.Step(int32(event.Wait(7))) }) }
func Step(v int32) int32 { return host.Step(v) }
func Deadline() bool { return host.Deadline() }
func main() {}` } })
    return { host: Array.from(host), wasm: Array.from(wasm) }
  }, wallClock)
  const jsPair = await compilePair(false)
  const timedPair = await compilePair(true)
  await workers(page)
  assert.ok(requests.includes('/compiler.wasm.gz'))
  if (process.argv.includes('--self-host')) assert.ok(!requests.includes('/wasm_exec.js'))
  console.log('Compiled, edited and linked Go sources in', browser.version())
  await page.close()

  // No cache and no compiler resources from the preceding browser context.
  requests.length = 0
  const cold = await browser.newPage()
  await cold.goto(url)
  assert.deepEqual(await cold.evaluate(async ({ host, guest }) => {
    window.sdk = await import('./go2wasm.js')
    let output = ''
    const session = await sdk.run({ host: new Uint8Array(host), wasm: new Uint8Array(guest),
      onOutput: s => { output += s } })
    const counts = [await session.call('RoundTrip', 41)]
    for (const id of [8, 10, 9, 9]) {
      await session.dispatch(id, -1.5)
      counts.push(await session.call('Count'))
    }
    session.stop()
    return { counts, output }
  }, pair), { counts: [42, 1, 1, 2, 2], output: '[host]' })
  await workers(cold)

  assert.equal(await cold.evaluate(async bytes => {
    const session = await sdk.run({ wasm: Uint8Array.from(bytes), entry: 'Walk', args: [3] })
    session.stop()
    return session.result
  }, walk.bytes), 90)
  await workers(cold)
  console.log('Walk(2) = 40 from source, Walk(3) = 90 from saved Wasm')

  assert.deepEqual(await cold.evaluate(async bytes => {
    const session = await sdk.run({ wasm: Uint8Array.from(bytes), entry: 'Timeout', args: [60] })
    const values = [session.result, await session.call('Timeout', -1), await session.call('Timeout', 1)]
    session.stop()
    return values
  }, unwind.bytes), [60000, 5000, 1000])
  await workers(cold)
  console.log('Timeout recovered across calls from source and saved Wasm')

  assert.deepEqual(await cold.evaluate(async bytes => {
    const session = await sdk.run({ wasm: Uint8Array.from(bytes), entry: 'Pipeline', args: [10] })
    const values = [session.result, await session.call('Pipeline', 4)]
    session.stop()
    return values
  }, channels.bytes), [385, 30])
  await workers(cold)
  console.log('Pipeline ran from source and saved Wasm without external events')

  assert.equal(await cold.evaluate(async bytes => {
    let output = ''
    const session = await sdk.run({ wasm: Uint8Array.from(bytes), onOutput: s => { output += s } })
    session.stop()
    return output
  }, stdlib.bytes), stdlib.output[0])
  await workers(cold)
  console.log('Checked standard library output and saved Wasm')

  assert.equal(await cold.evaluate(async bytes => {
    let output = ''
    const session = await sdk.run({ wasm: Uint8Array.from(bytes), onOutput: s => { output += s } })
    session.stop()
    return output
  }, cancellation.bytes), cancellation.output)
  await workers(cold)
  console.log('Checked Goexit, context, reflect.Select, debug.Stack and log')

  await assert.rejects(cold.evaluate(bytes => sdk.run({
    wasm: Uint8Array.from(bytes), entry: 'RoundTrip', args: [5]
  }), javascript.bytes), /javascript: true/)
  await workers(cold)
  assert.ok(!requests.includes('/javascript.js'))
  assert.deepEqual(await cold.evaluate(async () => {
    const session = await sdk.run({
      wasm: 'bridge.wasm?v=1', javascript: true, entry: 'RoundTrip', args: [5]
    })
    // Even a JS catch block cannot resume an exited Wasm instance.
    const status = await session.call('Exit').then(() => null, err => err.exitCode)
    session.stop()
    return [session.result, status]
  }), [61, 7])
  assert.ok(requests.includes('/bridge.wasm'))
  assert.ok(requests.includes('/javascript.js'))
  await workers(cold)
  console.log('Checked opt-in syscall/js callbacks from source and saved Wasm')

  await assert.rejects(cold.evaluate(({ host, wasm }) => sdk.run({
    host: Uint8Array.from(host), wasm: Uint8Array.from(wasm)
  }), jsPair), /javascript: true/)
  await workers(cold)
  assert.deepEqual(await cold.evaluate(async ({ host, wasm }) => {
    const session = await sdk.run({
      host: Uint8Array.from(host), wasm: Uint8Array.from(wasm),
      javascript: true, entry: 'Step', args: [2],
    })
    const results = [session.result, await session.call('Step', 3)]
    session.stop()
    return results
  }, jsPair), [42, 45])
  await workers(cold)
  assert.deepEqual(await cold.evaluate(async ({ host, wasm }) => {
    const { instantiateHost } = await import('./javascript.js')
    const parent = await instantiateHost(Uint8Array.from(host), { javascript: true })
    const { instance } = await WebAssembly.instantiate(Uint8Array.from(wasm), { host: parent.exports })
    const answers = [window.onSample(1), instance.exports.Step(1)]
    await new Promise(resolve => setTimeout(resolve, 0))
    answers.push(window.onSample(2))
    // A host handler dispatches a waiting guest through JS, then waits
    // again. The host sibling must still observe the original payload.
    window.dispatchOther = instance.exports.__go2wasm_dispatch
    window.dispatchOther(5, 0)
    parent.exports.__go2wasm_dispatch(5, 0)
    parent.exports.__go2wasm_dispatch(6, 3)
    answers.push(window.onSample(0))
    parent.exports.__go2wasm_dispatch(8, 2)
    answers.push(window.onSample(0))
    delete window.dispatchOther
    parent.exports.Release()
    try { window.onSample(3) } catch (error) { answers.push(/released/.test(error.message)) }
    delete window.onSample
    return answers
  }, jsPair), [41, 42, 44, 147, 149, true])
  console.log('Checked linked host callbacks in a Worker and the Window across events')
  // The clock import is selected when compiling the host. Check virtual time
  // and opt-in monotonic time even inside one synchronous call. A virtual
  // timer jump must not freeze later samples until wall time catches up.
  assert.deepEqual(await cold.evaluate(async pairs => {
    const { instantiateHost } = await import('./javascript.js')
    const results = []
    for (const { host, wasm } of pairs) {
      const parent = await instantiateHost(Uint8Array.from(host), { javascript: true })
      const { instance } = await WebAssembly.instantiate(Uint8Array.from(wasm), { host: parent.exports })
      results.push(parent.exports.Started() > 1577836800n, instance.exports.Deadline(),
        parent.exports.Advance(), instance.exports.Deadline())
      parent.exports.Release()
      delete window.onSample
    }
    return results
  }, [jsPair, timedPair]), [false, 0, 1, 0, true, 1, 1, 1])
  assert.equal(await cold.evaluate(async ({host}) => {
    const { instantiateHost, readHeapStats } = await import('./javascript.js')
    const { exports } = await instantiateHost(Uint8Array.from(host), { javascript: true })
    const before = readHeapStats(exports.memory)
    exports.__go2wasm_alloc(128)
    exports.__go2wasm_collect()
    const after = readHeapStats(exports.memory)
    const cycles = after.collections - before.collections
    return cycles > 0 && after.timed - before.timed === cycles &&
      after.pauseMs >= before.pauseMs && after.mallocs > before.mallocs &&
      after.totalAlloc - before.totalAlloc >= 128n
  }, jsPair), true)

  await assert.rejects(cold.evaluate(() => sdk.run({
    wasm: new Uint8Array([1]), files: { 'main.go': 'package main; func main() {}' },
  })))
  await workers(cold)
  for (const wasm of ['saved.wasm', Array.from(saved), Array.from(saved)]) {
    assert.equal(await cold.evaluate(async input => {
      window.session = await sdk.run({ wasm: Array.isArray(input) ? new Uint8Array(input) : input,
        files: { 'bad.go': 'invalid' }, entry: 'Score', args: [8] })
      return session.result
    }, wasm), 16)
    await workers(cold, 1)
    assert.equal(await cold.evaluate(async () => {
      const spin = session.call('Spin').then(() => 'returned', e => e.name)
      setTimeout(() => session.stop(), 30)
      return spin
    }), 'AbortError')
    await workers(cold)
  }
  assert.ok(requests.includes('/saved.wasm'))
  assert.deepEqual(requests.filter(p => /compiler|wasm_exec/.test(p)), [])
  console.log('Browser SDK passed. Cold requests:', requests.join(' '))

  // The Demos page embeds this same editor with the main program selected.
  const editor = await browser.newPage()
  await editor.goto(url + 'index.html?example=main')
  assert.equal(await editor.inputValue('#entry'), 'main')
  assert.equal(await editor.inputValue('#args'), '')
  await editor.click('#run')
  await editor.waitForSelector('#status[data-state=done]')
  assert.equal((await editor.textContent('#console')).trim(), 'Hello, GO!')
  async function check(entry, args, want) {
    await editor.fill('#entry', entry)
    await editor.fill('#args', args)
    await editor.click('#run')
    await editor.waitForSelector('#status[data-state=done], #status[data-state=error]')
    assert.equal(await editor.textContent('#result'), want)
  }
  await check('Greet', 'wasm2go', 'Hello, WASM2GO!')
  assert.equal(await editor.textContent('#compile-time'), 'Skipped')
  await check('Greet', '"你好, Go 👋"', 'Hello, 你好, GO 👋!')
  await check('Greet', '00123', 'Hello, 00123!')
  await check('Greet', '""', 'Hello, !')

  // No standard library or function table. Include a named string type,
  // grouped parameters, a numeric result and a saved module with no source.
  await editor.fill('#source', `package demo
type Word string
func Join(a, b Word, n int32) (Word, int32) { return a+b, n }
func Size(s string) int { return len(s) }`)
  await check('Join', '"a, ",b,42', 'a, b, 42')
  const download = editor.waitForEvent('download')
  await editor.click('#download')
  const path = await (await download).path()
  await editor.setInputFiles('#files', { name: 'saved.wasm', mimeType: 'application/wasm', buffer: await readFile(path) })
  await editor.waitForSelector('#binary')
  await check('Size', '你好', '6')
  await check('Join', '42n, go, -3', '42ngo, -3')
  assert.equal(await editor.textContent('#compile-time'), 'Skipped')
  await editor.selectOption('#examples', 'squares')
  await editor.press('#source', 'Control+Enter')
  await editor.waitForSelector('#status[data-state=done]')
  assert.equal(await editor.textContent('#result'), '385')
  await workers(editor)
  console.log('Playground main and exported function passed.')
} finally {
  clearTimeout(deadline)
  await browser.close()
  server.close()
  server.closeAllConnections()
}
