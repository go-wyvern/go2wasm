# go2wasm

[![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-007D9C?logo=go&logoColor=white)](go.mod)
[![CI](https://img.shields.io/github/actions/workflow/status/go-wyvern/go2wasm/ci.yml?branch=main&label=CI&logo=github)](https://github.com/go-wyvern/go2wasm/actions/workflows/ci.yml?query=branch%3Amain)
[![Page](https://img.shields.io/github/actions/workflow/status/go-wyvern/go2wasm/pages.yml?branch=main&label=Page&logo=github)](https://github.com/go-wyvern/go2wasm/actions/workflows/pages.yml?query=branch%3Amain)
[![Codecov](https://codecov.io/gh/go-wyvern/go2wasm/branch/main/graph/badge.svg)](https://app.codecov.io/gh/go-wyvern/go2wasm)
[![wasm](https://img.shields.io/endpoint?url=https%3A%2F%2Fgo-wyvern.github.io%2Fgo2wasm-bench%2Fapi%2Fwasm.json)](https://go-wyvern.github.io/go2wasm-bench/?workload=run#trends)
[![benchmark](https://img.shields.io/endpoint?url=https%3A%2F%2Fgo-wyvern.github.io%2Fgo2wasm-bench%2Fapi%2Fbenchmark.json)](https://go-wyvern.github.io/go2wasm-bench/)
[![Playground](https://img.shields.io/badge/Playground-Run%20Go-654FF0?logo=webassembly&logoColor=white)](https://go-wyvern.github.io/go2wasm/play/)

[简体中文](README_ZH.md) · [Documentation](https://go-wyvern.github.io/go2wasm/)

go2wasm is a pure Go compiler, CLI and SDK that translates Go SSA directly to WebAssembly. Run the same Wasm bytes in a Go application or a browser. Compilation uses Go libraries and requires no LLVM, LLD, Binaryen, cgo or subprocess toolchain.

[Play 54 Favorite games with the SPX host](https://go-wyvern.github.io/go2wasm/showcase.html) · [Go compatibility and Wasm sizes](https://go-wyvern.github.io/go2wasm-bench/) · [54 Favorite games · builds and FPS](https://go-wyvern.github.io/go2wasm-bench/games.html)

Open the [playground](https://go-wyvern.github.io/go2wasm/play/) and click Run to compile Go and execute it in your browser. You can also [try a saved module](https://go-wyvern.github.io/go2wasm/play/?example=wasm) without downloading the compiler.

[Try the standard library example](https://go-wyvern.github.io/go2wasm/play/?example=stdlib). `Score(7)` sorts with `slices`, prints a mean of `5.75` and returns `6`. The offline SDK passed import and initialization checks for 160 of 176 public Go 1.26.0 packages. See the [compatibility report](docs/compatibility.md) for API limits and results on upstream Go programs.

Try [Pipeline](https://go-wyvern.github.io/go2wasm/play/?example=channels). A goroutine squares numbers received over an unbuffered channel. The caller uses `select` to send work and collect results from a buffered channel. `Pipeline(4)` returns `30`. Change the input to `10` to get `385` without recompiling. You can also explore [panic recovery](https://go-wyvern.github.io/go2wasm/play/?example=unwind) or [generics and maps](https://go-wyvern.github.io/go2wasm/play/?example=walk).

**Rebuild linked hosts and guests together when upgrading from ABI v1, v2 or v3.** ABI v4 supports the shared scheduler and channels. Rebuild both modules together to use the new runtime metadata. Existing standalone Wasm files still run directly.

## Run in the browser

The default example returns `385` for `SumSquares(10)`. Changing arguments reuses the last successful build. Editing the source invalidates it. Use Save Wasm to keep the module. Open files accepts multiple `.go` files from one package or a standalone `.wasm` file. When both are selected, the editor loads the Wasm file and reports any module error directly.

To run locally, use Go 1.26 or newer, a POSIX shell, gzip and a static file server. From the repository root run the following commands and open `http://localhost:8080/`.

```sh
sh web/build.sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory web/dist
```

Try this in the playground’s browser console. The first run compiles source in a Worker. Once the bytes arrive, the SDK terminates the compiler and starts a separate execution Worker. The second run loads the saved bytes into a fresh instance.

```js
const { run } = await import('./go2wasm.js')
const files = { 'add.go': 'package calc; func Add(a, b int32) int32 { return a + b }' }
const first = await run({ files, entry: 'Add', args: [2, 3] })
console.log(first.result) // 5
const wasm = first.wasm
first.stop()

const next = await run({ wasm, entry: 'Add', args: [3, 4] })
console.log(next.result) // 7
next.stop()
```

Use an `AbortController` signal to interrupt compilation or an entry point that has yet to return. Keep the session for stateful `session.call` and `session.dispatch` operations, then call `session.stop()`. The [browser SDK guide](docs/architecture.md) covers imports and host/guest linking. GitHub Actions builds and publishes the playground. Generated files in `web/dist/` stay out of version control.

## Try a standalone module

Use Go 1.26 or later. From the repository root, build the CLI and try both source and saved modules.

```sh
CGO_ENABLED=0 go build -o go2wasm ./cmd/go2wasm
./go2wasm run -func SumSquares ./examples/standalone 10   # 385
./go2wasm build -o calc.wasm ./examples/standalone
./go2wasm run -func Fib calc.wasm 10                      # 55
./go2wasm build -o memory.wasm ./examples/memory
./go2wasm run -func Simulate memory.wasm 10               # 102256
./go2wasm run -func Walk ./examples/language 2            # 40
./go2wasm build -o walk.wasm ./examples/language
./go2wasm run -func Walk walk.wasm 3                      # 90
./go2wasm run -func Timeout ./examples/unwind 0           # 5000
./go2wasm build -o unwind.wasm ./examples/unwind
./go2wasm run -func Timeout unwind.wasm 2                 # 2000
./go2wasm run -func Pipeline ./examples/channels 4        # 30
./go2wasm build -o channels.wasm ./examples/channels
./go2wasm run -func Pipeline channels.wasm 10             # 385
```

The [scalar example](examples/standalone/main.go) exports `SumSquares`, `Fib` and `main`. The [memory example](examples/memory/main.go) retains pointers into arrays through a slice of records and calls `runtime.GC()` at each step. Standalone modules include their own allocator and collector when needed.

The CLI accepts a Go source file or directory. The default entry point is `main`. Arguments use integer bit patterns. Results are printed as unsigned decimals.

### Access the Go source tree and JavaScript

The native CLI keeps host files private by default. To read the Go source tree, set `-goroot` for both compilation and execution. The program sees a read-only `/goroot` through `runtime.GOROOT()`. With the Go SDK, set `engine.GOROOT` before compiling and running.

```sh
./go2wasm run -goroot "$(go env GOROOT)" main.go
./go2wasm build -goroot "$(go env GOROOT)" -o main.wasm main.go
./go2wasm run -goroot "$(go env GOROOT)" main.wasm
```

The native CLI and Go SDK provide an isolated goja environment for `syscall/js`. In the browser, use `run({files, javascript: true})` or `run({wasm, javascript: true})` **only for trusted programs**. This exposes the execution Worker's global scope and network APIs. A linked host can use the same bridge with `run({host, wasm, javascript: true})`. Guests call through the host API. GOROOT mounts require a native runner and a standalone module. [See the callback example and limits](docs/architecture.md).

## Link a host and guest

Build the [host](examples/link/host) once. The [guest](examples/link/guest) uses `import "host"` to call its exported functions. Compiling the guest reads the interface from the host binary. You can distribute a new guest independently while the contract stays compatible.

```sh
./go2wasm build -buildmode=host -o host.wasm ./examples/link/host
./go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
./go2wasm run -host host.wasm -func Step guest.wasm 5              # 11
./go2wasm run -host host.wasm -func Step ./examples/link/guest 5   # 11
```

Each CLI run creates a fresh host. Use the SDK to keep host state across calls or load multiple guests. The shared function table lets the host invoke guest callbacks.

For an application that imports several packages, repeat `-share` to share their implementations and transitive dependencies. The first path is the primary host import. Guests use the original Go import paths and only need the saved host binary for those packages. Use `-hostpath` separately to expose the entry package under one name.

```sh
./go2wasm build -buildmode=host -share example.org/app/scene \
    -share example.org/app/input -o host.wasm ./cmd/player
```

## Run an event callback

The [stage](examples/events/host) exposes a Go package at `example.org/stage`. The [script](examples/events/guest/main.go) imports it, calls a scoring method through an interface and captures a bonus computed by a [local package](examples/events/guest/rules). The stage maps event 0 to startup and event 1 to a frame with elapsed seconds. The host defines these meanings in [two methods](examples/events/host/events_js_wasm.go), `OnStart` and `WaitNextFrame`.

```sh
./go2wasm build -buildmode=host -hostpath example.org/stage -o stage.wasm ./examples/events/host
./go2wasm build -buildmode=guest -host stage.wasm -o script.wasm ./examples/events/guest
./go2wasm run -host stage.wasm -event 0 -event 1=0.016 -func Setup script.wasm 5               # 15
./go2wasm run -host stage.wasm -event 0 -event 1=0.016 -func Setup ./examples/events/guest 5   # 15
```

The CLI prints the **return value of `Setup(5)`**, the expected total of 15. Each run creates a fresh stage. To inspect the actual score, call the guest's `Value` or the host's `Total` between steps in the SDK.

| SDK operation | What happens | Score |
|---|---|---:|
| `guest.Call(ctx, "Setup", 5)` | Register the callback and return the expected total. | 0 |
| `guest.Dispatch(ctx, 0, 0)` | Add 5 points and suspend. | 5 |
| `guest.Dispatch(ctx, 1, 0.016)` | Resume and add the 10-point bonus. | 15 |

The CLI calls the entry point first, then delivers each `-event id[=value]` to the guest in command-line order. The ID is a decimal `uint32`. The value must be a finite `float64` and defaults to zero. Omitting the flag calls only the entry point.

## Drive tasks with events

Applications choose the event IDs, their meaning and when to dispatch them. Scripts import `github.com/go-wyvern/go2wasm/event` and use three operations.

| Operation | Behavior |
|---|---|
| `event.On(id, f)` | Register a recurring callback. |
| `event.Once(id, f)` | Register a one-shot callback. |
| `event.Wait(id)` | Suspend the active callback until a matching event arrives. Return the event value on resumption. |

The SDK dispatches to the selected instance with `guest.Dispatch(ctx, id, value)` or `host.Dispatch(ctx, id, value)`. A JavaScript host can call the module's `__go2wasm_dispatch(id, value)` export directly.

`go f(args)` evaluates the arguments immediately and queues the call. A synchronous entry point blocked on a channel runs ready tasks until it can continue. With no runnable task, it traps because it cannot wait for a future external event. To wait across calls, use a scheduled task or handler. `Dispatch` runs matching handlers and ready tasks, with bounded extra turns for channel communication.

The scheduler runs one task at a time. Use `runtime.Gosched()` to yield voluntarily. A handler waiting for `event.Wait(1)` resumes only on event 1. Only use `event.Wait` inside a scheduled task or handler. The [event declarations](event/event.go) support Go tools. Calling them in code built with the standard Go compiler panics.

## Resolve imports offline

The CLI, Go SDK and browser Worker share bundled sources. Explicit `Engine.Packages` entries override ordinary bundled packages in the SDK. The CLI uses the bundle for those imports. Set `engine.Output = os.Stdout` in a Go host or pass `onOutput` to the browser's `run` to receive printed text.

By default, the CLI follows reachable imports offline using the nearest `go.mod`, local directory replacements, `vendor`, GOROOT and GOPATH. Directory inputs use js/wasm file selection with cgo disabled. Add `-tags tag1,tag2` to select build tags. All dependencies, including standard library packages, must fit the supported Go subset.

For standalone and host builds, `-mod=mod`, `-mod=readonly` or `-mod=vendor` delegates package and asset selection to `go list` in the input directory. This honors `GOFLAGS`, including `-modfile`. Go may download dependencies and update module files according to the selected mode.

The compiler supplies the event API, `runtime.GC()` and `runtime.Gosched()` directly. Guest builds read the host's declarations from the saved binary.

## Use the SDK

Pass each package as filenames mapped to Go source bytes. The following function uses the [link example](examples/link). The first call to `Step(5)` returns `11`.

```go
import (
    "context"

    "github.com/go-wyvern/go2wasm"
)

func step(ctx context.Context, hostFiles, guestFiles map[string][]byte) (uint64, error) {
    e := go2wasm.New()
    hostWasm, err := e.CompileHost(hostFiles)
    if err != nil {
        return 0, err
    }
    guestWasm, err := e.CompileGuest(guestFiles, hostWasm)
    if err != nil {
        return 0, err
    }

    host, err := e.NewHost(ctx, hostWasm)
    if err != nil {
        return 0, err
    }
    defer host.Close(context.Background())

    guest, err := host.Load(ctx, guestWasm)
    if err != nil {
        return 0, err
    }
    result, err := guest.Call(ctx, "Step", 5)
    if err != nil {
        return 0, err
    }
    return result[0], nil
}
```

- **To supply imports**, set `e.Packages` to a `map[string]map[string][]byte` keyed by import path, then filename. Select the target files yourself. Set `e.HostPath` before `CompileHost` to override the default `host` path. `CompileGuest` reads that path from the host binary.
- **To compile multiple guests**, call `build, err := e.PrepareGuests(hostWasm, imports...)` once and check the error. Call `build(guestFiles)` for each new project. The compiler retains the fixed dependencies’ syntax and type information. Each build gets a separate SSA program. Keep `e.Packages` unchanged for the lifetime of the compiler.
- **To reuse a build**, save the bytes from `CompileHost` and `CompileGuest`. To run them later, start at `NewHost` and `host.Load`.
- **To manage a live instance**, call host exports with `host.Call(ctx, name, args...)`. Use `guest.Close(ctx)` to unload one script before loading a replacement. `host.Close(ctx)` releases the entire group.
- **Load only trusted guests** into a shared host. Calls within a group are serialized. After a Wasm trap, discard the whole group. Use scalar arguments and results at SDK boundaries. Raw offsets are valid only within the same live memory and do not keep objects alive.
- **For standalone modules**, use `e.Compile(filename, src)` or `e.CompileFiles(files)`. Pass the resulting bytes to `e.Run(module)` or `e.Call(ctx, module, name, args...)`. Each invocation creates a fresh instance.

The default table has 64 groups. Each guest gets 255 usable function slots in one group. A host reserves as many groups as its callbacks need, leaving room for up to 63 simultaneous guests. The SDK reinitializes the most recently detached instance when reloading identical bytes. wazero can retain references to different module instances for the table’s lifetime. Close the host at the end of the session.

## Supported Go subset

- A root package and its source dependencies, globals, `init`, direct calls, recursion, branches, loops and multiple results.
- Booleans, 32-bit `int`, `uint` and `uintptr`, signed and unsigned integers of all standard widths, and 32/64-bit floats. Integer and float conversions, `min`, `max`, `complex64`, `complex128`, `complex`, `real` and `imag` are supported.
- Pointers, arrays, structs and slices with `new`, `make`, `len`, `cap`, `append`, `copy` and `clear`.
- Guests can use exported host types, functions and methods. The event example exercises interface dispatch, closures and cooperative suspension. Named types in the host API must be declared in the host package. Boxed comparable structs and arrays compare by value.
- All modes support `runtime.GC()`. Automatic collection requires no import. The conservative, non-moving collector may retain extra objects.
- Strings support byte indexing and slicing, comparisons, concatenation, UTF-8 iteration and conversions to and from byte and rune slices.
- Maps support literals, `make`, insertion, lookup with optional `ok`, `len`, `delete`, `clear` and `range`. Keys include strings, comparable structs, arrays and interface values.
- Generic functions and types are specialized at concrete uses. Use a concrete wrapper to expose an entry point. Host API declarations must be non-generic.
- `defer` evaluates arguments at registration and executes calls in reverse order. Panics unwind across functions and linked modules. A directly deferred function can recover, re-panic and update named results. Bounds checks, nil dereferences and integer division by zero also support recovery.
- Buffered and unbuffered channels support blocking sends and receives, `v, ok := <-ch`, `range`, `len`, `cap`, `close` and `select` with or without `default`. Sending to a closed channel or closing a nil or closed channel raises a recoverable panic.
- An uncaught panic ends in a Wasm trap. Engine traps, resource exhaustion and external cancellation bypass `recover`. The scheduler is cooperative and single-threaded. Preemption, full standard library coverage and incremental builds remain open.

### Standard library support

| Package | Exported names | Supported operations |
| --- | ---: | --- |
| `syscall/js` | 20 / 20 | Properties, constructors, synchronous callbacks and byte array copies |
| `encoding/json` | 25 / 25 | Objects, structs, streams and `RawMessage` |
| `encoding/xml` | 32 / 32 | Struct tags, attributes and streaming codecs |
| `math/big` | 25 / 25 | Arbitrary-precision integers, rationals and floats |
| `log` | 27 / 27 | Loggers, output flags, file and line numbers, `Fatal` and `Panic` |
| `runtime/debug` | 13 / 19 | Stack traces, GC statistics, heap and shadow stack limits, build info parsing |
| `context` | 17 / 17 | Cancellation causes, deadlines, timeouts, values and `AfterFunc` |
| `runtime` | 33 / 51 | `Goexit`, unwinding, heap samples, finalizers and stack frames |
| `reflect` | 72 / 76 | `TypeAssert`, dynamic types, `MakeFunc`, `MakeChan`, blocking and nonblocking sends and receives, close and `Select` |
| `os` | 99 / 119 | In-memory files, read-only Go tree, environment, streams and exit codes |
| `fmt` | 29 / 29 | Composite values, `Formatter`, `Scanner` and the `Scan` family |
| `time` | 73 / 73 | Dates, formatting, parsing, time zones and virtual timers |
| `runtime/trace` | 10 / 13 | User tasks, regions and log events |
| `flag` | 44 / 44 | Command-line flags, `FlagSet` and user-defined values |
| `math/rand` | 23 / 23 | Pseudorandom sources and reproducible seeded sequences |

Export counts exclude methods. Some packages support a subset of their upstream API. For example, `net/http` supports request parsing and handlers while client transport and TLS remain unavailable.

<details>
<summary>Wake reflect.Select by canceling a context on Goexit</summary>

Save as `/tmp/worker.go` and run `go run ./cmd/go2wasm run /tmp/worker.go` from the repository root. The program prints `worker stopped`. The browser test verifies the same output from source and from saved Wasm.

```go
package main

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
}
```

</details>

<details>
<summary>Read and write a number and measure virtual time with all five packages</summary>

Save as `/tmp/go2wasm-check.go` and run `go run ./cmd/go2wasm run /tmp/go2wasm-check.go` from the repository root. The output is `wasm 42 2s`. The file lives inside the module. The program does not create `/tmp/n` on the host.

```go
package main

import (
	"fmt"
	"os"
	"reflect"
	"runtime"
	"time"
)

func main() {
	var n int
	reflect.ValueOf(&n).Elem().SetInt(42)
	if err := os.WriteFile("/tmp/n", []byte(fmt.Sprint(n)), 0600); err != nil {
		panic(err)
	}
	runtime.GC()
	start := time.Now()
	time.Sleep(2 * time.Second)
	data, err := os.ReadFile("/tmp/n")
	if err != nil {
		panic(err)
	}
	fmt.Printf("%s %s %v\n", runtime.GOARCH, data, time.Since(start))
}
```

</details>

### SPX browser benchmarks

Each commit on `main` triggers the [SPX workflow](https://github.com/go-wyvern/go2wasm/actions/workflows/spx.yml). GitHub-hosted Chrome measures ixgo and go2wasm builds on the same Go source for all 54 Favorite games. [Compare commits](https://go-wyvern.github.io/go2wasm-bench/games.html?env=runner&game=30746682#game-history) for build times, Wasm sizes, average FPS and P90 FPS. Games with recorded or scripted input use SPX Replay. The dashboard reports no-input measurements separately.

### Go 1.26.0 upstream results

CI calls [go2wasm-bench](https://github.com/go-wyvern/go2wasm-bench), downloads its report and checks the compiler commit. The `benchmark` badge counts passing Go 1.26.0 single-file runs. The `wasm` badge shows the median module size of those passes. The [dashboard](https://go-wyvern.github.io/go2wasm-bench/) shows the exact compiler commit and downloads for all four checks.

| Test scope | Passed / eligible | Pass rate |
| --- | ---: | ---: |
| Single-file runs matching expected output | 946 / 946 | 100% |
| Compile-only fixtures emitting valid Wasm | 475 / 476 | 99.8% |
| Standard library imports and initialization | 160 / 176 | 90.9% |
| Go examples with reference output | [Latest run](https://go-wyvern.github.io/go2wasm-bench/api/examples.csv) | 610 eligible |

The original 610 examples keep the same identities and expected outputs. CI reports examples from newly bundled packages separately. Each example has five seconds to instantiate and run, so results can vary with runner load. `fixedbugs/issue6036.go` requires larger array offsets than the wasm32 backend can represent.

**100% applies only to the single-file run sample.** All 946 programs selected under `js/wasm` build constraints matched their expected output. Three programs return early or take error paths. Counting them as failures would give 943 / 946 (99.7%). [See the scope, limits and per-case results](docs/compatibility.md).

## Verify

Follow the [benchmark instructions](https://github.com/go-wyvern/go2wasm-bench#reproduce) to run the complete upstream survey. Run the compiler's unit and integration tests here.

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -run '^$' -bench . -benchmem ./examples/standalone
```

With Node.js installed, run the SDK, CLI and example tests in a JavaScript environment.

```sh
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" -v . ./cmd/go2wasm ./examples/...
```

## Guides

[Use cases](docs/use-cases.md) · [Design](docs/design.md) · [Architecture](docs/architecture.md) · [Roadmap](docs/roadmap.md)

When reporting a problem, include a small Go program, the target environment and any APIs the program expects from its host.
