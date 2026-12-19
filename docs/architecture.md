---
---
# Architecture

[Overview](../README.md) · [Design](design.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/architecture.md)

<!-- guide-body -->

The root Go package owns the public API. The CLI is one client of that API. **Wasm bytes are the boundary between compilation and execution.** A program can compile a module, save it, and run it in another process without the original Go sources.

## 1. Package map

Seven internal packages support standalone modules and dynamic linking.

```text
go2wasm/
├── go2wasm.go          Engine and New
├── compile.go          Compile, CompileFiles, CompileHost, CompileGuest
├── link.go             host and guest instance lifecycle
├── run.go              Run and Call
├── cmd/go2wasm/        CLI entry point, file selection and output
├── internal/
│   ├── abi/            wasm32 sizes, alignment and field offsets
│   ├── linker/         versioned contracts and compatibility checks
│   ├── runtime/        allocator, GC and slice operations compiled to Wasm
│   ├── frontend/       Go sources → typed Go SSA
│   ├── codegen/        SSA functions → Wasm functions
│   ├── wasm/           module model, opcodes and binary encoding
│   └── engine/         execution of existing Wasm bytes
├── examples/
│   ├── link/           shared counter and script callbacks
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
| `wasm.Encode` | Wasm module model | A Wasm binary |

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
3. The initial allocation budget is 64 KiB. The next allocation after exhaustion triggers collection. Subsequent budgets track live block bytes with a 64 KiB minimum. Programs can also use `import "runtime"` to call `runtime.GC()`, the standalone runtime import.
4. The collector synchronously marks reachable objects, sweeps unreachable objects including cycles and coalesces adjacent free blocks. Live addresses remain stable. Freed storage is reusable. The linear memory itself never shrinks.

Conservative scanning can retain an object when an integer resembles an address. A local slot can also retain an object until overwritten or until its function returns. The module exports `memory` for inspection. A numeric offset held externally does not root an object. It is valid only in its original instance while the object remains live.

### Calling the module

The SDK uses a pure Go engine through `internal/engine`. Each standalone call creates a fresh instance. `Run` invokes `main`. `Call` invokes a named function with a context and raw Wasm values. The low 32 bits carry i32 and f32 values. Use Go's `math.Float32bits` or `math.Float64bits` for floating-point arguments.

An external engine can instantiate the same file directly. The browser interop test passes the emitted bytes to the JavaScript WebAssembly API. It exercises the format independently of the SDK runner.

## 5. How host and guest linking works

The host and every guest have separate Wasm instances. All instances refer to one `WebAssembly.Memory` and one `WebAssembly.Table`. The host owns the allocator and GC. Load only trusted scripts because all participants have write access to the same memory.

| Stage | Implementation |
|---|---|
| Build the host | `internal/frontend` extracts public functions and associated types. `internal/linker` defines ABI v1. A `go2wasm.link` custom section carries the version, declarations and fingerprint. |
| Build the guest | Read the contract from `host.wasm` to type check `import "host"`. Code generation imports the host functions and runtime directly. The host sources are unnecessary. |
| Load | Verify the ABI and resolve imports. Each guest receives a heap block for globals and a group of table slots. Guest global addresses are offsets from its own base. |
| Call back | Guests can pass package functions. The host checks the handle generation and slot, then invokes the typed function with `call_indirect`. Host-owned handles survive the guest that passed them. |
| Unload | Clear the guest slots and global root, then collect. Other guests and the host can keep objects alive. Stale guest callbacks trap even after their slots have been reused. |

The registry lives in the host’s static GC roots. All instances use the same shadow stack. A single interior pointer to a detached guest’s global variable keeps the containing block alive.

### Run directly in the browser

Build both files using section 6 and serve them from the same HTTP directory. Run this in a browser console or a module script.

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

- The group shares a 256 MiB linear memory limit. Up to 63 guests can run at once. Each module has 255 usable function slots, including public functions on the host. Callbacks support synchronous package functions.
- The SDK serializes calls, loading and unloading. Incompatible imports leave the existing host usable. A trap or interruption during execution closes the group. In a browser, discard the group after a trap.
- The SDK reuses the last detached VM for identical bytes, allocates fresh globals and repeats initialization. wazero 1.10.1 retains references to table participants. Reloading different binaries can increase Go process memory until the host closes. Linear memory figures exclude engine overhead.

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

### Phase 3 linking example

In `examples/link`, one host owns the shared counter and each guest counts its own calls. The two `go.mod` files allow native Go checks. The guest compiler needs only the guest sources and host binary.

```sh
./go2wasm build -buildmode=host -o host.wasm ./examples/link/host
./go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
./go2wasm run -host host.wasm -func Step guest.wasm 5  # 11
CGO_ENABLED=0 go test -count=1 -v -run '^TestLink' .
GOOS=js GOARCH=wasm go test -count=1 -v -run '^TestLink' -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" .
```

This build produced a 5,912-byte host and a 1,159-byte guest. Chrome 159 assigned slots 257 and 513 to the two scripts. The second still called back after the first unloaded. Only the host slots remained after both unloaded. Linear memory stayed at 320 KiB through another 100 load, run and unload cycles.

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
