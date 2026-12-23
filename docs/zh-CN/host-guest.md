---
---
# Host 与 Guest 模块

<!-- guide-body -->

Host 持有长期使用的 Go 包和状态。Guest 放需要反复替换的代码。下面从仓库里的[共享计数器](https://github.com/go-wyvern/go2wasm/tree/main/examples/link)开始，逐步验证替换 Guest 后计数器如何保留。

## 构建并运行两个模块 {#link}

按[命令行指南](usage.html#quickstart)安装 `go2wasm` 并加入 PATH，在 go2wasm 仓库根目录执行以下命令。

```sh
go2wasm build -buildmode=host -o host.wasm ./examples/link/host
go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
go2wasm run -host host.wasm -func Step guest.wasm 5  # 11
go2wasm run -host host.wasm -func Step ./examples/link/guest 5  # 11
```

`examples/link/host` 持有一个 `*Counter`。它的 `Apply` 函数将指针和整数传给回调。Guest 用 `import "host"` 导入宿主入口包，这是默认路径。编译 Guest 时，编译器从 `host.wasm` 读取该包的公开声明。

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

`Step(5)` 调用 `host.Apply`，Host 再通过共享函数表调用 Guest 的 `advance`。回调给计数器加 5，将 Guest 内部的 `calls` 加 1，得到 `2 × 5 + 1 = 11`。每次执行 CLI 都创建新 Host，所以两条运行命令都返回 11。最后一条命令直接从源码编译 Guest。

## 共享多个 Go 包 {#packages}

要给 Host 入口包指定导入路径，用 `-hostpath example.org/stage`。如果希望 Guest 直接使用应用已经导入的包，用多个 `-share` 指定这些依赖。两种选项互斥。

在空目录中创建两个小包。应用用空导入把它们纳入依赖图。Guest 仍按原始路径导入，只有构建 Host 时需要这两个包的源码。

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

第一个 `-share` 路径是主导入路径。Host 还提供传递依赖和对应的类型信息。编译 Guest 时，不要用另一份源码覆盖这些导入路径。共享 API 或运行时布局发生变化时，用新 Host 重新生成 Guest。

Go SDK 用 `CompileHost` 和 `HostPath` 暴露入口包，或用 `CompileHostPackages` 暴露已经导入的包。下面代码中的 `app`、`price`、`tax` 和 `invoice` 分别代表上面四个包的源码，类型都是 `map[string][]byte`，键为文件名。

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

依赖不变时可保留 `build`，每次修改后传入新的文件集合。编译器复用已准备好的依赖声明和类型信息，仍对每份 Guest 源码执行类型检查、构建 SSA 并生成代码。只编译一次时可以直接调用 `compiler.CompileGuest(invoice, hostBytes)`。

## 查看 Wasm 模块布局 {#layout}

两个文件都是 WebAssembly 模块。下图沿用计数器示例。Guest 导入的内存和函数表，就是 Host 导出的同一个内存对象和函数表对象。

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

| 资源 | Host | Guest |
| --- | --- | --- |
| 代码和数据 | 依赖包实现与包级状态 | 项目函数、私有全局变量与字面量 |
| 线性内存 | 分配器、Go 堆、垃圾回收器和调度器 | 访问同一地址空间，包括同一个 `*Counter` |
| 函数表 | 保存间接调用的目标 | 提供 `advance` 等回调入口 |
| `go2wasm.link` | ABI 版本、指纹、Go 声明、符号和类型信息 | 加载时要匹配的 ABI 标识 |

把下面代码保存到两个 Wasm 文件旁边的 `inspect.cjs`，执行 `node inspect.cjs`。每个模块都有一个 `go2wasm.link` 自定义段。这个 Guest 的非函数导入是 `host.memory` 和 `host.__indirect_function_table`。

```js
const fs = require('node:fs')
for (const file of ['host.wasm', 'guest.wasm']) {
  const mod = new WebAssembly.Module(fs.readFileSync(file))
  console.log(file, WebAssembly.Module.customSections(mod, 'go2wasm.link').length)
  console.table(WebAssembly.Module.imports(mod).filter(i => i.kind !== 'function'))
}
```

加载器在初始化 Guest 前检查链接约定。如果指纹不一致，需使用对应的 Host 重建 Guest。同一组模块可以访问共享内存，只应加载彼此信任的代码。

## 保留 Host 并替换 Guest {#lifetime}

使用第一节生成的 `host.wasm` 和 `guest.wasm`。将下面的 Go 文件保存到仓库外的 `/tmp/counter-demo.go`，在仓库根目录运行 `go run /tmp/counter-demo.go`。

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

前两次返回 `11` 和 `22`。替换 Guest 后，它的 `calls` 重新计数，Host 的累计值继续增长到 15。第三次调用返回 `2 × 15 + 1 = 31`，`Total` 返回 `15`。关闭 Host 会释放整组模块。同组调用串行执行，出现 Wasm 陷阱后应丢弃整组实例。

如果编译器本身就在浏览器的 Wasm Host 里运行，js/wasm 版本的 `exec.NewContext(compiler)` 会绑定当前 Host。初始化时调用一次 `Prepare()`。每次编辑后调用上下文的 `CompileFile` 和 `Instantiate`，再对实例调用 `Run`、`Close`。已有预编译 Guest 字节时可直接调用 `Instantiate`。

## 向 Guest 分发事件 {#events}

以下命令使用仓库的[事件示例](https://github.com/go-wyvern/go2wasm/tree/main/examples/events)，给舞台入口包指定路径。`Setup(5)` 注册回调并返回预期分数。事件 0 启动回调，事件 1 传入正的时间步长，让回调继续执行。

```sh
go2wasm build -buildmode=host -hostpath example.org/stage \
    -o stage.wasm ./examples/events/host
go2wasm build -buildmode=guest -host stage.wasm \
    -o script.wasm ./examples/events/guest
go2wasm run -host stage.wasm -event 0 -event 1=0.016 -func Setup script.wasm 5  # 15
```

命令打印的 `15` 是 `Setup` 的返回值。若要在 Go 中查看实际分数，先调用 `guest.Dispatch(ctx, 0, 0)` 和 `guest.Dispatch(ctx, 1, 0.016)`，再通过 `guest.Call(ctx, "Value")` 读取结果。事件编号由应用定义。
