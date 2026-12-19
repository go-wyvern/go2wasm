---
---
# Architecture

[Overview](../README.md) · [Design](design.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/architecture.md)

<!-- guide-body -->

The root Go package owns the public API. The CLI is one client of that API. **Wasm bytes are the boundary between compilation and execution.** A program can compile a module, save it, and run it in another process without the original Go sources.

## 1. Package map

Six internal packages implement standalone compilation and execution.

```text
go2wasm/
├── go2wasm.go          Engine and New
├── compile.go          Compile and CompileFiles
├── run.go              Run and Call
├── cmd/go2wasm/        CLI entry point, file selection and output
├── internal/
│   ├── abi/            wasm32 sizes, alignment and field offsets
│   ├── runtime/        allocator, GC and slice operations compiled to Wasm
│   ├── frontend/       Go sources → typed Go SSA
│   ├── codegen/        SSA functions → Wasm functions
│   ├── wasm/           module model, opcodes and binary encoding
│   └── engine/         execution of existing Wasm bytes
├── examples/
│   ├── memory/         interior pointers, slices, GC and bounds checks
│   └── standalone/     native Go and Wasm comparison
└── docs/               English and Chinese guides, GitHub Pages
```

Tests live beside the code they exercise. As the project grows, shared input programs belong in `testdata/`, performance workloads in `benchmark/`, and public examples in `examples/`. Compiler packages should never depend on a sample application.

## 2. Source selection and type checking

| Boundary | Input | Output |
|---|---|---|
| CLI or caller | File, directory or virtual files | Selected Go source bytes |
| `frontend.Build` | One package keyed by filename | An SSA package or diagnostics |
| `codegen.Lower` | Go SSA | Wasm functions, memory declaration and start entry |
| `wasm.Encode` | Wasm module model | A standalone Wasm binary |

The CLI selects directory inputs using js/wasm build constraints with cgo disabled. SDK callers select files themselves. Sorting filenames makes compilation independent of map iteration order.

The frontend uses `go/parser`, `go/types` and `golang.org/x/tools/go/ssa` in memory. The target uses 32-bit `int` and `uint`, including during constant checking. File selection and the target data model are separate decisions. Prefer explicit widths at module boundaries.

## 3. From SSA to bytes

The backend first assigns stable function indices so a call may refer to a later function or recurse. It then lowers each function separately. The current pipeline rebuilds the entire package on each compilation.

| File | Responsibility |
|---|---|
| `codegen/codegen.go` | Discover functions, assign indices and select exports. |
| `codegen/function.go` | Lower signatures, allocate locals and maintain GC roots. |
| `codegen/call.go` | Resolve static calls and runtime intrinsics. |
| `codegen/memory.go` and `slice.go` | Compute addresses, check bounds, load, store and slice values. |
| `codegen/equal.go` | Compare typed fields and elements, skipping padding. |
| `codegen/controlflow.go` | Lower branches, loops and Phi nodes. |
| `codegen/arithmetic.go` | Map typed operations to instructions and preserve Go edge cases. |
| `wasm/module.go` | Represent function signatures, locals, exports and instruction streams. |
| `wasm/opcode.go` | Define Wasm value types and instruction codes without importing Go SSA. |
| `wasm/encode.go` | Encode section lengths, integer immediates and the binary module. |

A straight-line function emits instructions directly. For a graph of basic blocks, a local holds the current block number and a `br_table` dispatches inside a loop. A branch copies the incoming values of its successor's Phi nodes in parallel. For example, `x, y = y, x` reads both old values before writing either local.

Go and Wasm differ on some integer operations. A large left shift must return zero instead of wrapping the shift count. Signed division of the minimum integer by minus one must return that minimum value. These decisions belong in code generation. The encoder only needs to understand Wasm.

## 4. Running a module

```text
Compile / CompileFiles → Wasm bytes → save for later
                             ↓
File or embedded bytes → Run / Call → engine → result or error
```

Standalone modules export public Go functions and the main package entry point. Their Wasm import table is empty. The scalar example needs no memory. For programs that need memory, the same Go SSA pipeline compiles the embedded `internal/runtime` sources. The compiler caches the resulting functions and includes them in the module. A Wasm start function initializes the heap, package variables and `init` functions once per instance.

### wasm32 layout

| Data | Representation |
|---|---|
| Pointer, `int`, `uint` and `uintptr` | Four bytes. Address zero denotes a nil pointer. |
| Arrays and structs | The element size is the array stride. Structs include field alignment and trailing padding with a maximum alignment of eight bytes. Assignment copies values. |
| Slice | A 12-byte header holds the data address, length and capacity. Copies share the backing array. |
| Linear memory | The first 256 bytes hold reserved zeros and metadata, followed by static data, a 256 KiB shadow stack and the heap. The instance limit is 256 MiB. |

Programs can allocate with `new` and `make` and manipulate slices with `append`, `copy` and `clear`. Growth copies existing elements. Overlapping copies use `memory.copy`. Nil dereferences, invalid indices and slice bounds, and exhausted memory cause Wasm traps. Discard an externally managed instance after a trap because normal stack cleanup can be interrupted.

### Object lifetime and collection

1. The allocator reuses free blocks first and grows memory in 64 KiB pages when necessary. It aligns each allocation to eight bytes and clears it before use.
2. Functions mirror reference locals on the shadow stack. The collector scans static data and active frames. A sorted block index maps an interior address back to its allocation. For example, retaining only `&buf[255]` after a function returns keeps the entire array alive.
3. The initial allocation budget is 64 KiB. The next allocation after exhaustion triggers collection. Subsequent budgets track live block bytes with a 64 KiB minimum. Programs can also use `import "runtime"` to call `runtime.GC()`, the sole supported import.
4. The collector synchronously marks reachable objects, sweeps unreachable objects including cycles and coalesces adjacent free blocks. Live addresses remain stable. Freed storage is reusable. The linear memory itself never shrinks.

Conservative scanning can retain an object when an integer resembles an address. A local slot can also retain an object until overwritten or until its function returns. The module exports `memory` for inspection. A numeric offset held externally does not root an object. It is valid only in its original instance while the object remains live.

### Calling the module

The SDK uses a pure Go engine through `internal/engine`. Each call creates a fresh instance. `Run` invokes `main`. `Call` invokes a named function with a context and raw Wasm values. The low 32 bits carry i32 and f32 values. Use Go's `math.Float32bits` or `math.Float64bits` for floating-point arguments.

An external engine can instantiate the same file directly. The browser interop test passes the emitted bytes to the JavaScript WebAssembly API. It exercises the format independently of the SDK runner.

## 5. Where future work belongs

| Package | Responsibility |
|---|---|
| `internal/abi` | Extend the layout with symbol names, calling conventions and versioned host contracts. |
| `internal/linker` | Resolve symbols, reserve memory and table ranges, and relocate guest references. |
| `internal/runtime` | Extend allocation and GC with scheduling and cross-module roots. |
| `internal/cache` | Track sources, compile options, dependencies and function invalidation. |

A standalone module carries its own required services. A host will export runtime services and application APIs. A compatible guest will import them and share the host's memory and function table. Shared writable memory assumes mutual trust. The runtime must keep cross-module references alive until callbacks finish and the guest can safely unload.

The runtime travels with the program or its host. The engine lives in the embedding environment. Keeping these responsibilities separate lets the same module run under different engines. Host and guest support, browser Workers and incremental builds are later milestones.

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
