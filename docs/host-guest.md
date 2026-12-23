---
---
# Host and guest modules

<!-- guide-body -->

A host keeps Go packages and their state alive. A guest contains the code that can change between runs. Start with the repository’s [shared counter](https://github.com/go-wyvern/go2wasm/tree/main/examples/link), then replace the guest while the counter remains in memory.

## Build and run a linked pair {#link}

Follow the [CLI setup](usage.html#quickstart). Run these commands from the go2wasm repository root with `go2wasm` on your path.

```sh
go2wasm build -buildmode=host -o host.wasm ./examples/link/host
go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
go2wasm run -host host.wasm -func Step guest.wasm 5  # 11
go2wasm run -host host.wasm -func Step ./examples/link/guest 5  # 11
```

`examples/link/host` owns one `*Counter`. Its `Apply` function passes the pointer and an integer to a callback. The guest imports `"host"`, the default path for a host built from its entry package. The compiler reads the public declarations from `host.wasm` while compiling that import.

```go
package main

import "host"

var calls int32

func advance(c *host.Counter, delta int32) int32 {
	c.Total += delta
	calls++
	return 2*c.Total + calls
}

func Step(delta int32) int32 { return host.Apply(advance, delta) }
func main() { Step(5) }
```

`Step(5)` calls `host.Apply`. The host calls `advance` through the shared function table. It adds five to the counter and increments the guest’s `calls`. The result is `2 × 5 + 1 = 11`. Each CLI invocation starts a fresh host, so both commands return 11. The last command compiles directly from source.

## Share multiple Go packages {#packages}

Use `-hostpath example.org/stage` to give the host entry package a different import path. If an application imports the packages that guests should use, select them with repeated `-share` flags. These options are mutually exclusive.

In an empty directory, create two small packages. The blank imports make both reachable from the application. The guest uses ordinary Go imports. Only the host needs the package sources.

```sh
mkdir -p app/price app/tax
echo 'module example.org/shop' > app/go.mod
cat > app/price/price.go <<'GO'
package price
func Base() int32 { return 40 }
GO
cat > app/tax/tax.go <<'GO'
package tax
func Add(n int32) int32 { return n + 2 }
GO
cat > app/main.go <<'GO'
package main
import (
    _ "example.org/shop/price"
    _ "example.org/shop/tax"
)
func main() {}
GO
cat > invoice.go <<'GO'
package main
import (
    "example.org/shop/price"
    "example.org/shop/tax"
)
func Total() int32 { return tax.Add(price.Base()) }
func main() {}
GO

go2wasm build -buildmode=host -o shop.wasm \
    -share example.org/shop/price -share example.org/shop/tax ./app
go2wasm build -buildmode=guest -host shop.wasm -o invoice.wasm invoice.go
go2wasm run -host shop.wasm -func Total invoice.wasm  # 42
```

The first shared path is the primary import. The host also supplies transitive package dependencies and their type information. Keep those import paths out of the guest’s source overrides. If you change the shared API or a runtime layout, rebuild the guests against the new host.

In the Go SDK, use `CompileHost` with `HostPath` for the entry package, or `CompileHostPackages` for imported packages. In the following fragment, `app`, `price`, `tax` and `invoice` are filename-to-source maps for the four packages above. Each has type `map[string][]byte`.

```go
builder := go2wasm.New()
builder.Packages = map[string]map[string][]byte{
    "example.org/shop/price": price,
    "example.org/shop/tax": tax,
}
hostBytes, err := builder.CompileHostPackages(app,
    "example.org/shop/price", "example.org/shop/tax")
if err != nil { panic(err) }

compiler := go2wasm.New()
build, err := compiler.PrepareGuests(hostBytes)
if err != nil { panic(err) }
guestBytes, err := build(invoice)
if err != nil { panic(err) }
fmt.Println(len(guestBytes))
```

Keep `build` while the dependencies stay fixed. Pass a new file map on each edit. The compiler reuses prepared declarations and type information. Each guest still gets its own type checking, SSA and generated code. For a single project use `compiler.CompileGuest(invoice, hostBytes)`.

## Inspect the Wasm layout {#layout}

Both files are WebAssembly modules. The following diagram follows a call from the counter example. The memory and table imports refer to the very same objects that the host exports.

```text
host.wasm                          guest.wasm
┌─────────────────────┐            ┌──────────────────────┐
│ Apply, Total        │ ◀── call ──│ Step                 │
│ Counter, Go runtime │            │ advance, calls       │
│ memory              │ ◀─ import ─│ host.memory          │
│ function table      │ ◀─ import ─│ table                │
│ go2wasm.link        │            │ go2wasm.link         │
└─────────────────────┘            └──────────────────────┘
          └────────── callback through table ──▶ advance
```

| Resource | Host | Guest |
| --- | --- | --- |
| Code and data | Shared package implementations and package state | Project functions, private globals and literals |
| Linear memory | Allocator, Go heap, garbage collector and scheduler | Uses the shared address space, including the same `*Counter` |
| Function table | Holds indirect call targets | Supplies callback targets such as `advance` |
| `go2wasm.link` | ABI version, fingerprint, Go declarations, symbols and types | Expected ABI identity used when loading |

Save this as `inspect.cjs` beside the two Wasm files and run `node inspect.cjs`. The custom section count is one in each file. For this guest, the non-function imports are `host.memory` and `host.__indirect_function_table`.

```js
const fs = require('node:fs')
for (const file of ['host.wasm', 'guest.wasm']) {
  const mod = new WebAssembly.Module(fs.readFileSync(file))
  console.log(file, WebAssembly.Module.customSections(mod, 'go2wasm.link').length)
  console.table(WebAssembly.Module.imports(mod).filter(i => i.kind !== 'function'))
}
```

The loader checks the link contract before guest initialization. A mismatched fingerprint requires a new guest build. Modules in a group can access shared memory, so load only mutually trusted code.

## Keep the host and replace a guest {#lifetime}

Use the `host.wasm` and `guest.wasm` from the first example. From the repository root, save this Go file outside the module as `/tmp/counter-demo.go` and run `go run /tmp/counter-demo.go`.

```go
package main

import (
    "context"
    "fmt"
    "os"

    "github.com/go-wyvern/go2wasm"
)

func must[T any](value T, err error) T {
    if err != nil { panic(err) }
    return value
}

func main() {
    ctx := context.Background()
    e := go2wasm.New()
    hostBytes := must(os.ReadFile("host.wasm"))
    guestBytes := must(os.ReadFile("guest.wasm"))
    host := must(e.NewHost(ctx, hostBytes))
    defer host.Close(ctx)

    first := must(host.Load(ctx, guestBytes))
    fmt.Println(must(first.Call(ctx, "Step", 5))[0]) // 11
    fmt.Println(must(first.Call(ctx, "Step", 5))[0]) // 22
    if err := first.Close(ctx); err != nil { panic(err) }

    next := must(host.Load(ctx, guestBytes))
    fmt.Println(must(next.Call(ctx, "Step", 5))[0]) // 31
    fmt.Println(must(host.Call(ctx, "Total"))[0])   // 15
}
```

The first two calls return `11` and `22`. Loading a replacement gives the guest a fresh `calls` variable, while the host’s counter reaches 15. The third call returns `2 × 15 + 1 = 31`. `Total` returns `15`. Close the host to release the whole group. Calls within one group are serialized. After a Wasm trap, discard the group.

If the compiler runs inside the browser host itself, `exec.NewContext(compiler)` in the js/wasm build binds to that running host. Call `Prepare()` once during initialization. For each edit call `CompileFile`, then `Instantiate`, `Run` and `Close` on the resulting instance as appropriate. Precompiled guest bytes can go directly to `Instantiate`.

## Dispatch events to a guest {#events}

These commands use the repository’s [event example](https://github.com/go-wyvern/go2wasm/tree/main/examples/events). The stage uses a named entry package. `Setup(5)` registers a callback and returns the expected score. Event 0 starts it. Event 1 resumes it with a positive time step.

```sh
go2wasm build -buildmode=host -hostpath example.org/stage \
    -o stage.wasm ./examples/events/host
go2wasm build -buildmode=guest -host stage.wasm \
    -o script.wasm ./examples/events/guest
go2wasm run -host stage.wasm -event 0 -event 1=0.016 -func Setup script.wasm 5  # 15
```

The printed `15` is the return value of `Setup`. To inspect the actual running score in Go, call `guest.Dispatch(ctx, 0, 0)`, then `guest.Dispatch(ctx, 1, 0.016)` and read `guest.Call(ctx, "Value")`. The application defines the event IDs.
