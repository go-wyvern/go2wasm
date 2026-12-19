---
---
# go2wasm design

[Overview](../README.md) · [Use cases](use-cases.md) · [Architecture](architecture.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/design.md)

<!-- guide-body -->

**Design proposal.** The CLI, SDK and module contract are open for discussion. The first milestone targets import-free standalone modules only.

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

The **frontend** uses `go/parser`, `go/types` and `golang.org/x/tools/go/ssa`. A set of files represents a single package after file selection. A future package resolver supplies dependency types and available symbols. The SDK should work without access to a local Go module cache.

The **backend** maps SSA values to Wasm parameters, locals and the operand stack. An initial implementation can dispatch basic blocks using `loop`, `block` and `br_table`, with parallel Phi assignments on incoming edges. Straight-line functions can emit instructions directly. Measurements will guide further control flow restructuring.

The **binary encoder** writes type, function, export and code sections. Modules that depend on external services also need imports. Some Go operations, such as large shifts and overflowing signed division, require explicit handling. The compiler should report the source location and reason when it cannot preserve semantics.

The **execution adapter** consumes Wasm bytes. A desktop application can embed a pure Go engine. A browser can use its built-in WebAssembly API. Each engine decides how to interpret or compile Wasm instructions. SDK operations handle validation, instantiation and entry point selection.

## 3. Two execution models and three build modes

| Build mode | Contents | Requirements |
|---|---|---|
| `standalone` | The program and any runtime support it needs. Scalar instructions suffice for the first milestone. | A Wasm engine. The initial subset has no imports. |
| `host` | Long-lived services, runtime support and an explicit export contract. | Instantiate the host before loading a compatible guest. |
| `guest` | Script logic and imports from the host. | A host that satisfies the required contract. |

The host and guest are separate Wasm instances. The guest imports the host's memory and function table according to their contract. Both can reference the same memory object without using cross-thread shared memory. The host must reserve distinct data regions and table slots for each guest.

### The host contract

A host build would create a versioned manifest. Guest compilation needs Go package declarations, exported symbols and type layouts. Loading a guest requires checking actual imports, calling conventions and runtime versions. The third milestone will evaluate an embedded custom section and a separately distributed manifest.

- Report missing symbols, mismatched signatures and incompatible ABI versions before executing guest code. Filenames alone cannot establish compatibility.
- Start with value parameters. Heap sharing requires rules for allocation, GC roots, ownership and the lifetime of references across modules.
- Before unloading, stop new calls and settle outstanding callbacks. Release references and table slots only when no active code can still use them.
- Shared writable memory assumes mutual trust. Third-party code calls for separate memory, limited imports, execution budgets and an interruptible environment.

## 4. CLI and SDK

The following commands sketch the proposed interface. The example directories refer to the caller's projects.

```sh
go2wasm build -o calc.wasm ./calc
go2wasm run -func SumSquares calc.wasm 10
go2wasm run ./app

go2wasm build -buildmode=host -o host.wasm ./host
go2wasm build -buildmode=guest -host host.wasm -o plugin.wasm ./plugin
go2wasm run -host host.wasm plugin.wasm
```

The default build mode is `standalone`. At build time, `-host` identifies the contract. At run time, it identifies the host to instantiate. The CLI handles file selection and arguments, then delegates to the root Go package.

| Proposed SDK API | Responsibility |
|---|---|
| `go2wasm.New(options...)` | Select target, build mode, package resolver and execution environment. Default to standalone. |
| `engine.Compile(filename, src)` | Compile a single Go file and return Wasm bytes or an error. |
| `engine.CompileFiles(files)` | Compile a `map[string][]byte` of Go files as one package with the same output format. |
| `engine.Run(module)` | Invoke the entry point, initially the exported `main` function. |
| `engine.Call(ctx, module, name, args...)` | Call a named export, allow cancellation and return results or an error. |

Callers can persist the bytes returned by either compile operation and pass them directly to `Run` or `Call`. Persistent event handlers will need a separate instance handle with an explicit lifetime so that the compiler never owns live application state.

## 5. Browser execution and caching

| Input | Compilation | Execution |
|---|---|---|
| Source files | Compile in a Worker, transfer the module bytes and optionally terminate the Worker. | Validate and load on the main thread or in an execution Worker. |
| Precompiled module | Skip the compiler download. | Validate and load the same binary format. |
| Incompatible precompiled guest | Return an error by default. The application may explicitly rebuild from source. | Do not start the incompatible guest. |

Applications that cache compiled output should include selected sources, compiler version, target options, dependency fingerprints and host contract in the cache key. A runtime asset affects the key only if it participates in code generation. Stopping an instance need not discard its saved module.

## 6. Initial bounds and open questions

The first target is wasm32 with a proposed 32-bit `int` and `uint`. Prefer explicit widths at exported boundaries. Start with booleans, 32-bit and 64-bit integers and floats, branches, loops, recursion and static calls. Export public Go functions and the `main` entry point of a main package.

Package imports, global initialization, heap-backed structures, a full standard library, concurrency, host linking and a general Go runtime are outside the first milestone. Expand the supported subset using differential tests against native Go and independent Wasm engines.

Open questions include manifest packaging, object representation across modules, callback suspension and resumption, execution budgets and acceptable browser compiler size. Compatibility with artifacts from other compilers needs separate interoperability tests.
