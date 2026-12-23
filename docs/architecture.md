---
---
# Architecture

[Overview](../README.md) · [Design](design.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/architecture.md)

<!-- guide-body -->

The CLI and browser compiler both call the SDK in the root Go package. **Wasm bytes are the boundary between compilation and execution.** A program can compile a module, save it, and run it in another process without the original Go sources.

## 1. Package map

Eight internal packages support standalone modules and dynamic linking.

```text
go2wasm/
├── go2wasm.go          Engine and New
├── compile.go          Compile, CompileFiles, CompileHost, CompileHostPackage, CompileGuest
├── link.go             host and guest lifecycle and event delivery
├── run.go              Run and Call
├── cmd/go2wasm/        CLI entry point, file selection and output
├── event/              Scheduler API declarations for Go tooling
├── web/
│   ├── go2wasm.js      browser SDK and session lifecycle
│   ├── compiler/       Go entry point for a single browser build
│   ├── compiler.worker.js  on-demand compiler
│   ├── runtime.worker.js   Wasm execution and event delivery
│   └── build.sh        package the browser distribution in web/dist/
├── internal/
│   ├── abi/            wasm32 sizes, alignment and field offsets
│   ├── linker/         versioned contracts and compatibility checks
│   ├── runtime/        allocator, GC, slices, strings, maps, channels and events
│   ├── frontend/       Go sources → typed Go SSA
│   ├── stdlib/         bundled library sources, generators and inventory
│   ├── codegen/        SSA functions → Wasm functions
│   ├── wasm/           module model, opcodes and binary encoding
│   └── engine/         execution of existing Wasm bytes
├── examples/
│   ├── channels/       send work and collect squares with select
│   ├── events/         host methods, interfaces and event suspension
│   ├── language/       generics, UTF-8, maps and complex arithmetic
│   ├── link/           shared counter and script callbacks
│   ├── memory/         interior pointers, slices, GC and bounds checks
│   ├── stdlib/         sorting, statistics and console output
│   ├── standalone/     native Go and Wasm comparison
│   └── unwind/         recover a panic and update a named result
└── docs/               English and Chinese guides, GitHub Pages
```

Tests live beside the code they exercise. As the project grows, shared input programs belong in `testdata/`, performance workloads in `benchmark/`, and public examples in `examples/`. Compiler packages should never depend on a sample application.

## 2. Source selection and type checking

| Boundary | Input | Output |
|---|---|---|
| CLI or caller | File, directory or virtual files | Selected Go source bytes |
| `frontend.BuildPackage` | Entry files, sources by import path and an optional host contract | Root SSA package and its dependency graph, or diagnostics |
| `codegen.Lower` | Go SSA | Wasm functions, memory declaration and start entry |
| `wasm.Encode` | Wasm module model | A Wasm binary |

The CLI and browser embed portable Go 1.26.0 source via `internal/stdlib`. Explicit SDK dependencies take precedence over ordinary bundled packages. The emitter keeps dependency initializers and follows SSA operands, closures and interface methods to discover reachable functions. A small set of private math operations lowers to Wasm instructions. Dense integer tables can use one copy from a passive data segment into each fresh mutable array.

The frontend resolves `print` and `println` before lowering them, so locally declared functions with those names keep their meaning. A host holds a byte slice in its static roots. Linked guests find it through shared memory, or use their own buffer with an older host. After a successful call, the Go SDK and Web Worker read the slice through `__go2wasm_output` and clear its length. Printing adds no imports to standalone Wasm.

See [compatibility and reproduction](compatibility.md) for the package inventory, upstream fixtures and known differences.

Directory inputs use `js/wasm` build constraints with cgo disabled. A file input selects that file alone. The CLI finds the nearest `go.mod`, resolves the current module and local `replace` directives, then searches `vendor`, `GOROOT` and `GOPATH` source directories. Resolution is offline. A package found on disk still needs to fit the supported Go subset.

SDK callers select files explicitly. Place dependency sources in `engine.Packages[importPath][filename]` and pass entry package files directly to `CompileFiles`, `CompileHost`, `CompileHostPackage` or `CompileGuest`. Within a compilation, the importer caches checked packages by path and reports missing sources or cycles. The compiler supplies declarations for `runtime.GC`, `runtime.Gosched`, the virtual event package and the linked host.

The frontend uses `go/parser`, `go/types` and `golang.org/x/tools/go/ssa` in memory. The target uses 32-bit `int` and `uint`, including during constant checking. File selection and the target data model are separate decisions. Prefer explicit widths at module boundaries.

For compile-only applications, use `github.com/go-wyvern/go2wasm/compiler`. Its `New` constructor provides the same build methods without importing wazero. `compiler.HostInterface` extracts the Go API and link metadata for a compiler in another process or Worker. Loading a guest still requires the executable host.

For `//go:embed`, the CLI collects assets inside the package directory. SDK callers add a separate input for each asset, e.g. `files[compiler.EmbedPrefix+"templates/index.html"] = data`. Paths use slashes and are relative to the package. Use the same convention inside `Engine.Packages`.

A two-argument `//go:linkname` on a bodyless declaration can reference a function or declared method in a directly imported Go package. The declaring file must import `unsafe`. The compiler checks parameter and result layouts and follows the target during reachability analysis. Runtime intrinsics, missing definitions and incompatible signatures are rejected.

## 3. From SSA to bytes

The backend visits dependencies before their importers, gathers functions and globals, then assigns stable function indices. A diamond dependency gets one set of globals and one initializer per module. Each build compiles all reachable source packages. A guest links against the compiled host through its contract.

| File | Responsibility |
|---|---|
| `codegen/codegen.go` and `package.go` | Discover dependencies, methods, closures and wrappers and assign indices. |
| `codegen/function.go` | Lower signatures, allocate locals and maintain GC roots. |
| `codegen/call.go` and `link.go` | Emit direct and indirect calls, imports and event entry points. |
| `codegen/interface.go` | Box values, look up methods and check type assertions. |
| `codegen/closure.go` | Store and restore captured values. |
| `codegen/unwind.go`, `runtime/panic.go` and `runtime/fault.go` | Capture deferred calls, unwind frames, propagate panic values and resume after recovery. |
| `codegen/suspend.go` and `runtime/events.go` | Identify suspension points, save the call chain and schedule ready tasks. |
| `codegen/channel.go` and `runtime/channels.go` | Lower channel operations, buffer values and coordinate blocked sends, receives and `select` cases. |
| `codegen/memory.go` and `slice.go` | Compute addresses, check bounds, load, store and slice values. |
| `codegen/string.go` and `runtime/strings.go` | Pool literals, iterate UTF-8 and convert strings. |
| `codegen/map.go` and `runtime/maps.go` | Describe key layouts, hash, compare, grow and iterate. |
| `codegen/reflect.go` and `codegen/reflectcall.go` | Emit relocatable type descriptors and call adapters for reachable types used by `reflect` and `fmt`. |
| `codegen/trace.go` and `runtime/api.go` | Track call sites and source positions, expose heap statistics and dispatch cleanup callbacks. |
| `codegen/complex.go` | Emit floating-point operations on real and imaginary components. |
| `codegen/equal.go` | Compare typed fields and elements, skipping padding. |
| `codegen/controlflow.go` | Lower branches, loops and Phi nodes. |
| `codegen/arithmetic.go` | Map typed operations to instructions and preserve Go edge cases. |
| `wasm/module.go` | Represent function signatures, locals, exports and instruction streams. |
| `wasm/opcode.go` | Define Wasm value types and instruction codes without importing Go SSA. |
| `wasm/encode.go` | Encode section lengths, integer immediates and the binary module. |

A straight-line function emits instructions directly. For a graph of basic blocks, a local holds the current block number and a `br_table` dispatches inside a loop. A branch copies the incoming values of its successor's Phi nodes in parallel. For example, `x, y = y, x` reads both old values before writing either local.

Go and Wasm differ on some integer operations. A large left shift must return zero instead of wrapping the shift count. Signed division of the minimum integer by minus one must return that minimum value. These decisions belong in code generation. The encoder only needs to understand Wasm.

### Generic code generation

The frontend enables `ssa.InstantiateGenerics`. The backend follows calls, function values, closures and method sets to discover concrete instances and emit ordinary Wasm functions. Interface type IDs include type arguments. Export a concrete wrapper to invoke a generic function from outside Wasm. The host contract carries declarations alone, so guests cannot specialize generic host bodies. Both modules can use generics internally.

## 4. Running a module

```text
Compile / CompileFiles → Wasm bytes → save for later
                             ↓
File or embedded bytes → Run / Call → engine → result or error
```

Standalone modules export public Go functions and the main package entry point. Their import table is empty unless they use one of the optional services below. The scalar example needs no memory. For programs that need memory, the same Go SSA pipeline compiles the embedded `internal/runtime` sources. The compiler caches the resulting functions and includes them in the module. By default, a Wasm start function initializes the heap, package variables and `init` functions once per instance.

### Optional services

Reachable service calls add imports. A program can combine services; the explicit wall-clock capability is also available to future guests. The runtime cache is keyed by the number of function imports and the JavaScript sweep index so that the emitted function indices stay aligned. The v4 host can use JavaScript. A guest calls through the host API. Random bytes and GOROOT mounts are available to standalone modules only.

**Random bytes** come from the host through `go2wasm.random.fill(ptr, size)`. Native runs use Go's `crypto/rand.Read`. Browser Workers call Web Crypto's `getRandomValues` in chunks of at most 65,536 bytes, without enabling `javascript: true`. The SDK calls `__go2wasm_start` after instantiation so package initializers can request randomness. Missing or failed entropy sources stop execution. Custom embedders must fill the entire requested range in the instance's exported memory or trap.

**System clock**. Set `Engine.WallClock = true`, use CLI `-wallclock`, or pass `wallClock: true` to browser source compilation to make `time.Now` sample `go2wasm.clock.now() -> i64` on each call. Native runs use `time.Now().UnixNano()`; browsers combine a Unix epoch with `performance.now()`. This lets long-running code observe elapsed time before it returns to JavaScript. A linked Host supplies `__go2wasm_clock_now` to its Guests, including a Guest that imports `time` when the Host does not. The option is part of the Host fingerprint. The default keeps the shared virtual clock and adds no clock import. Timer deadlines still use the cooperative virtual-time implementation.

**Read-only Go tree**. Supply `-goroot` in the native CLI or set `engine.GOROOT` before both compilation and execution in the Go SDK. The default is empty. With a mount, `runtime.GOROOT()` returns the virtual path `/goroot`. The `go2wasm.fs.read` import takes relative paths. It uses `os.OpenRoot` to confine reads of file data, metadata and directory entries to the selected directory. Directory listings are limited to 16 MiB and read offsets to 2³¹−1. The module embeds neither the files nor the host path. Saved Wasm can use another tree on the next run. Loading fails if a required mount is missing. Browsers cannot mount a local GOROOT.

**Synchronous JavaScript calls**. The `go2wasm.js.call` import exchanges value handles. After instantiation, the SDK calls `__go2wasm_start` so that even package initializers can access instance memory and call back into Go through `__go2wasm_js_callback`. Call `Release` on each `js.Func` when finished. The Go collector traces JavaScript values in live Go storage. Its `go2wasm.js.sweep` import releases unmarked slots for reuse. Each instance has 2²⁰ slots, including reserved values. Ship the matching `javascript.js` with newly compiled modules. The updated bridge also accepts older modules. There is no Node.js event loop.

The native CLI and Go SDK create an isolated pure Go goja runtime without filesystem, process or networking APIs. The browser SDK disables JavaScript access by default. **Set `javascript: true` only for trusted programs**. `js.Global()` exposes the execution Worker's global scope, including networking APIs. The page DOM is unavailable. Content Security Policy can block the `Function` constructor.

Use `run({host, wasm, javascript: true})` to enable the bridge for a linked host inside the execution Worker. For an application that handles browser events directly, load a trusted host in the current realm. In a Window this gives the host access to the page DOM. The helper accepts host bytes or a compiled `WebAssembly.Module`, runs package initializers once and leaves the choice of entry point to the caller.

```js
const {instantiateHost} = await import("./javascript.js")
const host = await instantiateHost(hostBytes, {javascript: true})
const {instance: guest} = await WebAssembly.instantiate(guestBytes, {host: host.exports})
```

A `js.FuncOf` callback runs synchronously. To run work it enqueues, call `host.exports.__go2wasm_dispatch(id, value)` on the host queue or `guest.exports.__go2wasm_dispatch(id, value)` on the guest queue. A handler may dispatch a different queue through JavaScript. Re-entering or detaching an active queue traps. Remove registered listeners and release callbacks before discarding the linked modules.

Run the example below in the playground's browser console. It compiles source once and reuses the saved Wasm. Both sessions call back into Go and return `42`.

```js
{
  const {run} = await import("./go2wasm.js")
  const files = {"demo.go": `package demo
import "syscall/js"
func Answer() int {
    cb := js.FuncOf(func(_ js.Value, args []js.Value) any {
        return args[0].Int() * 2
    })
    defer cb.Release()
    fn := js.Global().Get("Function").New("cb", "return cb(21)")
    return fn.Invoke(cb).Int()
}`}
  const options = {javascript: true, entry: "Answer"}
  const first = await run({...options, files})
  console.log(first.result)
  first.stop()
  const saved = await run({...options, wasm: first.wasm})
  console.log(saved.result)
  saved.stop()
}
```

### Standard library and host boundary

- `reflect` reads type metadata from static storage and uses call adapters in the function table. The emitter registers types before descending into fields so pointers can refer back to their own type. `fmt` uses this information to print composite values.
- Files and environment variables are private by default. `os.Exit` records the status and traps. The Go SDK and browser Worker identify the exit, drain output and terminate the instance. Deferred calls do not run.
- Hosts and guests share a clock. The SDK and browser Worker advance it to at least the host time at call boundaries. `time.Sleep` and timers use the cooperative scheduler. Raw Wasm starts at the Unix epoch unless seeded.
- Standalone modules keep weak references to cleanup subjects. The collector still traces the callback and its argument, so either can prolong the subject’s lifetime. Explicit `runtime.GC()` dispatches ready callbacks. [See the library limits](compatibility.md).

### Tasks, cancellation and dynamic channels

The CLI and Go SDK let wazero choose the native execution backend on supported platforms and the interpreter elsewhere. The SDK clears the upper 32 bits of `i32` and `f32` result slots. Browsers use their WebAssembly engine. All paths run Wasm generated directly from Go SSA by go2wasm.

1. `context.WithCancel` and `WithTimeout` use channels and timers inside the module. Deadlines follow virtual time. Canceling a host SDK call interrupts the entire instance, independently of script-level cancellation.
2. Reflected and statically declared channels share buffers and wait queues. `reflect.Select` checks directions, types and default branches before scheduling. Suspended operations retain the original case index across wakeups.
3. `runtime.Goexit` runs deferred calls as it unwinds the current task. `recover` cannot intercept the exit itself. A deferred call may panic and recover, after which unwinding continues. When the initial task exits, the runtime drains runnable tasks and traps on deadlock. After an exit during standalone initialization, the first exported call drains remaining work. A host or guest that exits during initialization fails to load so other modules cannot observe incomplete state.
4. `runtime/debug` reads the module stack and allocator counters. `SetGCPercent` changes allocation budgets, `SetMemoryLimit` sets a soft target and `SetMaxStack` limits the shadow stack. The Wasm engine has a separate call stack limit. Explicit GC lets other goroutines progress while keeping an event callback in its current dispatch.
5. `log` supports configurable output, prefixes and source positions. `Fatal` terminates the instance through `os.Exit`. `runtime/trace` records user tasks, regions and log events. It omits host CPU and allocator samples.

### wasm32 layout

| Data | Representation |
|---|---|
| Pointer, `int`, `uint` and `uintptr` | Four bytes. Address zero denotes a nil pointer. |
| Arrays and structs | The element size is the array stride. Structs include field alignment and trailing padding with a maximum alignment of eight bytes. Assignment copies values. |
| Slice | A 12-byte header holds the data address, length and capacity. Copies share the backing array. |
| String | An 8-byte header holds an immutable data address and byte length. Indexing reads bytes. Iteration returns byte offsets and runes. |
| Map | A 4-byte reference points to the length, bucket count, bucket array and iteration list. Copies share a table. |
| Channel | A 4-byte reference points to the channel state, including its buffer and two wait queues. A nil channel has address zero. |
| `complex64` and `complex128` | Real and imaginary components in that order, totaling 8 and 16 bytes respectively. |
| Interface | Two 32-bit addresses point to the payload and a descriptor containing the concrete type ID, representation and method entries. |
| Function | A 32-bit tagged table handle for a named function, or an environment address for a closure. The environment stores a handle and captures. |
| Linear memory | The first 256 bytes reserve zeros and metadata, followed by static data, a shadow stack and the heap. Standalone modules grow up to 1 GiB. A v4 host and its guests default to a 256 MiB limit; `Engine.MaxMemoryPages` can select a limit up to 1 GiB in 64 KiB pages, inherited and checked by every guest. Neither limit is an initial allocation. |

Programs can allocate with `new` and `make` and manipulate slices with `append`, `copy` and `clear`. Growth copies existing elements. Overlapping copies use `memory.copy`. Nil dereferences and invalid indices or slice bounds can be recovered. Memory exhaustion traps. Discard an externally managed instance after a trap because normal stack cleanup can be interrupted.

Static strings, complex numbers and composite key layouts occupy a passive Wasm data segment. Startup copies it into static storage with `memory.init` and relocates string pointers. Each guest uses its own host-assigned base. When a host retains a guest string, its interior pointer keeps the backing bytes alive after unload.

Hashing and equality share a key layout. They ignore padding and blank fields, treat the two zero signs as equal and keep NaNs unequal to themselves. Writing a nil map or using an unhashable dynamic key raises a recoverable Go panic. The CLI and JavaScript entry points still accept Wasm scalars. Use strings and maps inside a module or between a host and guest sharing memory.

### Channels and cooperative scheduling

In [Pipeline](https://go-wyvern.github.io/go2wasm/play/?example=channels), `go` starts a worker that squares numbers. The caller uses `select` to send work and collect answers. If the two-slot result buffer fills, the worker must wait for the caller to receive a result. After the last send, the caller closes the jobs channel and drains the remaining squares with `range`. For `4` the result is `1 + 4 + 9 + 16 = 30`.

The backend lowers `ssa.MakeChan`, `ssa.Send`, `ssa.UnOp` with `token.ARROW` and `ssa.Select` to Wasm with helpers compiled from the embedded runtime. The scheduler runs one task at a time without creating OS threads or preempting running tasks. Calling `runtime.Gosched()` from a task moves it to the back of the ready queue. Calling it from a synchronous entry point gives the next ready task one turn.

| Operation | Runtime behavior |
|---|---|
| `go f(args)` | Evaluate the function, receiver and arguments now. Save them on the heap and queue a task with a function table entry for that call site. |
| Send and receive | Pair a waiting sender and receiver directly. A FIFO ring buffer uses eight-byte slots for scalars or references to immutable snapshots of aggregate values. Zero-sized elements need only a count. |
| Wait | If the operation would block, register a waiter in the channel’s doubly linked send or receive queue. A scheduled task saves its frames. A matching operation makes it runnable again. |
| `select` | Evaluate channel expressions and send values once in source order. Probe cases in a shuffled order using a fixed seed for reproducibility. Nil channels are disabled. If none are ready, run `default` when present. Otherwise register the enabled cases as one group. Committing a case unlinks its siblings before resuming the task. A resumed task reads the saved result without repeating the operation. |
| `close` | Wake waiting receivers and senders. Receivers drain buffered values before getting the zero value and `ok == false`. Sending to a closed channel, closing a nil channel or closing twice raises a recoverable panic. |

Ordinary channel operations stage their records on the shadow stack. Suspension saves a record on the heap. Large selects can use the heap directly. A task yields after 64 consecutive completed channel operations. A synchronous caller also periodically gives ready tasks a turn. This lets a producer run while its consumer polls a `select` with `default`. Pure computation loops lack these scheduling points and can call `runtime.Gosched()` explicitly.

Each task can reuse up to 16 KiB of saved frames and one small channel operation buffer. Restoring locals clears references in the cached frames. Older v4 guests leave these slots intact, so the host drops unused guest frames when a task yields control.

When a **synchronous entry point** blocks on a channel, the scheduler runs ready tasks from all live linked queues in round-robin order until the operation completes. This lets `Pipeline` finish without calling `Dispatch`. A blocked synchronous call cannot wait for a future external event. If no task can run, the module traps. A send or receive on a nil channel can never complete. For work that spans external calls, use a scheduled task or event handler.

### Deferred calls, unwinding and recovery

1. **Registration** captures the function, receiver and evaluated arguments in a GC-traced record at each `ssa.Defer`. Loop iterations create separate records. A synthetic yield closure for a function iterator shares the surrounding function’s list.
2. **Normal return** sets result variables before `ssa.RunDefers` executes the list in reverse registration order. The final loads see any changes to named results.
3. **Panic** branches past the remaining body and drains the list. A transient word in shared memory carries the panic across a return, including across linked modules. Each handling frame retains its own panic cell. Recovering an inner panic locally preserves the outer one.
4. **Recovery** allows a directly deferred function to consume the current panic once. A regular helper it calls sees `nil`. The remaining defers run, then the SSA `Recover` block reads the results. The failed operation is never retried.
5. **Suspension** through `event.Wait` saves the current record, recovery permission and program counter. GC traces them like any other suspended locals. Unrelated events can run before the suspended call continues.

Bounds errors, nil dereferences, integer division by zero, negative shifts, invalid map operations and failed single-result type assertions produce values implementing `runtime.Error`. `panic(nil)` produces a `*runtime.PanicNilError`. A typed nil pointer retains its type. Failed assertions use `*runtime.TypeAssertionError` with simplified diagnostic text.

**Recovery boundary.** Recovery is local to a task’s call chain. An uncaught panic traps after cleanup and the SDK reports an execution error. Memory or stack exhaustion, stale handles, cancellation and engine traps bypass recovery and can interrupt cleanup. Full native Go panic tracebacks are unavailable.

### Object lifetime and collection

1. The allocator reuses free blocks before growing memory in 64 KiB pages. It groups blocks smaller than 256 bytes by their eight-byte aligned size and uses first fit for larger blocks. It clears storage before handing it to the program.
2. The shadow stack reserves 256 KiB by default. Standalone entry packages with direct recursion get 1 MiB. The engine also limits its own call stack. The emitter clears root slots when it can prove a reference is dead and transfers responsibility for live arguments at direct calls. A fully initialized temporary array of up to 64 bytes and its slice header can share a shadow slot across calls. This requires a single use as an append source or a direct call proven to read the slice without retaining it or suspending. The emitter clears the element storage after the call.
3. The collector scans writable globals and active frames, skipping literal data and backing arrays known to contain no pointers. A reference such as `&buf[255]` keeps the entire array alive. Dense heaps index the containing block every 128 bytes. Sparse heaps use binary search by block address.
4. The initial allocation budget is 64 KiB. Subsequent budgets depend on live bytes, the GC percentage and memory limits. Newly concatenated strings store the header and bytes in one unscanned block. A collection marks reachable objects, then walks the heap once to coalesce free spans before rebuilding the size classes. Live addresses remain stable. Linear memory never shrinks.
5. The finalizer registry holds targets weakly. Explicit `runtime.GC()` can run ready callbacks. Storing the object in a global during a callback can keep it alive. Conservative scanning can extend a lifetime when an integer looks like an address. An offset held outside the module does not keep the object alive.

Standalone modules using `runtime.MemProfile` can record up to 1,024 distinct size and stack combinations with up to 32 frames each. The profiler tracks allocations and frees, samples with a fixed seed at `runtime.MemProfileRate` and ignores new combinations once full. The exported `memory` exposes the current instance's linear memory for inspection.

### Calling the module

The Go SDK uses a pure Go engine through `internal/engine`. Each standalone call creates a fresh instance. `Run` invokes `main`. `Call` invokes a named function with a context and raw Wasm values. The low 32 bits carry i32 and f32 values. Use Go's `math.Float32bits` or `math.Float64bits` for floating-point arguments.

An external engine can instantiate an import-free module directly. The browser interop test passes the emitted bytes to the JavaScript WebAssembly API. It exercises the format independently of the SDK runner.

### Run source and reuse the bytes in a browser

Open the [playground](https://go-wyvern.github.io/go2wasm/play/) or build it from the repository root and visit `http://localhost:8080/`. Building the distribution uses Go 1.26 or later, a POSIX shell and gzip. The resulting directory can be served by any static HTTP server. Node.js and a remote compiler are unnecessary.

```sh
sh web/build.sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory web/dist
```

For a self-hosting check, use `sh web/build.sh --self-host` and run `node web/go2wasm.test.mjs web/dist --self-host` with Playwright Core and Chrome installed. A native go2wasm CLI compiles the browser compiler from its Go sources and a temporary dependency tree. Inside Chrome the resulting module builds new programs from source. The test verifies that the compiler Worker does not request `wasm_exec.js`. The default build still uses the Go toolchain for the browser compiler.

Run this example in the playground's browser console. The entry package imports a second package supplied as source. `run` compiles the files and invokes the specified export. Each new session starts with a zero counter.

```js
const {run} = await import("./go2wasm.js")
const files = {
  "counter.go": `package counter
import "example.org/scale"
var total int32
func Add(n int32) int32 {
    total += scale.Double(n)
    return total
}`
}
const packages = {
  "example.org/scale": {
    "double.go": `package scale
func Double(n int32) int32 { return n * 2 }`
  }
}

const first = await run({files, packages, entry: "Add", args: [5]})
const saved = first.wasm
try {
  console.log(first.result)               // 10
  console.log(await first.call("Add", 1)) // 12
} finally {
  first.stop()
}

const fresh = await run({wasm: saved, entry: "Add", args: [5]})
try {
  console.log(fresh.result)               // 10
} finally {
  fresh.stop()
}
```

`first.call` runs in the original instance and sees its global state. `first.wasm` holds the reusable program bytes. The second `run` loads them into a fresh instance and skips compilation. Persist the bytes separately, for example in IndexedDB, to reuse them across page loads.

### Browser SDK and Worker lifetime

- **Compile only.** `await compile({files, packages})` returns a `Uint8Array`. Map filenames to Go source strings. For each dependency, map its import path to another set of files. Select target files before calling the SDK. The browser does not resolve packages from the user's filesystem.
- **Compile and run.** `run({files, packages, entry, args})` starts a compiler Worker on demand. It loads `wasm_exec.js` and `compiler.wasm.gz`, runs the compiler built from `web/compiler/main_js_wasm.go` and transfers the output buffer. The SDK terminates this Worker before launching `runtime.worker.js`. The browser's WebAssembly engine executes the program.
- **Run saved bytes.** `run({wasm, entry, args})` skips the compiler even if `files` is also present. Pass a `Uint8Array`, `ArrayBuffer`, `Blob`, URL object or URL string. Relative paths such as `"./calc.wasm"` resolve against the page. A failed download, invalid module or incompatible import rejects the call. Omit `wasm` to rebuild explicitly.
- **Use a session.** The entry defaults to `main`. Read `session.result` for the first return value. Use `await session.call(name, ...args)` for subsequent invocations and `await session.dispatch(id, value)` for application events. Use JavaScript `BigInt` for Wasm i64 parameters. Match the number of arguments to the exported function's signature.
- **Track progress.** Pass `onProgress` to `run` to observe `compile` or `load` followed by `run`. The returned promise resolves once the entry call finishes.
- **Cancel or stop.** Pass `signal: controller.signal` from an `AbortController` to `compile` or `run` so a Stop button can call `controller.abort()` even before a session is ready. Call `session.stop()` when finished. Terminating the execution Worker interrupts busy Wasm code and drops all instances in that session.

Serve the distribution together over HTTPS or localhost. Source builds use `DecompressionStream` for gzip. Allow same-origin Workers and Wasm execution under the page's content security policy. Worker separation keeps the UI responsive. Running untrusted inputs still requires an isolation policy.

## 5. How host and guest linking works

The host and every guest have separate Wasm instances. All instances refer to one `WebAssembly.Memory` and one `WebAssembly.Table`. The host owns the allocator and GC. Load only trusted scripts because all participants have write access to the same memory.

| Stage | Implementation |
|---|---|
| Build the host | The `go2wasm.link` custom section holds ABI v4, the Go import path, public function, method, type, constant and variable declarations, and a contract fingerprint. |
| Build the guest | Type check against the saved contract. The Go import path defaults to `host` and can be set with `-hostpath` or `engine.HostPath`. The Wasm import namespace remains `host`. |
| Load | Check the contract and resolve imports. Each guest receives its own globals, event queue and table slots. Global addresses are relative to that guest's base. |
| Call | A direct method call passes the receiver first. Interface calls look up a method handle by ID, validate the slot and instance generation and use `call_indirect`. |
| Unload | Unlink the guest’s channel waiters and clear its queue, table entries and static root, then collect. Objects still reachable from the host or another guest survive. Stale callbacks trap after slot reuse. |

Large shared hosts can store the symbol, type and suspension tables as gzip-compressed JSON in the base64 `tablesGzip` field. Package declarations and the contract ID remain directly readable. The Go linker expands the tables before verifying the fingerprint. Ship the matching `web/javascript.js` with a browser host that uses `syscall/js`. Its loader uses `DecompressionStream` for packed tables and also accepts the original plain tables.

**Preparing a reusable browser compiler.** For a running multi-package host, call `exec.Context.Prepare` once when opening the editor. The host records the explicit `-share` arguments in the optional `roots` field. The larger `paths` list also includes transitive dependencies. The compiler decodes the root declarations, indexes host symbols and looks up method records for exported concrete types. The host already contains the executable implementations. Older manifests without `roots` load declarations on demand.

Each `CompileFile` or `CompileFiles` call reads the current imports and completes any additional host declarations it needs. A new SSA program owns each guest's type checks, generic instances, promoted receiver paths and generated code. A failed edit can be followed by a corrected build in the same context. Replacing the running host requires a new context. Measure preparation separately from source generation, compilation and instantiation.

The compiler resolves static host pointers and folds constant type initializers into the data segment before packing it. Wasm startup restores the original bytes before any Go package initialization. When scratch space would exceed the configured memory limit, the compiler emits the original segment.

**Rebuild both host and guest when upgrading from ABI v1, v2 or v3.** Body-only changes preserve the ABI v4 contract. Existing standalone Wasm files do not require a rebuild. Named types exposed in public host declarations must be defined in the host package. Direct references to named types in other source packages are unsupported.

### Expose one package from a larger application

`CompileHost` exposes the entry package. When the host also has application code for a browser or another embedding environment, use `CompileHostPackage` to select a direct or transitive import. For example, an application that imports `example.org/stage` can keep its browser entry points separate from the API that scripts import.

```go
const path = "example.org/stage"
builder := go2wasm.New()
builder.Packages = map[string]map[string][]byte{path: stageFiles}
host, err := builder.CompileHostPackage(appFiles, path)
if err != nil {
    return err
}
guest, err := go2wasm.New().CompileGuest(scriptFiles, host)
```

The application and scripts share the same initialized package state. The application’s exported functions remain callable as Wasm exports and must have distinct names from the selected package’s functions. Only the selected package determines the guest declarations, fingerprint and public callback order. Existing guests built against that package can load unchanged when its API and table layout match. Compile guests without a source override for the selected path so they use the host declarations.

Guests can use the selected package's exported constants and variables directly. Constants retain their Go types and exact values. A variable access calls a host address accessor and reads or writes the original storage in shared memory. Taking its address, assigning a slice or interface, and storing a guest allocation preserve ordinary Go behavior. The host initializes this storage once, and reachable allocations survive guest unloading and garbage collection. These accessors leave the public callback table order unchanged.

Exported constants and variables now participate in the contract fingerprint. Rebuild hosts and guests for packages that expose these declarations when upgrading from a compiler that omitted them. Contracts containing only functions and types retain their existing ABI. Other dependency packages compiled separately into a guest still have separate initialization and globals. Sharing several original packages requires further linker support, described in [the SPX architecture review](spx-host-guest-review.md).

### How a callback waits for an event

1. The application assigns each event a `uint32` ID and a `float64` value. The built-in package `github.com/go-wyvern/go2wasm/event` provides `Once(id, f)` for one-shot subscriptions, `On(id, f)` for recurring subscriptions and `Wait(id)` for suspension. The host and each guest have separate queues.
2. `Dispatch(ctx, id, value)` advances the chosen instance. Matching callbacks execute serially. Registrations made during dispatch take effect on subsequent events.
3. The compiler splits basic blocks before calls that can suspend. At `Wait`, the runtime saves a resume position and local values at each depth and returns control to the caller. The queue keeps saved frames, closures and captures reachable through the heap.
4. A matching event restores the call chain. `Wait` returns the dispatched value without repeating earlier side effects. Completed one-shot handlers leave the queue. Unloading the guest cancels its pending tasks.

### Event delivery and channel wakeups

A host method called by a guest registers work on the guest’s queue. `host.Dispatch` advances the host’s own queue. The SDK accepts any finite `float64` event value, including negative numbers. Calling `event.Wait` outside a scheduled task or handler traps.

A dispatch begins with a snapshot of the queue. It runs matching handlers, tasks awaiting this event and ready goroutines. If channel waits remain, the scheduler can take up to 1,024 additional turns on this queue to advance communication. These turns do not deliver the event again. For example, a task blocked in `event.Wait(42)` still needs event 42. A task blocked in `<-ch` needs a send or close. Both save their call chains across suspension. The turn limit cannot interrupt a running task that never yields.

The Go tooling declarations in `event/event.go` describe the scheduler API. go2wasm lowers these calls to the shared runtime. Direct calls in a program built by the standard Go compiler will panic.

### Read the score over two frames with the SDK

Build the CLI from the repository root as shown in section 6, then compile `examples/events`. Its host package `example.org/stage` assigns ID `0` to startup and ID `1` to frames, with elapsed seconds as the value. `Stage.OnStart` wraps `event.Once(0, f)`. `Stage.WaitNextFrame` wraps `event.Wait(1)`. The guest calls both host methods directly.

```sh
./go2wasm build -buildmode=host -hostpath example.org/stage -o stage.wasm ./examples/events/host
./go2wasm build -buildmode=guest -host stage.wasm -o script.wasm ./examples/events/guest
./go2wasm run -host stage.wasm -func Setup -event 0 -event 1=0.016 -event 1=0.012 script.wasm 5
```

`Setup(5)` registers a closure and returns the predicted score of `15`, which the CLI prints. To observe the actual score, keep the instance alive and read `Value` between events. A fresh host starts at `0`. The startup handler calls `Stage.Add` through the `scorer` interface, scores 5 points and waits for ID `1`. On the first frame it adds a 10-point bonus computed by the local package `example.org/script/rules` and returns. The score stays at `15` on the second frame because the one-shot handler has finished.

Import `context`, `fmt` and `github.com/go-wyvern/go2wasm` in Go. Pass the contents of `stage.wasm` and `script.wasm` to `play` in that order.

```go
func play(ctx context.Context, stage, script []byte) error {
    host, err := go2wasm.New().NewHost(ctx, stage)
    if err != nil {
        return err
    }
    defer host.Close(ctx)
    guest, err := host.Load(ctx, script)
    if err != nil {
        return err
    }
    defer guest.Close(ctx)
    if _, err := guest.Call(ctx, "Setup", 5); err != nil {
        return err
    }
    steps := []struct {
        id    uint32
        value float64
    }{
        {0, 0},
        {1, 0.016},
        {1, 0.012},
    }
    for _, step := range steps {
        if err := guest.Dispatch(ctx, step.id, step.value); err != nil {
            return err
        }
        score, err := guest.Call(ctx, "Value")
        if err != nil {
            return err
        }
        fmt.Println(score[0]) // 5, 15, 15
    }
    return nil
}
```

### Compile a host and guest in the browser

Run this in the playground console. `mode: "host"` builds a host with a custom import path. Passing the host bytes to `run` selects guest compilation. Both instances live in the same execution Worker, so the guest can call a host function when its event arrives.

```js
const sdk = await import("./go2wasm.js")
const host = await sdk.compile({
  mode: "host",
  hostPath: "example.org/numbers",
  files: {"host.go": `package numbers
func Twice(x int32) int32 { return 2 * x }`}
})
const guest = await sdk.run({
  host,
  files: {"main.go": `package main
import "example.org/numbers"
import "github.com/go-wyvern/go2wasm/event"
var total int32
func main() {
    event.Once(42, func() { total = numbers.Twice(21) })
}
func Total() int32 { return total }`}
})
try {
  await guest.dispatch(42, 0)
  console.log(await guest.call("Total"))  // 42
} finally {
  guest.stop()
}
```

To produce guest bytes without running the program, use `await sdk.compile({mode: "guest", host, files})` with the script's files. Save both modules and pass `host` and `wasm` to `sdk.run` to skip both builds. Each run creates a new host and guest group. To keep a host alive across guest replacements, use the direct WebAssembly example below.

### Run the score example directly in the browser

Serve `stage.wasm` and `script.wasm` from the score example over HTTP and run this in a browser console or module script. Each `__go2wasm_dispatch` corresponds to one `guest.Dispatch` above. An application can dispatch from a timer, an input event or a browser frame callback.

```js
async function openModule(file, imports = {}) {
  const bytes = await (await fetch(file)).arrayBuffer()
  const {instance} = await WebAssembly.instantiate(bytes, imports)
  return instance.exports
}
const stage = await openModule("stage.wasm")
const script = await openModule("script.wasm", {host: stage})
script.Setup(5)
for (const [id, value] of [[0, 0], [1, 0.016], [1, 0.012]]) {
  script.__go2wasm_dispatch(id, value)
  console.log(script.Value()) // 5, 15, 15
}
script.__go2wasm_close()
```

### Replace one of two scripts

The separate `examples/link` example uses two guests and one host. Build `host.wasm` and `guest.wasm` with the linking commands in section 6. Run this in a fresh page.

```js
const load = async file => WebAssembly.compile(
  await (await fetch(file)).arrayBuffer()
)
const host = new WebAssembly.Instance(await load("host.wasm")).exports
const script = await load("guest.wasm")
const attach = () => new WebAssembly.Instance(script, {host}).exports

const a = attach()
const b = attach()
console.log(a.memory === b.memory && b.memory === host.memory) // true
console.log(a.__indirect_function_table === host.__indirect_function_table) // true
console.log(a.Step(5), b.Step(5)) // 11 21
a.__go2wasm_close()
const replacement = attach()
console.log(replacement.Step(1), b.Step(1), host.Total()) // 23 26 12
replacement.__go2wasm_close()
b.__go2wasm_close()
```

### Limits and lifecycle

- The host and its guests share a 256 MiB linear memory limit by default. `Engine.MaxMemoryPages` selects an explicit maximum up to 1 GiB in 64 KiB pages; the host contract fingerprints the limit and guests import the same maximum. The function table has 64 groups of 256 slots by default. Each guest uses one group with 255 usable slots. The host owns the first group and reserves more contiguous groups as needed for public functions, methods and internal callbacks. A host with 256 callbacks occupies two groups, leaving room for 62 simultaneous guests. At least one group must remain available for a guest.
- Build both sides with a compiler built using `go build -tags go2wasm_wide ./cmd/go2wasm` for 4,096 slots per group and 4,095 usable slots per guest. This reserves 262,144 entries in the shared table. The two table layouts cannot be linked together.
- The Go SDK serializes calls, loading and unloading. Incompatible imports leave the existing host usable. A trap or interruption during execution closes the group. In a browser, discard the group after a trap.
- The Go SDK reuses the last detached VM for identical bytes, allocates fresh globals and repeats initialization. wazero 1.10.1 retains references to table participants. Reloading different binaries can increase Go process memory until the host closes. Linear memory figures exclude engine overhead.

## 6. Verification strategy

- Build with cgo disabled. Compile with no tools on the subprocess search path. The compiler must not invoke Go, LLVM, LLD or an external assembler.
- Compare native Go results with a pure Go Wasm engine and a JavaScript WebAssembly engine. Check the import table and exported functions.
- Test a saved file after the Go source has changed, plus invalid modules, missing exports and unsupported source constructs.
- Measure compilation and engine startup separately. Small scalar examples establish correctness and a baseline for future comparisons.

With Go 1.26 or later, clone the repository and run the example.

```sh
git clone https://github.com/go-wyvern/go2wasm.git
cd go2wasm
CGO_ENABLED=0 go build -o go2wasm ./cmd/go2wasm
./go2wasm build -o calc.wasm ./examples/standalone
./go2wasm run -func SumSquares calc.wasm 10   # 385
./go2wasm run -func Fib calc.wasm 10          # 55
./go2wasm build -o memory.wasm ./examples/memory
./go2wasm run -func Simulate memory.wasm 10    # 102256
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -v -count=1 -run 'Test(GC|Memory)' . ./examples/memory
CGO_ENABLED=0 go test -run '^$' -bench . -count=3 ./examples/standalone
```

### 6.3 Channel checks

[Run Pipeline](https://go-wyvern.github.io/go2wasm/play/?example=channels) and compare it with the CLI using the same `examples/channels/main.go`. The example test compares the Wasm result with native Go. `web/go2wasm.test.mjs` checks repeated calls and a fresh browser context running saved bytes without fetching the compiler. `TestLinkChannelWake` exercises a guest waiting inside a host function, GC while suspended and cancellation on unload.

```sh
go test ./examples/channels
go test -run 'Test(CompileChannels|CompileSelect|Channel|LinkSharedChannel|LinkChannel)' .
./go2wasm run -func Pipeline ./examples/channels 4   # 30
./go2wasm build -o channels.wasm ./examples/channels
./go2wasm run -func Pipeline channels.wasm 10        # 385
```

### 6.2 Unwinding checks

[Open Timeout](https://go-wyvern.github.io/go2wasm/play/?example=unwind). When the input is `0`, a helper panics. The last registered function recovers and supplies `5`. The first multiplies by `1000`, producing `5000`. For `2`, a normal return gives `2000`. The browser and CLI share `examples/unwind/main.go`.

```sh
go test ./examples/unwind
go test -run 'Test(CompileDefers|CompileRangeDefers|NestedPanic|PanicGC|RuntimeRecovery|LinkUnwind|LinkSuspendDuringUnwind)' .
go run ./cmd/go2wasm run -func Timeout ./examples/unwind 0
go run ./cmd/go2wasm build -o unwind.wasm ./examples/unwind
go run ./cmd/go2wasm run -func Timeout unwind.wasm 2
```

### 6.1 Language checks

The [playground](https://go-wyvern.github.io/go2wasm/play/?example=walk) and CLI use the same file, `examples/language/main.go`. One pass through the path moves 3 units horizontally and 1 vertically. After two passes the squared distance is `6² + 2² = 40`. Three passes give `90`. The test compares five inputs with native Go. The browser test also checks that loading saved Wasm skips compiler downloads.

```sh
go test ./examples/language
go run ./cmd/go2wasm run -func Walk ./examples/language 2
go run ./cmd/go2wasm build -o walk.wasm ./examples/language
go run ./cmd/go2wasm run -func Walk walk.wasm 3
```

### Phase 5 browser checks

Run the counter example above. Change the multiplier and run from source again. Confirm that the new result changes while running the previously saved bytes still gives the original result. The web build also produces `web/dist/calc.wasm`. To verify the prebuilt path, open the locally served page in a fresh browser profile, disable the network cache and run this in the browser console.

```js
const {run} = await import("./go2wasm.js")
const session = await run({wasm: "./calc.wasm", entry: "SumSquares", args: [10]})
console.log(session.result) // 385
session.stop()
```

The network log should show no requests for `compiler.worker.js`, `wasm_exec.js` or `compiler.wasm.gz`. After `stop()`, check that the execution Worker exits before restarting.

For automated checks, run `npm install --no-save --no-package-lock playwright-core`, set `CHROME_PATH` to the Chrome executable and run `node web/go2wasm.test.mjs web/dist` from the repository root.

### Phase 4 suspension and resumption tests

Section 5 walks through a visible score change. `TestLinkSuspend` exercises nested cross-module calls, GC between two waits, unloading while suspended and reloading. `TestLinkGoTasks` covers interface methods, closures, nested launches and waits for distinct event IDs. With Node.js installed, the second command exercises the JavaScript WebAssembly engine.

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^TestLink(Suspend|GoTasks)$' .
GOOS=js GOARCH=wasm go test -count=1 -v -run '^TestLinkWebAssemblyEvents' -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" .
```

### Phase 3 linking example

In `examples/link`, one host owns the shared counter and each guest counts its own calls. The two `go.mod` files allow native Go checks. The guest compiler needs only the guest sources and host binary.

```sh
./go2wasm build -buildmode=host -o host.wasm ./examples/link/host
./go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
./go2wasm run -host host.wasm -func Step guest.wasm 5  # 11
CGO_ENABLED=0 go test -count=1 -v -run '^TestLink' .
GOOS=js GOARCH=wasm go test -count=1 -v -run '^TestLink' -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" .
```

The original phase 3 build with ABI v1 produced a 5,912-byte host and a 1,159-byte guest. Chrome 159 assigned slots 257 and 513 to the two scripts. The second still called back after the first unloaded. Only the host slots remained after both unloaded. Linear memory stayed at 320 KiB through another 100 load, run and unload cycles.

A separate SDK test triggered 300 collections over 100 reloads and left zero live heap blocks. Other cases cover layout mismatches, missing imports, stale callbacks and the lifetime of cross-module pointers.

### Phase 2 memory example

`examples/memory` compiled to **5,563 bytes** with zero imports. It replaces eight arrays per step and retains only the last element of each array through a pointer in a slice of records. `Simulate(10)` returned `102256` in the CLI and Chrome 159.

| Scenario | Observation |
|---|---|
| Chrome 159, 400 calls cycling through `Simulate(0/4/8/10)` on one instance | 2,200 collections, 21,589 blocks reclaimed, linear memory steady at 320 KiB. |
| wazero, three calls allocating 1.5 MiB of buffers in total | 24 automatic collections, 384 KiB of linear memory after both the first and last calls. |
| Drop the global root of a two-node cycle and collect | Zero live blocks. |
| Call `At(-1)` and `At(2)` on a slice of length two and capacity four | Both trap at the length check. |

Memory figures describe this module's linear memory only. They exclude compiler and browser overhead. With Node.js installed, run the compiler in a JavaScript engine and reproduce the 400 calls.

```sh
GOOS=js GOARCH=wasm go test -count=1 -v -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./examples/memory
```

### Phase 1 scalar baseline

The phase 1 example produced **288 bytes** and required zero imports. The CLI and Chrome 159 ran the same saved file. These are medians of three native Go benchmark runs on an Apple M5 with Go 1.27.1 and cgo disabled.

| Operation | Time per iteration |
|---|---:|
| Compile source in memory, including parsing and SSA | 28.34 µs |
| Start a fresh interpreter, validate, instantiate and close | 14.36 µs |
| Validate, instantiate and close in an existing interpreter | 14.21 µs |
| Invoke `SumSquares(10)` on an already loaded instance | 1.61 µs |

Each row is an independent measurement. Startup includes instantiation. These figures exclude CLI process startup, browser downloads and application loading. They describe this four-function example only.
