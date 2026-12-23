# go2wasm

[![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-007D9C?logo=go&logoColor=white)](go.mod)
[![CI](https://img.shields.io/github/actions/workflow/status/go-wyvern/go2wasm/ci.yml?branch=main&label=CI&logo=github)](https://github.com/go-wyvern/go2wasm/actions/workflows/ci.yml?query=branch%3Amain)
[![Page](https://img.shields.io/github/actions/workflow/status/go-wyvern/go2wasm/pages.yml?branch=main&label=Page&logo=github)](https://github.com/go-wyvern/go2wasm/actions/workflows/pages.yml?query=branch%3Amain)
[![Codecov](https://codecov.io/gh/go-wyvern/go2wasm/branch/main/graph/badge.svg)](https://app.codecov.io/gh/go-wyvern/go2wasm)
[![wasm](https://img.shields.io/endpoint?url=https%3A%2F%2Fgo-wyvern.github.io%2Fgo2wasm-bench%2Fapi%2Fwasm.json)](https://go-wyvern.github.io/go2wasm-bench/?workload=run#trends)
[![benchmark](https://img.shields.io/endpoint?url=https%3A%2F%2Fgo-wyvern.github.io%2Fgo2wasm-bench%2Fapi%2Fbenchmark.json)](https://go-wyvern.github.io/go2wasm-bench/)
[![在线运行](https://img.shields.io/badge/Playground-Run%20Go-654FF0?logo=webassembly&logoColor=white)](https://go-wyvern.github.io/go2wasm/play/?lang=zh)

[English](README.md) · [中文文档](https://go-wyvern.github.io/go2wasm/zh-CN/)

go2wasm 是一个纯 Go 编译器，提供命令行工具和 SDK，能从 Go SSA 直接生成 WebAssembly。同一份 Wasm 文件可以在 Go 应用和浏览器中运行。编译过程只使用 Go 库，无需 LLVM、LLD、Binaryen、cgo 或外部编译进程。

[用 SPX 宿主试玩 54 款 Favorite 游戏](https://go-wyvern.github.io/go2wasm/zh-CN/showcase.html) · [官方测试和 Wasm 体积](https://go-wyvern.github.io/go2wasm-bench/?lang=zh) · [54 个 Favorite 游戏的编译与帧率对照](https://go-wyvern.github.io/go2wasm-bench/games.html?lang=zh)

打开[在线编辑器](https://go-wyvern.github.io/go2wasm/play/?lang=zh)，点击「运行」即可编译 Go 源码并执行。也可以[直接运行已经编译好的模块](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=wasm)。两条路径都在浏览器本地完成。

[试用标准库示例](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=stdlib)。`Score(7)` 用 `slices` 排序，打印均值 `5.75`，返回 `6`。离线 SDK 在 Go 1.26.0 的 176 个公开标准库包中通过了 160 个包的导入与初始化检查。[兼容性清单](docs/zh-CN/compatibility.md)列出具体 API 限制和 Go 官方样本结果。

试试[通道与 select 示例](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=channels)。一个 goroutine 从无缓冲通道接收数字，计算平方。调用方用 `select` 发送任务，同时从有缓冲通道收集结果。`Pipeline(4)` 返回 `30`，把参数改成 `10` 就能得到 `385`，无需重新编译。也可以试试[异常恢复](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=unwind)和[泛型与路径计数](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=walk)。

**从 ABI v1、v2 或 v3 升级时，请用同一版编译器重建宿主与脚本。** ABI v4 支持宿主和脚本共享调度器和通道操作。使用新增的运行时类型信息时，也请一起重建两个模块。旧版独立 Wasm 仍可直接运行。

## 在浏览器中运行

`SumSquares(10)` 的结果为 `385`。修改参数再运行时，编辑器复用上一次成功生成的 Wasm。编辑源码会让这份缓存失效。点击「下载 Wasm」可保存模块。用「打开文件」选择多个同一个包的 `.go` 文件或一个独立 `.wasm`。如果两者都有，编辑器会优先加载 Wasm。模块无效时会直接报错。

在本地启动编辑器需要 Go 1.26 或更高版本、POSIX shell、gzip 和一个静态文件服务器。在仓库根目录执行以下命令，然后访问 `http://localhost:8080/`。

```sh
sh web/build.sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory web/dist
```

在编辑器页面打开浏览器控制台，运行以下示例。第一次调用将源码交给编译 Worker。字节传回后编译 Worker 退出，浏览器创建独立的执行 Worker。第二次调用传入已保存的字节，直接启动新的执行实例。

```js
const { run } = await import('./go2wasm.js')
const files = { 'add.go': 'package calc; func Add(a, b int32) int32 { return a + b }' }
const first = await run({ files, entry: 'Add', args: [2, 3] })
console.log(first.result) // 5
const wasm = first.wasm
first.stop()

const next = await run({ wasm, entry: 'Add', args: [3, 4] })
console.log(next.result) // 7
next.stop()
```

通过 `AbortController` 的 `signal` 可中断正在编译或尚未返回的任务。需要保留实例状态时，调用 `session.call` 和 `session.dispatch`，结束时调用 `session.stop()`。多包、宿主与客体用法见[浏览器 SDK 文档](docs/zh-CN/architecture.md)。GitHub Actions 构建并发布编辑器，生成的 `web/dist/` 不纳入版本控制。

## 运行独立模块

使用 Go 1.26 或更高版本。在仓库根目录构建命令行工具，再分别尝试运行源码和预编译模块。

```sh
CGO_ENABLED=0 go build -o go2wasm ./cmd/go2wasm
./go2wasm run -func SumSquares ./examples/standalone 10   # 385
./go2wasm build -o calc.wasm ./examples/standalone
./go2wasm run -func Fib calc.wasm 10                      # 55
./go2wasm build -o memory.wasm ./examples/memory
./go2wasm run -func Simulate memory.wasm 10               # 102256
./go2wasm run -func Walk ./examples/language 2            # 40
./go2wasm build -o walk.wasm ./examples/language
./go2wasm run -func Walk walk.wasm 3                      # 90
./go2wasm run -func Timeout ./examples/unwind 0           # 5000
./go2wasm build -o unwind.wasm ./examples/unwind
./go2wasm run -func Timeout unwind.wasm 2                 # 2000
./go2wasm run -func Pipeline ./examples/channels 4        # 30
./go2wasm build -o channels.wasm ./examples/channels
./go2wasm run -func Pipeline channels.wasm 10             # 385
```

[标量示例](examples/standalone/main.go)导出 `SumSquares`、`Fib` 和 `main`。[内存示例](examples/memory/main.go)通过结构体切片保存指向数组元素的指针，每轮更新都调用 `runtime.GC()`。独立模块按需内置分配器和垃圾回收器。

命令行支持单个 Go 源文件或目录，默认入口为 `main`。参数按整数位模式传入，结果以无符号十进制输出。

### 访问 Go 源码树与 JavaScript

原生 CLI 默认不向程序开放本机文件。要读取 Go 源码树，在编译和运行时都指定 `-goroot`。程序通过 `runtime.GOROOT()` 取得只读目录 `/goroot`。使用 Go SDK 时，在编译和运行前设置 `engine.GOROOT`。

```sh
./go2wasm run -goroot "$(go env GOROOT)" main.go
./go2wasm build -goroot "$(go env GOROOT)" -o main.wasm main.go
./go2wasm run -goroot "$(go env GOROOT)" main.wasm
```

原生 CLI 和 Go SDK 为 `syscall/js` 提供隔离的 goja 环境。在浏览器中，**仅对可信程序**调用 `run({files, javascript: true})` 或 `run({wasm, javascript: true})`，这会开放执行 Worker 的全局对象和网络 API。动态链接的宿主可通过 `run({host, wasm, javascript: true})` 使用相同的桥接服务，客体通过宿主 API 调用。只有原生端运行的独立模块可以挂载本机 GOROOT。[查看回调示例和限制](docs/zh-CN/architecture.md)。

## 动态链接宿主与客体

先构建一次[宿主](examples/link/host)。[客体](examples/link/guest)通过 `import "host"` 调用宿主的导出函数。编译客体时直接从宿主二进制读取接口信息。只要接口契约保持兼容，后续就可以单独编译和分发客体。

```sh
./go2wasm build -buildmode=host -o host.wasm ./examples/link/host
./go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
./go2wasm run -host host.wasm -func Step guest.wasm 5              # 11
./go2wasm run -host host.wasm -func Step ./examples/link/guest 5   # 11
```

命令行每次运行都会创建新的宿主。要在多次调用间保留宿主状态，或同时加载多个客体，可以使用 SDK。宿主通过共享函数表调用客体的回调。

如果宿主程序导入了多个包，可以重复使用 `-share` 共享这些包及其传递依赖。第一个路径是宿主的主导入路径。客体沿用原来的 Go 导入路径，只需宿主二进制就能使用这些包。要给入口包指定单个导入路径，可单独使用 `-hostpath`。

```sh
./go2wasm build -buildmode=host -share example.org/app/scene \
    -share example.org/app/input -o host.wasm ./cmd/player
```

## 运行事件回调

[舞台宿主](examples/events/host)以 `example.org/stage` 为导入路径提供 Go 包。[脚本](examples/events/guest/main.go)导入这个包，通过接口调用计分方法，并用闭包捕获[本地规则包](examples/events/guest/rules)算出的奖励分。舞台把事件 0 定义为启动，把事件 1 定义为新的一帧，事件值为经过的秒数。宿主把这些约定封装在 [`OnStart` 和 `WaitNextFrame` 两个方法](examples/events/host/events_js_wasm.go)中。

```sh
./go2wasm build -buildmode=host -hostpath example.org/stage -o stage.wasm ./examples/events/host
./go2wasm build -buildmode=guest -host stage.wasm -o script.wasm ./examples/events/guest
./go2wasm run -host stage.wasm -event 0 -event 1=0.016 -func Setup script.wasm 5               # 15
./go2wasm run -host stage.wasm -event 0 -event 1=0.016 -func Setup ./examples/events/guest 5   # 15
```

命令行打印的是 **`Setup(5)` 的返回值**，即预期总分 15。每次运行都会创建新舞台。要观察实际得分，可以在 SDK 中分步执行，每一步之后调用客体的 `Value` 或宿主的 `Total`。

| SDK 调用 | 执行过程 | 实际得分 |
|---|---|---:|
| `guest.Call(ctx, "Setup", 5)` | 注册回调，返回预期总分。 | 0 |
| `guest.Dispatch(ctx, 0, 0)` | 加 5 分，挂起回调。 | 5 |
| `guest.Dispatch(ctx, 1, 0.016)` | 恢复回调，加 10 分奖励。 | 15 |

命令行先调用入口函数，再按命令行中的顺序将每个 `-event id[=value]` 派发给客体。事件 ID 是十进制 `uint32`，事件值须为有限的 `float64`，默认值为零。省略该选项时只调用入口函数。

## 用事件驱动任务

应用自行决定事件 ID、含义和派发时机。脚本导入 `github.com/go-wyvern/go2wasm/event` 后可使用以下三个接口。

| 接口 | 行为 |
|---|---|
| `event.On(id, f)` | 注册可重复触发的回调。 |
| `event.Once(id, f)` | 注册一次性回调。 |
| `event.Wait(id)` | 挂起正在运行的回调，等到匹配的事件后恢复执行，并返回该事件携带的值。 |

在 SDK 中，用 `guest.Dispatch(ctx, id, value)` 或 `host.Dispatch(ctx, id, value)` 向指定实例派发事件。JavaScript 可以直接调用模块导出的 `__go2wasm_dispatch(id, value)`。

`go f(args)` 立即求值参数并将调用加入队列。同步入口在通道上阻塞时，调度器会运行就绪任务，直到入口可以继续执行。同步入口无法等待未来的外部事件，如果已无可运行的任务，会触发 Wasm 陷阱。需要跨调用等待时，请使用调度中的任务或事件回调。`Dispatch` 执行匹配的回调和就绪任务，并为通道通信提供有限的额外调度轮次。

调度器每次只执行一个任务。任务可以调用 `runtime.Gosched()` 主动让出执行权。`event.Wait(1)` 只在收到事件 1 时恢复，请仅在任务或回调中使用 `event.Wait`。[事件声明](event/event.go)供 Go 工具识别，用标准 Go 编译器构建的程序如果调用这些函数，会触发 panic。

## 离线解析导入包

CLI、Go SDK 和 Web Worker 共用内置源码。SDK 可用 `Engine.Packages` 显式提供依赖，普通包优先采用调用方提供的源码。CLI 对内置包直接使用随编译器分发的版本。设置 `engine.Output = os.Stdout` 或在浏览器的 `run` 参数中传入 `onOutput`，即可接收打印内容。

命令行默认离线查找依赖，依次使用最近的 `go.mod`、指向本地目录的 `replace`、`vendor`、GOROOT 和 GOPATH。目录输入按 js/wasm 的构建条件筛选文件，并关闭 cgo。可用 `-tags tag1,tag2` 指定构建标签。可用的标准库和其他依赖都受当前 Go 语法子集限制。

构建独立模块或宿主时，可用 `-mod=mod`、`-mod=readonly` 或 `-mod=vendor` 让 CLI 在输入目录调用 `go list` 选择依赖和嵌入资源。此时 `GOFLAGS` 中的 `-modfile` 等选项会生效。Go 可能根据所选模式下载依赖或更新模块文件。

编译器直接提供事件接口、`runtime.GC()` 和 `runtime.Gosched()`。编译客体时，从保存的宿主二进制读取宿主的声明。

## 使用 SDK

每个包用一个映射表示，键为文件名，值为 Go 源码字节。下面的函数使用[动态链接示例](examples/link)，第一次执行 `Step(5)` 会返回 `11`。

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

- **提供源码依赖时**，将 `e.Packages` 设为 `map[string]map[string][]byte`，外层键为导入路径，内层键为文件名。调用方负责筛选符合目标平台的文件。在 `CompileHost` 前设置 `e.HostPath` 可以覆盖默认导入路径 `host`。`CompileGuest` 会从宿主二进制读取该路径。
- **编译多个客体模块时**，调用一次 `build, err := e.PrepareGuests(hostWasm, imports...)` 并检查错误。之后对每个项目调用 `build(guestFiles)`。编译器复用固定依赖的语法树与类型信息，每次构建使用独立的 SSA 程序。复用期间请保持 `e.Packages` 不变。
- **运行预编译模块时**，先将 `CompileHost` 和 `CompileGuest` 返回的字节保存下来。再次运行时直接从 `NewHost` 和 `host.Load` 开始。
- **管理实例时**，用 `host.Call(ctx, name, args...)` 调用宿主导出函数。用 `guest.Close(ctx)` 卸载单个脚本，再加载新版本。`host.Close(ctx)` 释放宿主及其全部客体。
- **共享内存时**，请只在同一宿主中加载可信脚本。组内调用串行执行。遇到 Wasm 陷阱后应丢弃整组实例。SDK 的参数和返回值建议使用标量。裸地址仅在原内存中且对象仍存活时有效，保存地址无法阻止对象被回收。
- **使用独立模块时**，调用 `e.Compile(filename, src)` 或 `e.CompileFiles(files)` 生成字节，再用 `e.Run(module)` 或 `e.Call(ctx, module, name, args...)` 执行。每次调用都会创建新实例。

默认函数表分为 64 组。每个 Guest 使用一组，含 255 个可用槽位。Host 按回调数量预留一组或多组，剩余空间最多可同时加载 63 个 Guest。SDK 会复用最近卸载的相同脚本实例并重新执行初始化。wazero 可能一直保留不同脚本的实例引用，长时间编辑后应在会话结束时调用 `host.Close(ctx)`。

## 支持的 Go 语法

- 可以编译入口包及其源码依赖，支持全局变量、`init`、直接调用、递归、分支、循环和多返回值。
- 支持布尔值、32 位的 `int`、`uint` 和 `uintptr`，各标准位宽的有符号与无符号整数，以及 32 位和 64 位浮点数。支持整数与浮点数互转、`min`、`max`、`complex64`、`complex128` 和 `complex`、`real`、`imag`。
- 支持指针、数组、结构体、切片和 `new`、`make`、`len`、`cap`、`append`、`copy`、`clear`。
- 客体可使用宿主导出的类型、函数和方法。事件示例覆盖接口调用、闭包与协作式挂起，宿主公开接口中的命名类型须在宿主包内定义。可比较的数组和结构体装入接口后仍按值比较。
- 所有模式都支持 `runtime.GC()`，自动回收无需导入。非移动式保守回收器可能额外保留部分对象。
- 字符串支持字节索引与切片、比较、拼接、UTF-8 遍历，以及与 `[]byte`、`[]rune` 的双向转换。
- map 支持字面量、`make`、读写、双返回值查询、`len`、`delete`、`clear` 和 `range`。键可以是字符串、可比较的结构体、数组或接口值。
- 泛型函数和类型按实际使用的类型实例化。导出 Wasm 入口时需包装成具体函数，宿主公开 API 暂不支持泛型声明。
- `defer` 登记时求值，退出时逆序执行。支持跨调用和跨模块的 `panic` 展开、直接 `recover`、重新抛出和命名返回值。越界、空指针解引用、整数除零等 Go 运行时错误也可以恢复。
- 有缓冲和无缓冲通道都支持阻塞收发、`v, ok := <-ch`、`range`、`len`、`cap`、`close` 和带或不带 `default` 的 `select`。向已关闭的通道发送数据、关闭 nil 通道或重复关闭通道都会引发可恢复的 panic。
- 未恢复的 panic 最终触发 Wasm 陷阱。引擎陷阱、资源耗尽和外部取消无法由 `recover` 捕获。当前采用单线程协作式调度。抢占式调度、完整标准库和增量编译仍待实现。

### 标准库支持

| 包 | 包级公开名称 | 支持的操作 |
| --- | ---: | --- |
| `syscall/js` | 20 / 20 | 属性、构造器、同步回调和字节数组复制 |
| `encoding/json` | 25 / 25 | 对象、结构体、流和 `RawMessage` |
| `encoding/xml` | 32 / 32 | 结构体标签、属性与流式编解码 |
| `math/big` | 25 / 25 | 任意精度整数、有理数与浮点数 |
| `log` | 27 / 27 | 标准日志、自定义记录器、文件与行号、`Fatal` 和 `Panic` |
| `runtime/debug` | 13 / 19 | 调用栈、GC 统计、内存与影子栈限制、解析构建信息 |
| `context` | 17 / 17 | 取消与原因、截止时间、超时、键值传递、`AfterFunc` |
| `runtime` | 33 / 51 | `Goexit`、异常展开、堆采样、终结器和调用栈 |
| `reflect` | 72 / 76 | `TypeAssert`、动态类型、`MakeFunc`、`MakeChan`、阻塞与非阻塞收发、关闭、`Select` |
| `os` | 99 / 119 | 内存文件、只读 Go 源码树、环境变量、标准输入输出和退出码 |
| `fmt` | 29 / 29 | 复合类型打印、`Formatter`、`Scanner` 和 `Scan` 系列 |
| `time` | 73 / 73 | 日期、格式化、解析、时区数据库和虚拟定时器 |
| `runtime/trace` | 10 / 13 | 用户任务、区间和日志事件 |
| `flag` | 44 / 44 | 命令行参数、`FlagSet` 和自定义值 |
| `math/rand` | 23 / 23 | 伪随机数源和可复现的有种子序列 |

名称统计不包括方法。有些包仅支持部分 API，例如 `net/http` 可解析请求并执行处理函数，尚不支持客户端传输与 TLS。

<details>
<summary>用 Goexit 触发取消，唤醒 reflect.Select</summary>

保存为 `/tmp/worker.go`，在仓库根目录执行 `go run ./cmd/go2wasm run /tmp/worker.go`。结果为 `worker stopped`。浏览器测试也会从源码编译并重新加载保存的 Wasm，检查两次输出。

```go
package main

import (
	"context"
	"log"
	"reflect"
	"runtime"
	"runtime/debug"
)

func main() {
	log.SetFlags(0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer cancel()
		runtime.Goexit()
	}()
	_, _, ok := reflect.Select([]reflect.SelectCase{
		{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ctx.Done())},
	})
	if ok || ctx.Err() != context.Canceled || len(debug.Stack()) == 0 {
		panic("unexpected exit")
	}
	log.Print("worker stopped")
}
```

</details>

<details>
<summary>用五个包读写一个数并测量逻辑时间</summary>

保存为 `/tmp/go2wasm-check.go`，在仓库根目录执行 `go run ./cmd/go2wasm run /tmp/go2wasm-check.go`。输出为 `wasm 42 2s`。文件保存在模块内，程序不会在宿主上创建 `/tmp/n`。

```go
package main

import (
	"fmt"
	"os"
	"reflect"
	"runtime"
	"time"
)

func main() {
	var n int
	reflect.ValueOf(&n).Elem().SetInt(42)
	if err := os.WriteFile("/tmp/n", []byte(fmt.Sprint(n)), 0600); err != nil {
		panic(err)
	}
	runtime.GC()
	start := time.Now()
	time.Sleep(2 * time.Second)
	data, err := os.ReadFile("/tmp/n")
	if err != nil {
		panic(err)
	}
	fmt.Printf("%s %s %v\n", runtime.GOARCH, data, time.Since(start))
}
```

</details>

### SPX 浏览器基准测试

`main` 每次提交都会触发 [SPX 工作流](https://github.com/go-wyvern/go2wasm/actions/workflows/spx.yml)。GitHub Runner 上的 Chrome 用相同的 Go 源码对比 ixgo 和 go2wasm，覆盖 54 款 Favorite 游戏。[按提交对比](https://go-wyvern.github.io/go2wasm-bench/games.html?lang=zh&env=runner&game=30746682#game-history)可查看编译耗时、Wasm 体积、平均 FPS 和 P90 FPS。有录制或输入脚本的游戏使用 SPX 回放，其余游戏的无输入结果单独统计。

### Go 1.26.0 官方用例

CI 按提交调用 [go2wasm-bench](https://github.com/go-wyvern/go2wasm-bench)，下载并核对与当前提交相符的报告。`benchmark` 徽章显示 Go 1.26.0 单文件运行用例的通过数，`wasm` 显示这些通过项的模块体积中位数。[基准网站](https://go-wyvern.github.io/go2wasm-bench/?lang=zh) 标明每次运行对应的编译器提交，并提供四项测试的明细。

| 测试范围 | 通过 / 适用 | 通过率 |
| --- | ---: | ---: |
| 单文件运行，输出与官方结果一致 | 946 / 946 | 100% |
| 仅编译，生成的 Wasm 通过校验 | 475 / 476 | 99.8% |
| 标准库导入与初始化 | 160 / 176 | 90.9% |
| 有参考输出的标准库示例 | [最新结果](https://go-wyvern.github.io/go2wasm-bench/api/examples.csv) | 共 610 条 |

原来的 610 条示例保留相同编号和预期输出，新增包的示例单独统计。每条示例的实例化和执行合计限时 5 秒，结果会受 Runner 负载影响。仅编译用例中，`fixedbugs/issue6036.go` 所需的数组偏移超出了当前 wasm32 后端的表示范围。

**100% 仅指上表的单文件运行样本。** 按 `js/wasm` 构建条件筛选后，946 个程序的输出均符合预期。其中 3 个程序提前返回或走了错误路径，若将它们计为失败，结果为 943 / 946（99.7%）。[查看测试范围、限制和逐项结果](docs/zh-CN/compatibility.md)。

## 验证

按照 [go2wasm-bench 的复现步骤](https://github.com/go-wyvern/go2wasm-bench#reproduce) 运行完整官方测试。本仓库保留编译器单元测试、集成测试和示例。

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -run '^$' -bench . -benchmem ./examples/standalone
```

安装 Node.js 后，还可以在 JavaScript 环境中运行 SDK、命令行工具和示例的测试。

```sh
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" -v . ./cmd/go2wasm ./examples/...
```

## 相关文档

[应用场景](docs/zh-CN/use-cases.md) · [技术设计](docs/zh-CN/design.md) · [架构设计](docs/zh-CN/architecture.md) · [开发路线](docs/zh-CN/roadmap.md)

反馈问题时，建议附上最小 Go 示例、运行环境和脚本依赖的宿主接口。
