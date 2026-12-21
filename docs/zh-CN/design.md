---
---
# go2wasm 技术设计

[项目首页](../../README_ZH.md) · [应用场景](use-cases.md) · [架构设计](architecture.md) · [开发路线](roadmap.md) · [English](../design.md)

<!-- guide-body -->

**6.4 引入离线标准库和可复现的兼容性检查。** [标准库示例](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=stdlib)使用 `slices`、`strconv`、`math` 和 `fmt`。包初始化、API 名称和运行行为分开验证，结果见[兼容性清单](compatibility.md)。

**6.3 为协作式调度器增加通道和 `select` 支持。** [Pipeline 示例](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=channels)用一个 goroutine 接收任务，通过有缓冲通道返回结果。编译出的 Wasm 自带调度器，无需外部事件。浏览器在不同的 Worker 中编译和执行，加载已有模块时跳过编译。动态链接采用 ABI v4，升级时请重建宿主和脚本。

## 一、要解决的问题

一个应用希望在编辑时从 Go 源码运行，在交付后直接运行保存的编译产物。某些应用只有一段独立计算，另一些应用则有大量脚本复用同一套服务。go2wasm 希望让两者共用 Go 前端、Wasm 生成器和执行接口。

设计有三个约束。

1. **编译器可以嵌入。** 构建编译器只需要 Go 工具链和纯 Go 模块。编译用户代码时无需启动外部进程，也无需 LLVM、LLD、Binaryen、cgo 或本机汇编器。
2. **编译结果可以保存。** 编译返回标准 Wasm 二进制。只要目标引擎和导入契约兼容，就能在新进程或新页面里直接执行。
3. **应用决定项目格式。** SDK 接收 Go 源文件与明确的编译配置。其他语言转译、项目发现、资源管理、缓存策略和 UI 属于调用方。

## 二、从源码到执行

<!-- flow-start -->

```mermaid
flowchart TD
    A[Go 源文件] --> B[解析与类型检查]
    B --> C[Go SSA]
    C --> D[类型布局、调用约定与控制流转换]
    D --> E[Wasm 二进制编码]
    E --> F[模块字节]
    G[预编译 .wasm] --> F
    F --> H[校验模块和导入契约]
    H --> I[浏览器 WebAssembly 引擎或纯 Go 引擎]
    I --> J[实例化与调用]
```

<!-- flow-end -->

**前端**使用 `go/parser`、`go/types` 与 `golang.org/x/tools/go/ssa`。CLI 离线查找本地 Go 包。SDK 从 `engine.Packages` 读取调用方按导入路径和文件名提供的源码。两条路径都只处理入口包实际导入的依赖。多个包引用同一依赖时，一次编译只检查该依赖一次，实例启动时也只初始化一次。

**后端**把 SSA 的值映射到 Wasm 参数、局部变量和操作数栈。当前使用 `loop`、`block`、`br_table` 分派基本块，在前驱边上并行赋值给 Phi 变量。直线函数直接输出指令。后续依据测量决定哪些控制流需要进一步结构化。

**二进制编码器**写入类型、函数、导出和代码段，按需添加内存段与启动段。模块有外部依赖时才引入导入段。Go 的大位移、有符号除法溢出等语义需要显式转换。遇到无法保持语义的操作，编译器应报告源位置和原因。

**执行器**加载 Wasm 字节。桌面端可以接入纯 Go 引擎，浏览器使用内置 WebAssembly API。引擎决定如何解释或编译 Wasm 指令。SDK 的 `Run` 负责校验、实例化和调用入口。

## 三、两种运行方式，三种构建产物

| 构建模式 | 产物职责 | 运行条件 |
|---|---|---|
| `standalone` | 程序按需携带分配器和 GC。 | Wasm 引擎。使用 `syscall/js` 或挂载 GOROOT 时需提供对应的宿主服务。 |
| `host` | 包含长期存在的服务和运行时，导出受支持的接口和契约。 | 先创建宿主实例，再加载兼容的客体。使用 `syscall/js` 的宿主需要 JavaScript 桥接服务。 |
| `guest` | 包含脚本逻辑和对宿主的导入。 | 需要满足指定契约的宿主。 |

`host` 和 `guest` 是两个 Wasm 模块实例。宿主提供可复用的内存和函数表，客体按约定导入。二者引用同一个内存对象即可，不要求使用跨线程共享内存。宿主需要管理每个客体可用的数据区和表项，避免地址或索引冲突。

### 宿主契约

Host 的 `go2wasm.link` 自定义段保存 Go 导入路径、公开函数、方法和类型声明，以及 ABI 版本和指纹。默认路径是 `"host"`。用 `-hostpath example.org/stage` 或 `engine.HostPath = "example.org/stage"` 构建宿主后，脚本可直接 `import "example.org/stage"`，使用宿主声明的包名 `stage`。浏览器中 Wasm 的导入模块名始终为 `host`。

构建 Guest 时，前端从宿主二进制读取类型契约。宿主源码、分配器和回收器无需重新编译。仅修改函数体时契约保持稳定。导入路径、公开声明、字段布局或 ABI 版本变化时，应重新编译依赖此契约的脚本。SDK 在脚本初始化前校验契约和导入。浏览器也会按带指纹的 Wasm 导入名解析宿主。

### 事件由应用定义

编译器为虚拟包 `github.com/go-wyvern/go2wasm/event` 提供声明和运行时支持。应用自行约定事件编号 `uint32` 和有限的 `float64` 值的含义。例如，事件可以表示计时器到期、队列收到数据或新一帧到达。

- `event.Once(id, f)` 注册一次性回调。首次收到指定事件时调用 `f`。
- `event.On(id, f)` 注册持续回调。每次收到指定事件时调用 `f`。已挂起的调用在恢复前不会重入。
- `event.Wait(id)` 挂起执行，直到收到指定事件，再将派发时传入的值返回给调用者。应用在相应实例上调用 `Dispatch(ctx, id, value)` 推进执行。

脚本调用宿主方法时，方法内部注册的任务归当前脚本所有。`Dispatch` 对队列取快照，运行匹配的回调和就绪任务。仍有任务等待通道时，调度器可再推进有限轮次，让任务完成通信。

在 `examples/events` 中，宿主把事件 `0` 约定为启动，事件 `1` 约定为一帧。`Stage.OnStart` 调用 `event.Once(0, f)`，`Stage.WaitNextFrame` 调用 `event.Wait(1)`。这两个方法以及时间单位都由示例宿主定义。

`guest.Close(ctx)` 移除脚本在通道上的等待记录，取消订阅，清除函数表项与全局根并触发回收。宿主或其他脚本仍引用的对象会保留。共享写权限只适合互信的模块。

### 用通道协调 goroutine

`go f(args)` 立即求出函数、接收者和实参的值，再将任务加入队列。无缓冲通道让发送方与接收方直接交接数据。有缓冲通道按先进先出顺序保存数据。阻塞式 `select` 同时等待所有启用的分支。一旦某个分支成功，运行时就移除其他分支。带 `default` 的 `select` 可以在没有通信就绪时直接执行默认分支。

同步调用因通道操作阻塞时，调度器会运行同一队列里的就绪任务。如果没有可运行任务且调用仍被阻塞，则触发陷阱。需要跨调用等待外部事件时，请使用调度中的任务或事件回调。任务也可以调用 `runtime.Gosched()` 主动让出执行权。每次只有一个任务运行，长时间计算且不让出执行权会阻塞整组实例。

## 四、CLI 与 SDK

在仓库根目录运行以下示例。每次执行 CLI 都会创建新实例。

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

./go2wasm build -buildmode=host -hostpath example.org/stage -o stage.wasm ./examples/events/host
./go2wasm build -buildmode=guest -host stage.wasm -o script.wasm ./examples/events/guest
./go2wasm run -host stage.wasm -func Setup -event 0 -event 1=0.016 -event 1=0.012 script.wasm 5  # 15
```

默认构建模式为 `standalone`。构建脚本时，`-host` 指定类型契约来源。运行时，它指定要实例化的宿主。最后一条命令先调用 `Setup(5)`，再按顺序派发三个事件。`-event 0` 的值默认为零，随后两次 `-event 1` 的值分别为 0.016 和 0.012。CLI 输出的是 `Setup` 返回的预期分数。架构文档中的 SDK 与浏览器示例会在每次派发后读取实际分数。

| 当前 Go SDK 接口 | 职责 |
|---|---|
| `go2wasm.New()` | 创建编译和执行入口。 |
| `engine.Compile(filename, src)` | 编译单个 Go 文件，返回 Wasm 字节和错误。 |
| `engine.CompileFiles(files)` | 将 `map[string][]byte` 作为一个包编译，返回相同格式的字节和错误。 |
| `engine.Run(module)` | 调用独立模块导出的 `main`。 |
| `engine.Call(ctx, module, name, args...)` | 调用指定导出函数，返回结果或错误，允许取消。 |
| `engine.Packages` | 用 `map[string]map[string][]byte` 指定各依赖包的 Go 文件。 |
| `engine.HostPath` | 在编译宿主前设置对外 Go 导入路径。 |
| `go2wasm.HostImportPath(hostBytes)` | 读取已保存宿主的 Go 导入路径。 |
| `engine.CompileHost(files)` | 构建宿主并写入契约。 |
| `engine.CompileHostPackages(files, paths...)` | 用 Go 导出数据让脚本共享宿主导入的多个包。第一个包为主导入路径。 |
| `engine.PortableGuestArgs` | 可选的生成代码兼容项。直接作为实参的整数字面量超出 wasm32 的 int 范围时，int 参数取对应的上下界，空接口参数保留为 int64。默认遵守 Go 的溢出检查。 |
| `engine.CompileGuest(files, hostBytes)` | 按保存的宿主契约编译脚本。 |
| `engine.NewHost(ctx, hostBytes)` | 启动一个持久宿主。 |
| `host.Load(ctx, guestBytes)` | 加载一份脚本，返回独立的 Guest 句柄。 |
| `host.Call` 和 `guest.Call` | 通过 `ctx, name, args...` 调用导出函数，保留状态。 |
| `host.Dispatch(ctx, id, value)` | 向宿主派发事件，执行匹配的回调和等待任务。 |
| `guest.Dispatch(ctx, id, value)` | 向指定脚本派发事件，其他脚本的队列保持独立。 |
| `guest.Close(ctx)` 和 `host.Close(ctx)` | 分别卸载单个脚本或关闭整组实例。 |

发布时保存编译返回的 Wasm 字节。独立模块使用 `Run` 或 `Call`。链接模式从 `NewHost` 和 `Load` 开始，替换某个脚本时保留原宿主。

## 五、浏览器与缓存

`web/go2wasm.js` 提供 `compile` 和 `run` 两个接口。调用方在每次运行时选择输入，两条路径都由浏览器的 WebAssembly 引擎执行产物。[架构文档](architecture.md)提供可直接运行的示例。

| `run` 的输入 | 编译端 | 执行端 |
|---|---|---|
| `files` 与可选的 `packages` | 编译 Worker 按需加载编译器，编译并转移产物字节后退出。 | 新建执行 Worker，加载字节并调用指定入口。 |
| `wasm`，可同时提供源码 | 跳过编译 Worker 和相关下载。 | 加载传入的字节，或从指定 URL 获取模块。 |
| `wasm` 无效或脚本与宿主不兼容 | 不自动重新编译。 | 返回错误。若要从源码重试，请省略 `wasm`。 |

运行脚本时通过 `host` 提供宿主模块。执行 Worker 在同一个会话内创建宿主和脚本实例，共享运行时状态。编译器的堆属于另一个 Worker，执行阶段无需保留。

入口返回后，`run` 会返回会话。用 `call` 和 `dispatch` 继续操作同一个实例。用 `stop()` 终止会话，或传入 `AbortSignal` 取消进行中的操作。再次调用 `run` 会创建全新实例。

只编译时，`compile` 返回 `Uint8Array`。编译并运行后也可以从 `session.wasm` 取得同样的字节。应用负责保存和复用产物。缓存键应覆盖选定的源码、编译器版本、目标选项、依赖指纹与宿主契约。资源文件只有在参与代码生成时才需要影响缓存键。

## 六、当前边界与待定事项

目标为 wasm32。`int`、`uint`、`uintptr` 和指针占 32 位。独立模式下，Go SDK 每次调用都会创建新实例，对外参数和返回值建议使用固定位宽的标量。链接模式下，宿主和脚本可共享指针、切片以及闭包捕获的对象。外部程序单独保存的地址不会自动成为 GC 根。

支持 `runtime.GC()` 和自动回收。当前只支持 Go 语言子集。宿主公开接口中的命名类型需要在宿主包内定义。编译器不会联网下载包，也不保证兼容完整标准库。事件按调用顺序协作执行。宿主公开声明须使用具体签名。尚未支持抢占式调度和增量编译。遇到不支持的代码时，编译器直接报错，不会切换到其他后端。

使用第三方 Wasm 产物时，需要单独验证契约与互操作性。
