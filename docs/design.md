---
---
# go2wasm design

[Overview](../README.md) · [Use cases](use-cases.md) · [Architecture](architecture.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/design.md)

<!-- guide-body -->

**Phase 6.4 bundles portable library sources and adds reproducible compatibility checks.** The [standard library example](https://go-wyvern.github.io/go2wasm/play/?example=stdlib) uses `slices`, `strconv`, `math` and `fmt`. The [compatibility report](compatibility.md) separates import checks, exported names and execution tests.

**Phase 6.3 adds channels and `select` to the cooperative scheduler.** In [Pipeline](https://go-wyvern.github.io/go2wasm/play/?example=channels) a goroutine receives work and returns results through a buffered channel. The compiled Wasm includes the scheduler, so the program runs without external events. The browser builds and executes in separate Workers. Saved modules skip compilation. Rebuild linked hosts and guests together for ABI v4.

## 1. The problem

An application wants to run Go source while editing and load a saved module after deployment. Some applications need only an independent calculation. Others have many scripts sharing the same services. Both workflows should use the same Go frontend, Wasm emitter and execution API.

Three constraints guide the design.

1. **An embeddable compiler.** Building the compiler should require only the Go toolchain and pure Go modules. Compiling user code should require no subprocesses, LLVM, LLD, Binaryen, cgo or external assembler.
2. **Reusable output.** Compilation returns standard Wasm bytes. A new process or page can load the file with a compatible engine and import contract.
3. **Application-owned inputs.** The SDK accepts selected Go sources and explicit compilation options. Language translation, project discovery, assets, caching policy and UI stay with the caller.

## 2. From source to execution

<!-- flow-start -->

```mermaid
flowchart TD
    A[Go files] --> B[Parse and type check]
    B --> C[Go SSA]
    C --> D[Lower types, calls and control flow]
    D --> E[Encode WebAssembly]
    E --> F[Module bytes]
    G[Precompiled .wasm] --> F
    F --> H[Validate module and import contract]
    H --> I[Browser WebAssembly engine or pure Go engine]
    I --> J[Instantiate and call]
```

<!-- flow-end -->

The **frontend** uses `go/parser`, `go/types` and `golang.org/x/tools/go/ssa`. The CLI resolves local imports offline. SDK callers supply selected sources through `engine.Packages`, keyed first by import path and then by filename. Both paths follow imports from the entry package. A shared dependency is checked once per compilation and initialized once per instance.

The **backend** maps SSA values to Wasm parameters, locals and the operand stack. The compiler dispatches basic blocks using `loop`, `block` and `br_table`, with parallel Phi assignments on incoming edges. Straight-line functions can emit instructions directly. Measurements will guide further control flow restructuring.

The **binary encoder** writes type, function, export and code sections, adding memory and start sections when needed. Modules that depend on external services also need imports. Some Go operations, such as large shifts and overflowing signed division, require explicit handling. The compiler should report the source location and reason when it cannot preserve semantics.

The **execution adapter** consumes Wasm bytes. A desktop application can embed a pure Go engine. A browser can use its built-in WebAssembly API. Each engine decides how to interpret or compile Wasm instructions. SDK operations handle validation, instantiation and entry point selection.

## 3. Two execution models and three build modes

| Build mode | Contents | Requirements |
|---|---|---|
| `standalone` | The program with allocation and GC support when needed. | A Wasm engine. Modules using `syscall/js` or a mounted GOROOT also need the matching host services. |
| `host` | Long-lived services, runtime support and an explicit export contract. | Instantiate the host before loading a compatible guest. Hosts using `syscall/js` require a JavaScript bridge. |
| `guest` | Script logic and imports from the host. | A host that satisfies the required contract. |

The host and guest are separate Wasm instances. The guest imports the host's memory and function table according to their contract. Both can reference the same memory object without using cross-thread shared memory. The host must reserve distinct data regions and table slots for each guest.

### The host contract

The host's `go2wasm.link` custom section carries its Go import path, public functions, methods and type declarations, ABI version and fingerprint. The default path is `"host"`. Build the host with `-hostpath example.org/stage` or `engine.HostPath = "example.org/stage"` to let scripts `import "example.org/stage"` using the declared package name `stage`. The browser's Wasm import namespace remains `host`.

Guest compilation reads the declarations from the host binary and reuses its allocator and collector. Body-only changes preserve the contract. Changes to the path, public declarations, field layout or ABI version require rebuilding dependent scripts. The SDK checks compatibility and resolves imports before guest initialization. The browser also resolves a Wasm import named with the contract fingerprint.

### The application drives events

The compiler provides declarations and runtime support for the virtual package `github.com/go-wyvern/go2wasm/event`. Applications choose what each `uint32` event ID and finite `float64` value mean. For example, an event can represent a timer, a queue notification or a new frame.

- `event.Once(id, f)` registers a handler for the first matching event.
- `event.On(id, f)` registers a recurring handler. A suspended invocation cannot be entered a second time.
- `event.Wait(id)` suspends execution until the matching event arrives, then returns the dispatched value. The application advances the selected instance with `Dispatch(ctx, id, value)`.

A host method called by a guest schedules work on that guest’s queue. `Dispatch` runs a snapshot of matching handlers and ready tasks. If channel waits remain, the scheduler can take additional turns to let tasks communicate.

In `examples/events` the host chooses ID `0` for startup and ID `1` for a frame. `Stage.OnStart` wraps `event.Once(0, f)` and `Stage.WaitNextFrame` wraps `event.Wait(1)`. These methods and the choice of seconds as the unit belong to the example host.

`guest.Close(ctx)` removes that script’s channel waiters, subscriptions, table entries and global root before collection. Objects still reachable from the host or another guest survive. Shared write access requires mutually trusted modules.

### Channels coordinate goroutines

A `go f(args)` statement evaluates the function, receiver and arguments immediately and queues the call. Senders and receivers can rendezvous on an unbuffered channel or exchange values through a FIFO buffer. A blocking `select` waits on its enabled cases. Once one succeeds, the runtime removes the others. A `default` case lets a caller keep going when no communication is ready.

A synchronous call blocked on a channel runs ready tasks in the same queue. If none remain and the call is still blocked, it traps. To wait for an external event across calls, use a scheduled task or event handler. `runtime.Gosched()` yields voluntarily. Only one task runs at a time, so a long computation that never yields can block the group.

## 4. CLI and SDK

Run these examples from the repository root. Each CLI run starts a fresh instance.

```sh
CGO_ENABLED=0 go build -o go2wasm ./cmd/go2wasm
./go2wasm build -o calc.wasm ./examples/standalone
./go2wasm run -func SumSquares calc.wasm 10
./go2wasm run ./examples/standalone
./go2wasm build -o memory.wasm ./examples/memory
./go2wasm run -func Simulate memory.wasm 10  # 102256

./go2wasm build -buildmode=host -o host.wasm ./examples/link/host
./go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
./go2wasm run -host host.wasm -func Step guest.wasm 5  # 11

./go2wasm build -buildmode=host -hostpath example.org/stage -o stage.wasm ./examples/events/host
./go2wasm build -buildmode=guest -host stage.wasm -o script.wasm ./examples/events/guest
./go2wasm run -host stage.wasm -func Setup -event 0 -event 1=0.016 -event 1=0.012 script.wasm 5  # 15
```

The default build mode is `standalone`. At build time `-host` supplies the contract. At run time it selects the host to instantiate. The last command calls `Setup(5)` and then dispatches three events in argument order. The bare `-event 0` supplies zero. The two ID `1` events carry 0.016 and 0.012. The CLI prints the predicted score returned by `Setup`. The SDK and browser examples in the architecture guide read the actual score after each dispatch.

| Go SDK API | Responsibility |
|---|---|
| `go2wasm.New()` | Create a compiler and runner. |
| `engine.Compile(filename, src)` | Compile a single Go file and return Wasm bytes or an error. |
| `engine.CompileFiles(files)` | Compile a `map[string][]byte` of Go files as one package with the same output format. |
| `engine.Run(module)` | Invoke the standalone module’s exported `main`. |
| `engine.Call(ctx, module, name, args...)` | Call a named export, allow cancellation and return results or an error. |
| `engine.Packages` | Supply dependency sources as a `map[string]map[string][]byte`. |
| `engine.HostPath` | Set the Go import path before compiling a host. |
| `go2wasm.HostImportPath(hostBytes)` | Read the Go import path from a saved host. |
| `engine.CompileHost(files)` | Build a host with an embedded contract. |
| `engine.CompileHostPackages(files, paths...)` | Share imported packages with guests through Go export data. The first package is the primary import. |
| `engine.PortableGuestArgs` | Opt in for generated code that assumes wider integers. Direct literal arguments outside wasm32 int range are clamped for int parameters or preserved as int64 for empty interfaces. Default Go overflow checks remain enabled otherwise. |
| `engine.CompileGuest(files, hostBytes)` | Compile a script against a saved host. |
| `engine.NewHost(ctx, hostBytes)` | Start a persistent host. |
| `host.Load(ctx, guestBytes)` | Attach one script and return a separate guest handle. |
| `host.Call` and `guest.Call` | Invoke an export with `ctx, name, args...` and retain state. |
| `host.Dispatch(ctx, id, value)` | Deliver an event to the host's handlers and waiting tasks. |
| `guest.Dispatch(ctx, id, value)` | Deliver an event to one guest independently of other guests. |
| `guest.Close(ctx)` and `host.Close(ctx)` | Unload one script or close the entire group. |

Persist the bytes returned by compilation. Use `Run` or `Call` for standalone modules. Linked programs start at `NewHost` and `Load`. Keep the host alive while replacing a guest.

## 5. Browser execution and caching

The JavaScript SDK in `web/go2wasm.js` exposes `compile` and `run`. A caller selects the input for each invocation. Both paths use the browser’s WebAssembly engine. See the [architecture guide](architecture.md) for runnable examples.

| Input to `run` | Compilation | Execution |
|---|---|---|
| `files` and optional `packages` | A one-shot Worker loads the compiler, builds the program, transfers its bytes and exits. | A fresh execution Worker loads the bytes and calls the chosen entry point. |
| `wasm`, with or without source | Skip the compiler Worker and all its downloads. | Load the supplied bytes or fetch the specified URL. |
| Invalid `wasm` or incompatible guest | No automatic rebuild. | Reject the request. Omit `wasm` to retry from source. |

For a script, supply the host module via `host`. The execution Worker creates the host and guest together. They share runtime state within this session. The compiler heap belongs to a different Worker and has no role in execution.

`run` returns a session after the entry point finishes. Use `call` and `dispatch` to continue working with the same instance. Use `stop()` to terminate it, or pass an `AbortSignal` to cancel pending work. A new `run` starts with fresh state.

`compile` returns only a `Uint8Array`. The same bytes are available as `session.wasm` after compiling and running. The application controls persistence. A cache key should cover the selected sources, compiler version, target options, dependency fingerprints and host contract. Change the key for an asset only if that asset participates in code generation.

## 6. Current limits and open questions

The target is wasm32 with 32-bit `int`, `uint`, `uintptr` and pointers. Each standalone Go SDK call creates a fresh instance. Prefer fixed-width scalars at that boundary. Linked modules can share pointers, slices and objects captured by closures. Numeric offsets retained by an external caller do not keep objects alive.

Collection runs automatically or via `runtime.GC()`. The compiler handles a subset of Go. Define named types exposed in the host API in the host package itself. Dependencies must be available offline and the full standard library is outside this subset. Event handlers run cooperatively. Host declarations must use concrete signatures. Preemption and incremental builds remain open. Unsupported code produces a build error. No fallback compiler is invoked.

Third-party Wasm requires separate ABI and interoperability checks.
