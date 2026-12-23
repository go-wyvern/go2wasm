---
---
# Using go2wasm

<!-- guide-body -->

Build a small module once and call its exported functions from a terminal, a Go program or a browser. The examples use Go 1.26 or later and a POSIX shell.

## Build your first module {#quickstart}

Install the command, then create a working directory. If you set `GOBIN`, add that directory to your path instead.

```sh
go install github.com/go-wyvern/go2wasm/cmd/go2wasm@main
export PATH="$(go env GOPATH)/bin:$PATH"
mkdir -p wasm-demo
cd wasm-demo
cat > add.go <<'GO'
package calc
func Add(a, b int32) int32 { return a + b }
GO
go2wasm run -func Add add.go 2 3  # 5
```

`run` compiles the file, instantiates the module and calls `Add`. With no `-func` the entry point is `main`. The `calc` package has no `main`, so select the exported function explicitly.

## Compile once from the command line {#cli}

```sh
go2wasm build -o add.wasm add.go
go2wasm run -func Add add.wasm 2 3  # 5
go2wasm run -func Add add.wasm 4 3  # 7
```

The second and third commands load the same bytes into fresh instances. Changing arguments needs no rebuild. Pass integer arguments after the file. Results are printed as unsigned Wasm bits. Use the SDK to keep a linked host alive between calls.

From a repository checkout, try the standalone program and a goroutine pipeline. Keep the checkout for the [host and guest walkthrough](host-guest.html#link).

```sh
git clone https://github.com/go-wyvern/go2wasm.git
cd go2wasm
CGO_ENABLED=0 go build -o go2wasm ./cmd/go2wasm
./go2wasm build -o calc.wasm ./examples/standalone
./go2wasm run -func Fib calc.wasm 10            # 55
./go2wasm run -func Pipeline ./examples/channels 4  # 30
```

A directory build selects files for `js/wasm` with cgo disabled. Use `-tags` to set build tags. The default resolver looks for local packages offline. For standalone and host builds, `-mod=readonly` uses `go list` and may fetch modules. Use `-mod=vendor` to build from a vendor directory.

## Embed the compiler in Go {#sdk}

In a new directory, initialize a module and add the SDK. Save the following program as `main.go`, then run `go run .`. It writes `add.wasm` and prints `5` and `7` on separate lines.

```sh
go mod init example.org/embed
go get github.com/go-wyvern/go2wasm@main
```

```go
package main

import (
    "context"
    "fmt"
    "os"

    "github.com/go-wyvern/go2wasm"
)

func main() {
    e := go2wasm.New()
    src := "package calc\nfunc Add(a,b int32) int32 { return a+b }"
    wasm, err := e.Compile("add.go", []byte(src))
    if err != nil { panic(err) }
    if err := os.WriteFile("add.wasm", wasm, 0644); err != nil { panic(err) }

    for _, a := range []uint64{2, 4} {
        values, err := e.Call(context.Background(), wasm, "Add", a, 3)
        if err != nil { panic(err) }
        fmt.Println(values[0]) // 5, 7
    }
}
```

`Compile` returns a `[]byte`. To skip compilation on the next launch, use `os.ReadFile("add.wasm")` and pass those bytes to `Call`. Use `Run` for a program whose entry is `main`. To capture printed output, set `e.Output = os.Stdout`.

For one package spread across files, use `e.CompileFiles(files)`. Keys are filenames and values are Go source bytes. Select files for the target before calling the SDK. Supply additional imports in `e.Packages`, a map from import paths to filename maps. For packages with persistent state, see [sharing dependencies](host-guest.html#packages).

## Run in a browser Worker {#browser}

Open the [playground](https://go-wyvern.github.io/go2wasm/play/) and run this JavaScript in its developer console. The module URL is relative to that page.

```js
const { run } = await import('./go2wasm.js')
const files = {
  'add.go': 'package calc; func Add(a,b int32) int32 { return a+b }'
}
const first = await run({ files, entry: 'Add', args: [2, 3] })
console.log(first.result) // 5
const wasm = first.wasm
first.stop()

const second = await run({ wasm, entry: 'Add', args: [4, 3] })
console.log(second.result) // 7
second.stop()
```

The first call compiles source in a Worker, then executes the resulting module in a separate Worker. The second call accepts the saved bytes and runs without the compiler. Call `stop()` when the session is no longer needed.

To serve your own playground, run these commands from the repository root, then open [localhost:8080](http://localhost:8080/).

```sh
sh web/build.sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory web/dist
```
