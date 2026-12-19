---
---
# Architecture

[Overview](../README.md) · [Design](design.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/architecture.md)

<!-- guide-body -->

The root Go package owns the public API. The CLI is one client of that API. **Wasm bytes are the boundary between compilation and execution.** A program can compile a module, save it, and run it in another process without the original Go sources.

## 1. Package map

The first milestone uses four internal packages. We add the remaining directories when their contracts have a working implementation.

```text
go2wasm/
├── go2wasm.go          Engine and New
├── compile.go          Compile and CompileFiles
├── run.go              Run and Call
├── cmd/go2wasm/        CLI entry point, file selection and output
├── internal/
│   ├── frontend/       Go sources → typed Go SSA
│   ├── codegen/        SSA functions → Wasm functions
│   ├── wasm/           module model, opcodes and binary encoding
│   └── engine/         execution of existing Wasm bytes
├── examples/
│   └── standalone/     native Go and Wasm comparison
└── docs/               English and Chinese guides, GitHub Pages
```

Tests live beside the code they exercise. As the project grows, shared input programs belong in `testdata/`, performance workloads in `benchmark/`, and public examples in `examples/`. Compiler packages should never depend on a sample application.

## 2. Source selection and type checking

| Boundary | Input | Output |
|---|---|---|
| CLI or caller | File, directory or virtual files | Selected Go source bytes |
| `frontend.Build` | One package keyed by filename | An SSA package or diagnostics |
| `codegen.Lower` | Go SSA | Ordered Wasm functions |
| `wasm.Encode` | Function signatures, locals and bodies | A standalone Wasm binary |

The CLI selects directory inputs using js/wasm build constraints with cgo disabled. SDK callers select files themselves. Sorting filenames makes compilation independent of map iteration order.

The frontend uses `go/parser`, `go/types` and `golang.org/x/tools/go/ssa` in memory. The target uses 32-bit `int` and `uint`, including during constant checking. File selection and the target data model are separate decisions. Prefer explicit widths at module boundaries.

## 3. From SSA to bytes

The backend first assigns stable function indices so a call may refer to a later function or recurse. It then lowers each function separately. The initial pipeline rebuilds the entire package on each compilation.

| File | Responsibility |
|---|---|
| `codegen/codegen.go` | Discover functions, assign indices and select exports. |
| `codegen/function.go` | Lower signatures, allocate locals and handle calls. |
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

The standalone target exports public Go functions and the entry point of a main package. The initial subset requires no imports, heap or Go runtime. A Wasm execution engine is still required.

The SDK uses a pure Go engine through `internal/engine`. Each call creates a fresh instance. `Run` invokes `main`. `Call` invokes a named function with a context and raw Wasm values. The low 32 bits carry i32 and f32 values. Use Go's `math.Float32bits` or `math.Float64bits` for floating-point arguments.

An external engine can instantiate the same file directly. The browser interop test passes the emitted bytes to the JavaScript WebAssembly API. It exercises the format independently of the SDK runner.

## 5. Where future work belongs

| Planned package | Responsibility |
|---|---|
| `internal/abi` | Type layouts, symbol names, calling conventions and versioned host contracts. |
| `internal/linker` | Resolve symbols, reserve memory and table ranges, and relocate guest references. |
| `internal/runtime` | Provide compiled Go services such as allocation, GC and scheduling inside the module. |
| `internal/cache` | Track sources, compile options, dependencies and function invalidation. |

A standalone module will carry its own required services. A host will export runtime services and application APIs. A compatible guest will import them and share the host's memory and function table. Shared writable memory assumes mutual trust. The runtime must keep cross-module references alive until callbacks finish and the guest can safely unload.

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
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -run '^$' -bench . -count=3 ./examples/standalone
```

The phase 1 example produced **288 bytes** and required zero imports. The CLI and Chrome 159 ran the same saved file. These are medians of three native Go benchmark runs on an Apple M5 with Go 1.27.1 and cgo disabled.

| Operation | Time per iteration |
|---|---:|
| Compile source in memory, including parsing and SSA | 28.34 µs |
| Start a fresh interpreter, validate, instantiate and close | 14.36 µs |
| Validate, instantiate and close in an existing interpreter | 14.21 µs |
| Invoke `SumSquares(10)` on an already loaded instance | 1.61 µs |

Each row is an independent measurement. Startup includes instantiation. These figures exclude CLI process startup, browser downloads and application loading. They describe this four-function example only.
