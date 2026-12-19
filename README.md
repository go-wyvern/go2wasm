# go2wasm

A pure Go compiler and SDK that turns Go SSA directly into WebAssembly.

[Project website](https://go-wyvern.github.io/go2wasm/) · [中文站点](https://go-wyvern.github.io/go2wasm/zh-CN/)

**Phase 1 prototype.** Compile a scalar subset of Go into an import-free Wasm module. Run it with the Go SDK or load the saved bytes directly in a WebAssembly engine. The compiler uses Go libraries with no LLVM, LLD, Binaryen, cgo or subprocess toolchain.

**中文** · 第一阶段已支持从 Go SSA 直接生成独立 Wasm 模块。可从[架构设计和运行示例](docs/zh-CN/architecture.md)开始，再阅读[应用场景](docs/zh-CN/use-cases.md)、[技术设计](docs/zh-CN/design.md)和[开发路线](docs/zh-CN/roadmap.md)。

## Try the CLI

Use Go 1.26 or later. From the repository root, build the CLI once, then try both source and saved-module execution.

```sh
CGO_ENABLED=0 go build -o go2wasm ./cmd/go2wasm
./go2wasm run -func SumSquares ./examples/standalone 10   # 385
./go2wasm build -o calc.wasm ./examples/standalone
./go2wasm run -func Fib calc.wasm 10                     # 55
./go2wasm run calc.wasm                                 # calls main
```

The [example](examples/standalone/main.go) exports `SumSquares`, `Fib` and `main`. Its private helper stays inside the module. The CLI accepts a single Go file or a directory. The default entry point is `main`. Arguments use integer bit patterns and results are printed as unsigned decimals.

## Use the SDK

```go
import (
    "context"
    "fmt"

    "github.com/go-wyvern/go2wasm"
)

func calculate(ctx context.Context) error {
    e := go2wasm.New()
    module, err := e.Compile("calc.go", []byte(`package calc
        func Add(x, y int32) int32 { return x + y }`))
    if err != nil {
        return err
    }
    result, err := e.Call(ctx, module, "Add", 20, 22)
    if err != nil {
        return err
    }
    fmt.Println(result[0]) // 42
    return nil
}
```

Use `CompileFiles(map[string][]byte)` for a package split across files. Save the returned bytes as a `.wasm` file and pass them to `Run` or `Call` later. Each invocation starts with a fresh instance.

## Supported subset

- One package, direct calls, recursion, branches, loops and zero or one result per function.
- Booleans, 32-bit `int` and `uint`, explicit 32/64-bit integers and floats. Conversions between integer and floating-point values are outside this subset.
- No package imports, global variables, heap-backed data, strings, methods, interfaces or goroutines. Division by zero and negative shift counts trap.
- Only `standalone` is implemented. The host/guest ABI and incremental compilation are future work.

## Verify

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -run '^$' -bench . -benchmem ./examples/standalone
```

With Node.js available, the following optional test runs the Go compiler library itself in Wasm. It compares the emitted bytes in both wazero and the JavaScript WebAssembly engine against the Go implementation.

```sh
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./examples/standalone
```

## Guides

| Guide | English | 简体中文 |
|---|---|---|
| Choose a deployment model | [Use cases](docs/use-cases.md) | [应用场景](docs/zh-CN/use-cases.md) |
| Follow source through compilation and execution | [Design](docs/design.md) | [技术设计](docs/zh-CN/design.md) |
| Navigate packages and their responsibilities | [Architecture](docs/architecture.md) | [架构设计](docs/zh-CN/architecture.md) |
| See the scope and acceptance criteria | [Roadmap](docs/roadmap.md) | [开发路线](docs/zh-CN/roadmap.md) |

Feedback is especially useful if it includes a small Go program, the target environment, and the APIs the program needs from its host.
