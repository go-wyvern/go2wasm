---
---
# go2wasm design

[Overview](../README.md) · [Use cases](use-cases.md) · [Architecture](architecture.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/design.md)

<!-- guide-body -->

**Phase 3 supports standalone execution and dynamic host/guest linking.** The compiler and generated code run in browsers. Worker packaging and incremental builds remain planned.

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

The **backend** maps SSA values to Wasm parameters, locals and the operand stack. The compiler dispatches basic blocks using `loop`, `block` and `br_table`, with parallel Phi assignments on incoming edges. Straight-line functions can emit instructions directly. Measurements will guide further control flow restructuring.

The **binary encoder** writes type, function, export and code sections, adding memory and start sections when needed. Modules that depend on external services also need imports. Some Go operations, such as large shifts and overflowing signed division, require explicit handling. The compiler should report the source location and reason when it cannot preserve semantics.

The **execution adapter** consumes Wasm bytes. A desktop application can embed a pure Go engine. A browser can use its built-in WebAssembly API. Each engine decides how to interpret or compile Wasm instructions. SDK operations handle validation, instantiation and entry point selection.

## 3. Two execution models and three build modes

| Build mode | Contents | Requirements |
|---|---|---|
| `standalone` | The program with allocation and GC support when needed. | A Wasm engine. The import table is empty. |
| `host` | Long-lived services, runtime support and an explicit export contract. | Instantiate the host before loading a compatible guest. |
| `guest` | Script logic and imports from the host. | A host that satisfies the required contract. |

The host and guest are separate Wasm instances. The guest imports the host's memory and function table according to their contract. Both can reference the same memory object without using cross-thread shared memory. The host must reserve distinct data regions and table slots for each guest.

### The host contract

A host carries a `go2wasm.link` custom section containing exported signatures, reachable type declarations, an ABI version and a fingerprint. The guest frontend reads this section to type check `import "host"`. It needs only `host.wasm` and skips compilation of the host, allocator and collector.

Changing function bodies preserves the contract. Signatures, field layouts and the ABI version must agree. The SDK checks the contract and resolves imports before guest initialization. A fingerprint in the actual import name enforces the same pairing in browser engines.

Pointers and slices refer to the same linear memory on both sides. Guests may pass named package functions for synchronous callbacks through the shared table. Detachment removes table entries and static roots before collecting. Shared write access requires mutually trusted modules.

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
```

The default build mode is `standalone`. At build time, `-host` identifies the contract. At run time, it identifies the host to instantiate. The CLI handles file selection and arguments, then delegates to the root Go package.

| Current SDK API | Responsibility |
|---|---|
| `go2wasm.New()` | Create a compiler and runner. |
| `engine.Compile(filename, src)` | Compile a single Go file and return Wasm bytes or an error. |
| `engine.CompileFiles(files)` | Compile a `map[string][]byte` of Go files as one package with the same output format. |
| `engine.Run(module)` | Invoke the standalone module’s exported `main`. |
| `engine.Call(ctx, module, name, args...)` | Call a named export, allow cancellation and return results or an error. |
| `engine.CompileHost(files)` | Build a host with an embedded contract. |
| `engine.CompileGuest(files, hostBytes)` | Compile a script against a saved host. |
| `engine.NewHost(ctx, hostBytes)` | Start a persistent host. |
| `host.Load(ctx, guestBytes)` | Attach one script and return a separate guest handle. |
| `host.Call` and `guest.Call` | Invoke an export with `ctx, name, args...` and retain state. |
| `guest.Close(ctx)` and `host.Close(ctx)` | Unload one script or close the entire group. |

Persist the bytes returned by compilation. Use `Run` or `Call` for standalone modules. Linked programs start at `NewHost` and `Load`. Keep the host alive while replacing a guest.

## 5. Browser execution and caching

| Input | Compilation | Execution |
|---|---|---|
| Source files | Compile in a Worker, transfer the module bytes and optionally terminate the Worker. | Validate and load on the main thread or in an execution Worker. |
| Precompiled module | Skip the compiler download. | Validate and load the same binary format. |
| Incompatible precompiled guest | Return an error by default. The application may explicitly rebuild from source. | Do not start the incompatible guest. |

Applications that cache compiled output should include selected sources, compiler version, target options, dependency fingerprints and host contract in the cache key. A runtime asset affects the key only if it participates in code generation. Stopping an instance need not discard its saved module.

## 6. Current limits and open questions

The target is wasm32 with 32-bit `int`, `uint`, `uintptr` and pointers. One package can use globals, `init`, static calls, multiple results, arrays, structs, pointers and slices. The module exports public functions and the `main` entry point. Each standalone SDK call creates a fresh instance. Prefer fixed-width scalars at the boundary.

All modes support `runtime.GC()`. Guests also support `import "host"`. Collection runs automatically. Callbacks currently support synchronous package functions. General imports, methods, closures, concurrency, suspension and incremental builds remain future work.

Third-party Wasm requires separate ABI and interoperability checks.
