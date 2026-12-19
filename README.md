# go2wasm

[简体中文](readme_zh.md) · [Documentation](https://go-wyvern.github.io/go2wasm/)

go2wasm is a pure Go compiler, CLI and SDK that translates Go SSA directly to WebAssembly. Run the same Wasm bytes in a Go application or a browser. Compilation uses Go libraries and requires no LLVM, LLD, Binaryen, cgo or subprocess toolchain.

**Phase 3 prototype.** Choose a standalone module for an independent calculation. For a scriptable application, keep the services in a host and load trusted scripts as guests. The host and its guests share linear memory, a function table and one garbage collector.

## Try a standalone module

Use Go 1.26 or later. From the repository root, build the CLI and try both source and saved modules.

```sh
CGO_ENABLED=0 go build -o go2wasm ./cmd/go2wasm
./go2wasm run -func SumSquares ./examples/standalone 10   # 385
./go2wasm build -o calc.wasm ./examples/standalone
./go2wasm run -func Fib calc.wasm 10                      # 55
./go2wasm build -o memory.wasm ./examples/memory
./go2wasm run -func Simulate memory.wasm 10               # 102256
```

The [scalar example](examples/standalone/main.go) exports `SumSquares`, `Fib` and `main`. The [memory example](examples/memory/main.go) retains pointers into arrays through a slice of records and calls `runtime.GC()` at each step. Standalone modules include their own allocator and collector when needed.

The CLI accepts a Go source file or directory. The default entry point is `main`. Arguments use integer bit patterns. Results are printed as unsigned decimals.

## Link a host and guest

Build the [host](examples/link/host) once. The [guest](examples/link/guest) uses `import "host"` to call its exported functions. Compiling the guest reads the interface from the host binary. You can distribute a new guest independently while the contract stays compatible.

```sh
./go2wasm build -buildmode=host -o host.wasm ./examples/link/host
./go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
./go2wasm run -host host.wasm -func Step guest.wasm 5              # 11
./go2wasm run -host host.wasm -func Step ./examples/link/guest 5   # 11
```

Each CLI run creates a fresh host. Use the SDK to keep host state across calls or load multiple guests. The shared function table lets the host call named package functions passed by a guest.

## Use the SDK

Pass each package as filenames mapped to Go source bytes. With the example above, the first call to `Step(5)` returns `11`.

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

- **To reuse a build**, save the bytes from `CompileHost` and `CompileGuest`. To run them later, start at `NewHost` and `host.Load`.
- **To manage a live instance**, call host exports with `host.Call(ctx, name, args...)`. Use `guest.Close(ctx)` to unload one script before loading a replacement. `host.Close(ctx)` releases the entire group.
- **Load only trusted guests** into a shared host. Calls within a group are serialized. After a Wasm trap, discard the whole group. Use scalar arguments and results at SDK boundaries. Raw offsets are valid only within the same live memory and do not keep objects alive.
- **For standalone modules**, use `e.Compile(filename, src)` or `e.CompileFiles(files)`. Pass the resulting bytes to `e.Run(module)` or `e.Call(ctx, module, name, args...)`. Each invocation creates a fresh instance.

A host supports up to 63 simultaneous guests with 255 function slots per module. The SDK reinitializes the most recently detached instance when reloading identical bytes. wazero can retain references to different module instances for the table’s lifetime. Close the host at the end of the session.

## Supported Go subset

- One package per module, globals, `init`, direct calls, recursion, branches, loops and multiple results.
- Booleans, 32-bit `int`, `uint` and `uintptr`, signed and unsigned integers of all standard widths, and 32/64-bit floats. Conversions between integers and floats remain unsupported.
- Pointers, arrays, structs and slices with `new`, `make`, `len`, `cap`, `append`, `copy` and `clear`. Invalid indices and nil dereferences trap.
- Guests can use exported functions and associated types from `host`. All modes support `runtime.GC()`. Automatic collection requires no import. The conservative, non-moving collector may retain extra objects.
- General package imports, strings, maps, methods, interfaces, goroutines and incremental compilation remain future work.

## Verify

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -run '^$' -bench . -benchmem ./examples/standalone
```

With Node.js installed, compile the test harness to Wasm and run the examples in JavaScript.

```sh
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" -v . ./examples/...
```

## Guides

[Use cases](docs/use-cases.md) · [Design](docs/design.md) · [Architecture](docs/architecture.md) · [Roadmap](docs/roadmap.md)

When reporting a problem, include a small Go program, the target environment and any APIs the program expects from its host.
