---
---
# 架构设计

[项目首页](../../README_ZH.md) · [技术设计](design.md) · [开发路线](roadmap.md) · [English](../architecture.md)

<!-- guide-body -->

命令行工具和浏览器编译器都调用根包提供的 Go SDK。**编译端和执行端只通过 Wasm 字节交接。** 应用可以在编辑时编译源码并保存模块，在另一台机器或另一个页面里直接加载，无需原始 Go 文件。

## 1. 目录与包边界

八个内部包负责独立模块和动态链接。

```text
go2wasm/
├── go2wasm.go          Engine 和 New
├── compile.go          Compile、CompileFiles、CompileHost、CompileHostPackage、CompileGuest
├── link.go             Host 与 Guest 的加载、调用、事件派发和卸载
├── run.go              Run 和 Call
├── cmd/go2wasm/        命令入口、文件筛选与结果输出
├── event/              事件声明，供脚本的 Go 编辑器和类型检查工具使用
├── web/
│   ├── go2wasm.js      浏览器 SDK 与会话生命周期
│   ├── compiler/       单次浏览器编译的 Go 入口
│   ├── compiler.worker.js  按需加载编译器
│   ├── runtime.worker.js   执行 Wasm 和派发事件
│   └── build.sh        将浏览器发布文件打包到 web/dist/
├── internal/
│   ├── abi/            wasm32 类型尺寸、对齐和字段偏移
│   ├── linker/         版本化的宿主契约及兼容性检查
│   ├── runtime/        分配器、GC、切片、字符串、map、通道和事件队列
│   ├── frontend/       Go 源文件 → 带类型的 Go SSA
│   ├── stdlib/         内置标准库源码、生成器与清单检查
│   ├── codegen/        SSA 函数 → Wasm 函数
│   ├── wasm/           模块结构、指令与二进制编码
│   └── engine/         加载并执行已有 Wasm
├── examples/
│   ├── channels/       用 select 发送任务并接收平方值
│   ├── events/         宿主方法、接口和可挂起的事件回调
│   ├── language/       泛型、UTF-8、map 和复数运算
│   ├── link/           共享计数器和脚本回调
│   ├── memory/         内部指针、结构体切片、回收与越界
│   ├── stdlib/         排序、统计与控制台输出
│   ├── standalone/     同一程序的原生 Go 与 Wasm 对照
│   └── unwind/         捕获 panic 并更新命名返回值
└── docs/               双语文档与 GitHub Pages
```

测试和被测代码放在同一个目录。后续将共享的测试输入放在 `testdata/`，性能负载放在 `benchmark/`，对外示例放在 `examples/`。编译器内部包不依赖任何示例应用。

## 2. 文件选择与类型检查

| 边界 | 输入 | 输出 |
|---|---|---|
| CLI 或 SDK 调用方 | 文件、目录或虚拟文件 | 选定的 Go 源文件内容 |
| `frontend.BuildPackage` | 入口文件、按导入路径组织的依赖、可选的宿主契约 | SSA 入口包及其依赖图，或诊断信息 |
| `codegen.Lower` | Go SSA | Wasm 函数、内存声明和启动入口 |
| `wasm.Encode` | Wasm 模块结构 | Wasm 二进制 |

CLI 和浏览器使用 `internal/stdlib` 内嵌的 Go 1.26.0 可移植源码。Go SDK 的显式依赖优先于普通内置包。编译器保留依赖的初始化函数，并从 SSA 操作数、闭包和接口方法追踪需要生成代码的函数。数学包的少量私有操作直接降为 Wasm 指令。完整、连续的整数常量数组可以从只读数据段批量复制，写入独立可变副本。

类型检查先识别真正的 `print` 与 `println`，避免改写用户同名函数。框架把输出追加到宿主静态区持有的字节切片。脚本通过共享内存找到这份切片，旧宿主上则使用脚本自身的缓冲区。Go SDK 和 Web Worker 在调用成功后通过 `__go2wasm_output` 读取并清空已用长度。打印功能不会给独立 Wasm 增加导入。

[兼容性与复现步骤](compatibility.md)列出了每个内置包的导入结果、上游样本和已知的运行语义差异。

CLI 对目录按 `js/wasm` 构建条件筛选文件并关闭 cgo。单个文件输入只包含指定文件。CLI 从入口目录向上查找最近的 `go.mod`，按当前模块和本地 `replace` 查找依赖，再查找 `vendor`、`GOROOT` 和 `GOPATH` 下的源码。整个过程离线进行。可找到源码的包仍需符合编译器支持的 Go 子集。

SDK 调用方自行选择文件。`engine.Packages[导入路径][文件名]` 存放依赖源码，入口包的文件直接交给 `CompileFiles`、`CompileHost`、`CompileHostPackage` 或 `CompileGuest`。编译器在一次编译内复用按导入路径检查过的包，遇到缺少源码或循环导入时返回错误。`runtime.GC`、`runtime.Gosched`、事件运行时和宿主声明由编译器提供。

前端在内存里调用 `go/parser`、`go/types` 和 `golang.org/x/tools/go/ssa`。目标数据模型规定 `int` 和 `uint` 为 32 位，常量检查也遵守这一约定。构建标签决定哪些文件参与编译，类型布局单独定义。模块边界建议用明确位宽的类型。

只需要编译能力时可使用 `github.com/go-wyvern/go2wasm/compiler`。调用 `compiler.New()` 可使用相同的编译方法，无需引入 wazero。通过 `compiler.HostInterface` 可以提取宿主的 Go 接口和链接信息，供独立进程或 Worker 编译 Guest。运行时仍需加载可执行的宿主。

使用 `//go:embed` 时，CLI 会读取包目录内的资源。SDK 调用方可以逐项添加，例如 `files[compiler.EmbedPrefix+"templates/index.html"] = data`。路径相对于包目录，以斜线分隔。`Engine.Packages` 中的依赖包遵循相同约定。

无函数体的声明可以用双参数 `//go:linkname` 引用直接导入包的函数或方法。声明所在文件需导入 `unsafe`。编译器会检查参数和返回值的布局，并在分析可达性时追踪真实目标。缺少函数体的目标、签名不兼容和运行时内建函数会被拒绝。

## 3. 从 SSA 到 Wasm 字节

后端按依赖顺序收集各包的函数和全局变量，再为函数分配稳定索引。两个包共同依赖同一个包时，模块只为它生成一份全局区和一个初始化入口。每次编译都会重新生成可达源码包的代码。构建 Guest 时，宿主按契约链接，直接复用其编译产物。

| 文件 | 职责 |
|---|---|
| `codegen/codegen.go` 和 `package.go` | 收集源码包、方法、闭包和包装函数，分配索引。 |
| `codegen/function.go` | 转换函数签名，分配局部变量，维护 GC 根。 |
| `codegen/call.go` 和 `link.go` | 处理直接调用、函数表调用、跨模块导入与事件入口。 |
| `codegen/interface.go` | 构造接口值，生成方法查找与类型断言。 |
| `codegen/closure.go` | 保存和恢复闭包捕获的值。 |
| `codegen/unwind.go`、`runtime/panic.go` 和 `runtime/fault.go` | 登记延迟调用，展开调用栈，传递 panic 并恢复执行。 |
| `codegen/suspend.go` 和 `runtime/events.go` | 识别挂起点，保存调用链，调度就绪任务。 |
| `codegen/channel.go` 和 `runtime/channels.go` | 转换通道操作，缓存数据，协调阻塞的发送、接收和 `select` 分支。 |
| `codegen/memory.go` 和 `slice.go` | 计算地址，检查边界，生成读写和切片操作。 |
| `codegen/string.go` 和 `runtime/strings.go` | 常量池、UTF-8 遍历和字符串转换。 |
| `codegen/map.go` 和 `runtime/maps.go` | 生成键布局，实现哈希、比较、扩容与迭代。 |
| `codegen/reflect.go` 和 `codegen/reflectcall.go` | 为可达类型生成可重定位的类型描述和动态调用适配代码，供 `reflect` 和 `fmt` 使用。 |
| `codegen/trace.go` 和 `runtime/api.go` | 记录调用点与源码位置，提供栈查询、堆统计和清理回调。 |
| `codegen/complex.go` | 分别生成实部与虚部的浮点运算。 |
| `codegen/equal.go` | 逐字段、逐元素比较，跳过填充字节。 |
| `codegen/controlflow.go` | 转换分支、循环和 Phi 节点。 |
| `codegen/arithmetic.go` | 选择运算指令并处理 Go 的边界语义。 |
| `wasm/module.go` | 表示函数签名、局部变量、导出和指令流。 |
| `wasm/opcode.go` | 定义 Wasm 值类型与指令码，不引入 Go SSA。 |
| `wasm/encode.go` | 编码段长度、整数立即数和完整模块。 |

直线函数直接输出指令。遇到多个基本块时，用局部变量记录当前块编号，在循环内用 `br_table` 分派。跳转到下一个块之前，并行写入该块 Phi 节点的输入。例如 `x, y = y, x` 必须先读完两个旧值，再写回两个目标变量。

Go 和 Wasm 的整数语义有差异。例如左移量大于等于位宽时，Go 要求结果为零，Wasm 会截断移位量。最小有符号整数除以负一时，Go 要求结果仍是该最小值。这些差异由代码生成层处理，二进制编码器只负责 Wasm 格式。

### 泛型如何生成代码

前端通过 `ssa.InstantiateGenerics` 构建具体实例。后端沿调用、函数值、闭包和方法集找到所需实例，再生成普通 Wasm 函数。接口类型标识包含类型实参。导出的泛型函数需要通过具体签名的包装函数调用。宿主契约只包含声明，客体无法从中实例化泛型函数体。宿主内部和客体源码可以各自使用泛型。

## 4. 模块如何执行

```text
Compile / CompileFiles → Wasm 字节 → 保存到文件
                            ↓
文件或内嵌字节 → Run / Call → 执行引擎 → 结果或错误
```

独立模块导出 Go 的公开函数和主包入口，仅在使用下方可选服务时需要 Wasm 导入。纯标量示例无需线性内存。需要内存时，编译器使用同一条 Go SSA 管线编译内置的 `internal/runtime` 源码，缓存生成的运行时函数，随程序一起写入模块。默认由 Wasm 启动函数先初始化堆，再执行包变量初始化和 `init`，每个实例只执行一次。

### 可选宿主服务

编译器根据可达代码生成导入，同一程序可以组合使用多项服务。编译器按导入函数数量和 JavaScript 回收函数索引缓存运行时代码，避免复用偏移量不同的函数索引。v4 宿主可以使用 JavaScript，客体通过宿主 API 调用。随机字节和 GOROOT 挂载仅支持独立模块。

**随机字节**由宿主通过 `go2wasm.random.fill(ptr, size)` 提供。原生端调用 Go 的 `crypto/rand.Read`。浏览器 Worker 使用 Web Crypto 的 `getRandomValues`，每次最多填充 65,536 字节，无需开启 `javascript: true`。SDK 在实例化后调用 `__go2wasm_start`，因此包初始化时也能请求随机数。随机源不可用或读取失败时，程序停止执行。自定义宿主必须填满实例导出内存中的整个请求范围，否则必须触发陷阱。

**只读 Go 源码树**。原生 CLI 用 `-goroot` 指定目录，Go SDK 在编译和运行前设置 `engine.GOROOT`。默认值为空。开启后，程序用 `runtime.GOROOT()` 取得虚拟路径 `/goroot`。`go2wasm.fs.read` 接收相对路径，通过 `os.OpenRoot` 限制访问范围，按需读取文件内容、元数据和目录项。单次目录列表最多 16 MiB，读取起始偏移量最大为 2³¹−1。文件和宿主路径都不写入 Wasm。保存后再运行时可指定另一棵源码树，未提供必要挂载时加载失败。浏览器不能挂载本机 GOROOT。

**同步 JavaScript 调用**。`go2wasm.js.call` 以句柄传递值。SDK 实例化模块后调用 `__go2wasm_start`，让包初始化代码也可以访问实例内存，并通过 `__go2wasm_js_callback` 同步回调 Go。用完 `js.Func` 后应调用 `Release`。Go GC 标记仍被 Go 对象引用的 JavaScript 值，通过 `go2wasm.js.sweep` 释放其余槽位供后续复用。每个实例有 2²⁰ 个槽位，包含保留值。新编译的模块需要配套发布新版 `javascript.js`，新版桥接也能运行旧模块。当前不提供 Node.js 事件循环。

原生 CLI 和 Go SDK 使用独立的纯 Go goja 环境，未注入文件、进程或网络 API。浏览器 Web SDK 默认关闭 JavaScript 访问。**只对可信代码设置 `javascript: true`**。`js.Global()` 指向执行 Worker 的全局对象，能访问网络 API，不能直接操作页面 DOM。站点的内容安全策略可能禁止 `Function` 动态构造。

通过 `run({host, wasm, javascript: true})` 为执行 Worker 中的宿主启用桥接。如果应用需要直接处理浏览器事件，可以在当前环境加载可信宿主。在 Window 中加载会让宿主获得页面 DOM 访问权限。`instantiateHost` 接受宿主字节或编译后的 `WebAssembly.Module`，执行一次包初始化，调用方自行决定调用哪个入口。

```js
const {instantiateHost} = await import("./javascript.js")
const host = await instantiateHost(hostBytes, {javascript: true})
const {instance: guest} = await WebAssembly.instantiate(guestBytes, {host: host.exports})
```

`js.FuncOf` 回调同步执行。回调启动的 goroutine 需要调用 `host.exports.__go2wasm_dispatch(id, value)` 推进宿主队列，或调用 `guest.exports.__go2wasm_dispatch(id, value)` 推进客体队列。事件处理函数可以通过 JavaScript 派发到另一个队列。递归进入或卸载正在执行的队列会触发陷阱。销毁模块前应移除事件监听器并释放回调。

在在线编辑器的浏览器控制台运行以下示例。第一次从源码编译，第二次直接复用 Wasm，两次都通过 JavaScript 回调 Go 得到 `42`。

```js
{
  const {run} = await import("./go2wasm.js")
  const files = {"demo.go": `package demo
import "syscall/js"
func Answer() int {
    cb := js.FuncOf(func(_ js.Value, args []js.Value) any {
        return args[0].Int() * 2
    })
    defer cb.Release()
    fn := js.Global().Get("Function").New("cb", "return cb(21)")
    return fn.Invoke(cb).Int()
}`}
  const options = {javascript: true, entry: "Answer"}
  const first = await run({...options, files})
  console.log(first.result)
  first.stop()
  const saved = await run({...options, wasm: first.wasm})
  console.log(saved.result)
  saved.stop()
}
```

### 标准库与宿主边界

- `reflect` 使用模块静态区的类型信息和函数表里的调用适配代码。编译器先登记类型，再递归写入字段描述，支持类型通过指针引用自身。`fmt` 用这些信息输出复合值。
- `os` 的文件和环境变量默认留在模块内。`os.Exit` 写入退出码并触发陷阱。Go SDK 和浏览器 Worker 识别退出记录，取出缓冲输出并终止实例，跳过延迟调用。
- 宿主与脚本共享一个时钟。Go SDK 和浏览器 Worker 在调用边界将时钟推进到宿主时间。`time.Sleep` 和定时器使用协作式调度。直接运行 Wasm 时，未设置的时钟从 Unix 纪元开始。
- 独立模块对清理对象保留弱引用，清理函数和参数仍由 GC 跟踪。清理回调如果引用了原对象，会延长其寿命。显式调用 `runtime.GC()` 会调度已就绪的回调。[查看标准库边界](compatibility.md)。

### 任务、取消与动态通道

命令行和 Go SDK 都通过 wazero 执行同一份 Wasm。支持原生编译的平台默认使用 wazero 的原生执行后端，其他平台回退到解释器。Go SDK 在返回 `i32` 或 `f32` 时清空结果槽的高 32 位。浏览器直接用 WebAssembly 引擎运行。上述路径共用 go2wasm 的 Go SSA → Wasm 后端。

1. `context.WithCancel` 和 `WithTimeout` 使用模块内的通道和定时器。截止时间按逻辑时钟推进。宿主取消 SDK 调用会中断整个实例，与脚本内的 `context` 取消范围不同。
2. `reflect.MakeChan` 和编译期声明的通道复用相同的缓冲区与等待队列。`reflect.Select` 先检查方向、类型与默认分支，再把候选操作交给调度器。阻塞期间会保存等待状态，恢复时返回原始分支下标。
3. `runtime.Goexit` 在当前任务中逐层运行 `defer`。退出本身没有可被 `recover` 捕获的值。延迟函数可以触发并恢复自己的 panic，之后继续退出。初始任务退出后若再无可运行任务，会触发死锁陷阱。独立模块在初始化时退出，会在首次调用导出函数时调度剩余任务。宿主或客体在初始化时退出会使加载失败，以免其他模块读到未完成的初始化状态。
4. `runtime/debug` 读取分配器计数和当前模块的调用栈。`SetGCPercent` 调整回收预算，`SetMemoryLimit` 提供软限制，`SetMaxStack` 限制影子栈。Wasm 引擎自身的栈上限独立生效。显式 GC 是 goroutine 的调度点，单次事件回调不会仅因调用 GC 而推迟到下一次派发。
5. `log` 支持设置输出、前缀和源码位置。`Fatal` 通过 `os.Exit` 结束实例。`runtime/trace` 记录用户任务、区间和日志事件，宿主 CPU 与内存采样不在采集范围内。

### wasm32 内存布局

| 数据 | 表示 |
|---|---|
| 指针、`int`、`uint`、`uintptr` | 4 字节，地址 0 表示空指针。 |
| 数组和结构体 | 数组步长为元素大小，结构体按字段对齐并保留尾部填充，最大对齐为 8 字节。赋值时复制值。 |
| 切片 | 12 字节，依次为底层数据地址、长度和容量。复制切片会共享底层数组。 |
| 字符串 | 8 字节，依次为不可变数据地址和字节数。下标读字节，`range` 返回字节偏移与码点。 |
| map | 4 字节地址指向长度、桶数、桶数组和遍历链表。复制 map 共享表。 |
| 通道 | 4 字节地址指向通道状态，包括缓冲区和两个等待队列。地址 0 表示 nil 通道。 |
| `complex64` 和 `complex128` | 实部在前、虚部在后，分别占 8 和 16 字节。 |
| 接口值 | 两个 32 位地址分别指向数据和类型描述。描述中记录具体类型、底层表示和方法表。 |
| 函数值 | 32 位。普通函数使用带标记的表句柄。闭包使用环境地址，环境中包含表句柄与捕获的值。 |
| 线性内存 | 前 256 字节预留给零值和元数据，之后是静态数据、影子栈和堆。独立模块上限为 1 GiB，宿主与客体共享契约声明的内存上限。这里只限制增长，不会预先分配整个空间。 |

可以用 `new` 和 `make` 分配对象，用 `append`、`copy` 和 `clear` 操作切片。切片扩容会复制原有元素。重叠拷贝使用 `memory.copy`。空指针解引用、下标越界和非法切片范围会引发可恢复的 Go panic。内存耗尽属于不可恢复的陷阱。直接使用外部引擎时，应在陷阱后丢弃实例，避免继续使用没能正常退出的栈帧。

静态字符串、复数和复合键布局存入 Wasm 被动数据段。启动时用 `memory.init` 将其复制到模块的静态区，再修正字符串中的地址。每个客体按宿主分配的基址独立定位。宿主保留脚本字符串时，内部指针使原始数据在脚本卸载后继续存活。

哈希与相等比较共用一套键布局，跳过结构体填充和空白字段，正负零相等，NaN 不等于自身。不可哈希的动态键与写入 nil map 会引发可恢复的 Go panic。CLI 和 JavaScript 的参数仍按 Wasm 标量传入，字符串和 map 可在模块内部或共享内存的宿主与客体间使用。

### 通道与协作式调度

[Pipeline 示例](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=channels)用 `go` 启动一个计算平方的任务。调用方用 `select` 发送数字并接收结果。结果通道的缓冲区能容纳两个值，满了以后，计算任务需要等调用方接收数据才能继续。发送完最后一个数字，调用方关闭任务通道，再用 `range` 取出剩余结果。输入 `4` 时，结果为 `1 + 4 + 9 + 16 = 30`。

后端把 `ssa.MakeChan`、`ssa.Send`、操作符为 `token.ARROW` 的 `ssa.UnOp` 和 `ssa.Select` 转换为 Wasm，并调用由内置运行时源码编译而成的辅助函数。调度器每次只执行一个任务，不创建操作系统线程，也不自动抢占。在任务中调用 `runtime.Gosched()` 会让当前任务回到就绪队列末尾。在同步入口中调用它会让下一个就绪任务运行一轮。

| 操作 | 运行时行为 |
|---|---|
| `go f(args)` | 立即求出函数、接收者和实参的值，保存在堆上。编译器为该调用位置生成函数表入口，运行时将任务加入队列。 |
| 收发 | 等待中的发送方和接收方可以直接交接数据。环形缓冲区按先进先出顺序存放值。每个 8 字节的槽位保存标量或指向聚合值不可变快照的指针。零大小元素只需记录数量。 |
| 等待 | 无法立即完成的操作在发送或接收队列中登记等待记录。两个队列都使用双向链表。挂起任务时保存调用栈帧，匹配的操作完成后任务重新就绪。 |
| `select` | 通道表达式和待发送的值按源码顺序求值一次。运行时使用固定种子的伪随机序列打乱分支检查顺序，便于复现结果。nil 通道对应的分支不参与选择。所有分支均未就绪时，优先执行已有的 `default`。没有默认分支时，将启用的分支登记为一组。任一分支成功就移除同组其他记录。任务恢复后读取保存的结果，避免重复通信。 |
| `close` | 唤醒等待中的接收方与发送方。缓冲区排空后，再接收会得到元素零值和 `ok == false`。向已关闭的通道发送数据、关闭 nil 通道或重复关闭都会触发可恢复的 panic。 |

普通收发和轮询在影子栈上暂存操作记录。需要挂起时，运行时才把记录保存到堆上。较大的 `select` 可以直接使用堆。任务每连续完成 64 次通道操作就让出一次执行权。同步入口有其他就绪任务时也会定期给它们执行机会。这样，循环执行带 `default` 的 `select` 时，生产者仍能运行。纯计算循环没有这些调度点，可主动调用 `runtime.Gosched()`。

任务恢复后可复用挂起时保存的栈帧和一个小型通道操作缓冲区。每个任务最多缓存 16 KiB 栈帧，恢复局部变量后清空旧引用。旧版 v4 客体不会清空这些槽位，因此宿主会在客体让出执行权时丢弃尚未复用的帧。

**同步入口**在通道上阻塞时，运行时会推进同一实例队列中的就绪任务，直到通信完成。因此 `Pipeline` 无需 `Dispatch` 就能返回。同步调用无法等待未来的外部事件，仍在阻塞且已无可运行任务时会触发陷阱。直接向 nil 通道发送或从中接收永远无法完成。需要跨调用等待时，请使用调度中的任务或事件回调。

### 延迟调用、异常展开与恢复

1. **登记调用**。遇到 `ssa.Defer` 时，编译器生成代码，把函数值、接收者和已求值的实参存入可被 GC 扫描的记录。每次循环都创建独立记录。函数迭代器生成的 yield 闭包与外层函数共享延迟调用栈。
2. **正常返回**。函数先设置返回变量，遇到 `ssa.RunDefers` 时逐个执行延迟调用，从最后登记的开始。执行结束后再读取返回变量，因此延迟调用可以修改命名返回值。
3. **发生 panic**。编译器在 Wasm 中生成分支，跳过当前函数剩余的普通语句，依次展开延迟调用。跨函数或模块返回时，通过共享内存短暂传递 panic 值。每个有延迟调用的栈帧单独保存正在处理的值。内部 panic 被就地恢复时，外层 panic 仍然有效。
4. **恢复执行**。直接被延迟调用的函数可以调用一次 `recover` 取得活动的 panic 值。它调用的普通辅助函数拿到 `nil`。恢复后继续执行剩余延迟调用，再进入 SSA 的 `Recover` 块读取结果。发生 panic 的那条指令不会重试。
5. **挂起和恢复**。`event.Wait` 保存当前记录、恢复权限和执行位置。等待中的值与普通局部变量一样由 GC 保活。其他事件可独立执行。恢复后从挂起处继续。

编译器把常见的 Go 运行时错误转换成实现 `runtime.Error` 的值，包括越界、空指针、整数除零、负数移位、非法 map 操作和失败的单返回值类型断言。`panic(nil)` 产生 `*runtime.PanicNilError`，携带具体类型的 nil 指针则保留原类型。类型断言失败使用 `*runtime.TypeAssertionError`，错误文本采用简化格式。

**恢复边界**。异常必须在同一任务的调用链上恢复。没有被恢复的 panic 在清理后触发 Wasm 陷阱，SDK 返回执行错误。内存或调用栈耗尽、失效的函数表句柄、外部取消和引擎自身的陷阱不能由 `recover` 捕获，也不保证执行延迟清理。当前不会打印原生 Go 的完整 panic 堆栈。

### 对象如何存活和回收

1. 分配器先复用空闲块。小于 256 字节的块按 8 字节对齐后的大小分组，更大的块沿链表寻找首个能容纳本次分配的区域。新分配的内存会清零，必要时按 64 KiB 扩容。
2. 影子栈默认保留 256 KiB。独立模块的入口包有直接递归调用时，编译器为它预留 1 MiB。Wasm 引擎自身的调用栈仍有限。编译器在能证明引用已经失效时清理对应的根槽位，并在直接调用时移交仍需保活的参数。对于完整初始化且不超过 64 字节的临时数组，编译器可以让数组和切片头复用影子栈空间。切片必须只作为一次 append 的数据源，或仅传给可证明只读取切片、不会保留引用或挂起的直接调用。调用结束后清空元素区。
3. GC 扫描可写全局变量和活动栈帧，跳过字面量区和已知不含指针的数组存储。为让 `&buf[255]` 保活整个数组，稠密堆每 128 字节索引一次所属内存块，稀疏堆则按块地址二分查找。
4. 初始分配预算为 64 KiB，后续预算按存活量、GC 比例和内存限制调整。新拼接的字符串把头部和字节放在同一个无需扫描的块中。GC 标记可达对象后，顺序遍历堆一次，合并相邻空闲块，再按大小重建空闲链表。存活对象地址不变，已扩容的线性内存不会缩小。
5. 终结器登记表以弱引用记录目标。显式调用 `runtime.GC()` 可以执行就绪回调，回调把对象写回全局变量后，它能继续存活。保守扫描偶尔会把整数当成地址，延长对象寿命。模块外保存的数字地址不能用来保活对象。

使用 `runtime.MemProfile` 的独立模块可记录至多 1,024 种分配大小与调用栈组合，每条最多 32 层。分配和回收都计入统计，采样率由 `runtime.MemProfileRate` 控制。采样使用固定种子，表满后忽略新增组合。模块导出的 `memory` 可用于查看当前实例的线性内存。

### 调用边界

Go SDK 通过 `internal/engine` 调用纯 Go 引擎。独立模式下每次调用都会创建新实例。`Run` 执行 `main`，`Call` 接收可取消的上下文、导出名和原始 Wasm 参数。i32 与 f32 占低 32 位，浮点参数可通过 Go 的 `math.Float32bits` 或 `math.Float64bits` 转换。

其他引擎也能直接实例化无导入的模块。浏览器互操作测试把编译器输出的字节交给 JavaScript 的 WebAssembly API，独立验证产物格式。

### 在浏览器里运行源码并复用产物

打开[在线编辑器](https://go-wyvern.github.io/go2wasm/play/?lang=zh)，或在仓库根目录执行以下命令后访问 `http://localhost:8080/`。本地构建需要 Go 1.26 或更高版本、POSIX shell 和 gzip。生成的目录可部署到静态服务器，无需 Node.js 或远程编译服务。

```sh
sh web/build.sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory web/dist
```

要验证自举，在安装 Playwright Core 和 Chrome 后执行 `sh web/build.sh --self-host` 和 `node web/go2wasm.test.mjs web/dist --self-host`。本机 go2wasm CLI 读取 Go 源码和临时依赖目录，生成浏览器编译器。Chrome 再用它把新的 Go 程序编译为 Wasm。测试会检查编译 Worker 没有请求 `wasm_exec.js`。默认构建仍用 Go 工具链生成浏览器编译器。

在编辑器页面打开浏览器控制台，粘贴以下代码。入口包导入另一个以源码形式提供的包。`run` 编译这些文件并调用指定的导出函数。每次新建会话时，计数器从零开始。

```js
const {run} = await import("./go2wasm.js")
const files = {
  "counter.go": `package counter
import "example.org/scale"
var total int32
func Add(n int32) int32 {
    total += scale.Double(n)
    return total
}`
}
const packages = {
  "example.org/scale": {
    "double.go": `package scale
func Double(n int32) int32 { return n * 2 }`
  }
}

const first = await run({files, packages, entry: "Add", args: [5]})
const saved = first.wasm
try {
  console.log(first.result)               // 10
  console.log(await first.call("Add", 1)) // 12
} finally {
  first.stop()
}

const fresh = await run({wasm: saved, entry: "Add", args: [5]})
try {
  console.log(fresh.result)               // 10
} finally {
  fresh.stop()
}
```

`first.call` 在原实例内继续调用，能读到先前的全局状态。`first.wasm` 保存可复用的程序字节。第二次 `run` 直接用这些字节创建新实例，跳过编译。若要在刷新页面后复用，可以把字节另存到 IndexedDB 等存储中。

### 浏览器 SDK 与 Worker 的生命周期

- **只编译。** `await compile({files, packages})` 返回 `Uint8Array`。`files` 以文件名为键、Go 源码字符串为值。`packages` 以导入路径为键，每个值都是一组这样的文件。调用方事先筛选目标文件，浏览器不会到用户的文件系统中查找包。
- **编译后运行。** `run({files, packages, entry, args})` 按需启动编译 Worker，加载 `wasm_exec.js` 和 `compiler.wasm.gz`，运行由 `web/compiler/main_js_wasm.go` 构建的编译器，再将产物缓冲区转回页面。SDK 结束编译 Worker 后启动 `runtime.worker.js`，由浏览器内置的 WebAssembly 引擎执行程序。
- **直接运行产物。** `run({wasm, entry, args})` 即使同时收到 `files` 也会跳过编译。`wasm` 可传 `Uint8Array`、`ArrayBuffer`、`Blob`、URL 对象或 URL 字符串。`"./calc.wasm"` 等相对路径以当前页面为基准。下载失败、模块无效或导入不兼容都会报错。若要重新编译，请省略 `wasm`。
- **使用会话。** 默认入口为 `main`。`session.result` 保存入口返回值。之后可用 `await session.call(name, ...args)` 继续调用导出函数，或用 `await session.dispatch(id, value)` 派发应用事件。Wasm i64 参数使用 JavaScript 的 `BigInt`，实参数量应与导出函数的形参个数一致。
- **观察进度。** 向 `run` 传入 `onProgress`，可以依次收到 `compile` 或 `load`，再收到 `run`。入口函数返回后，调用方才能拿到会话。
- **取消或停止。** 向 `compile` 或 `run` 传入 `AbortController` 的 `signal: controller.signal`。即使会话还没建立，停止按钮也可以调用 `controller.abort()`。运行结束后调用 `session.stop()`。终止执行 Worker 可以中断忙循环，并释放该会话中的所有实例。

通过 HTTPS 或 localhost 一起提供发布文件。源码编译使用 `DecompressionStream` 解压 gzip 文件。页面的内容安全策略需允许同源 Worker 与 Wasm 执行。将编译和执行放在 Worker 中可以保持界面响应。运行不可信输入仍需另行制定隔离策略。

## 5. Host 与 Guest 如何动态链接

Host 和每个 Guest 都有各自的 Wasm 实例。所有实例引用同一个 `WebAssembly.Memory` 和同一张 `WebAssembly.Table`。宿主管理唯一的分配器与 GC。实例可以互相写入内存，只适合加载可信脚本。

| 阶段 | 实现 |
|---|---|
| 构建 Host | `go2wasm.link` 自定义段保存 ABI v4 版本、Go 包路径、公开函数、方法、类型声明和契约指纹。 |
| 构建 Guest | 读取已保存的契约进行类型检查。宿主 Go 包路径默认为 `host`，可通过 `-hostpath` 或 `engine.HostPath` 自定义。Wasm 导入命名空间始终为 `host`。 |
| 加载 | 校验契约和实际导入。每个脚本有独立的全局区、事件队列和函数表槽。全局地址由脚本基址加偏移得到。 |
| 调用 | 静态方法调用把接收者作为首个参数。接口调用根据方法标识查找句柄，检查对应的槽位和实例代次后执行 `call_indirect`。 |
| 卸载 | 移除脚本在通道上的等待记录，清空队列、表项和全局根，再运行 GC。仍可从宿主或其他脚本访问的对象会保留。表槽复用后，旧的脚本回调会触发陷阱。 |

共享包较多时，宿主可以将符号、类型和函数挂起信息合并为 JSON，经 gzip 压缩和 Base64 编码后写入 `tablesGzip`。包声明和契约 ID 仍可直接读取。Go 链接器在校验指纹前会还原这些表。浏览器里的 `syscall/js` 宿主应配套部署同版本的 `web/javascript.js`。加载器使用 `DecompressionStream` 解压，也能读取原有的未压缩表。

**在浏览器中复用编译器。** 多包宿主可以在打开编辑器时调用一次 `exec.Context.Prepare`。宿主将显式指定的 `-share` 入口写入可选的 `roots` 字段，`paths` 还包含传递依赖。准备阶段解码入口包声明，建立宿主符号索引，并查找导出具体类型的方法记录。函数实现已编入宿主。缺少 `roots` 的旧版清单仍按需加载声明。

每次 `CompileFile` 或 `CompileFiles` 都会读取当前源码的导入，按需补全其他宿主包声明。每次编译独立进行类型检查、构建 SSA、实例化泛型、解析嵌入字段路径并生成代码。修复源码错误后可继续使用同一个上下文。更换运行中的宿主时要新建上下文。准备、源码生成、编译和实例化分别计时。

编译器会先确定宿主的静态地址，将可预先计算的类型初始化结果写入数据段，再压缩数据段。Wasm 在所有 Go 包初始化之前还原数据。如果解压需要的临时空间会超过配置的内存上限，编译器会保留未压缩的数据段。

**从 ABI v1、v2 或 v3 升级时，请同时重新构建宿主和脚本。** 仅修改函数体可保持 ABI v4 契约不变。旧版独立 Wasm 无需重建。跨包公开命名类型时，使用 `CompileHostPackages(files, paths...)` 列出共享包，包括提升方法的定义包。宿主须直接或间接导入这些包。脚本通过 Go 导出数据复用类型身份，可调用嵌入类型的方法，宿主也可通过反射调用脚本的回调。

### 在宿主应用中选择一个包供脚本导入

`CompileHost` 向脚本公开入口包。宿主应用还需要提供浏览器等环境调用的入口时，可以用 `CompileHostPackage` 选择一个直接或间接导入的包。假设宿主应用导入了 `example.org/stage`，以下代码将它作为脚本可以使用的接口。

```go
const path = "example.org/stage"
builder := go2wasm.New()
builder.Packages = map[string]map[string][]byte{path: stageFiles}
host, err := builder.CompileHostPackage(appFiles, path)
if err != nil {
    return err
}
guest, err := go2wasm.New().CompileGuest(scriptFiles, host)
```

应用和脚本共享该包初始化后的状态。入口包的导出函数仍可从 Wasm 调用，函数名须与所选包的导出函数区分开。只有所选包决定脚本可见的声明、契约指纹和公开回调顺序。只要该包的接口和函数表布局保持一致，原有脚本无需重新编译。编译脚本时应从宿主读取该包的声明，避免在 `Packages` 中重复提供该路径的源码。

### 回调如何等待事件

1. 应用为每类事件约定一个 `uint32` 编号和一个 `float64` 值。内置包 `github.com/go-wyvern/go2wasm/event` 提供一次性注册 `Once(id, f)`、持续注册 `On(id, f)` 和等待操作 `Wait(id)`。宿主与各脚本有各自的事件队列。
2. `Dispatch(ctx, id, value)` 驱动指定实例。匹配的回调依次执行。派发期间注册的新回调从后续事件开始生效。
3. 编译器在可能挂起的调用前拆分基本块。执行到 `Wait` 时，运行时逐层保存继续执行的位置和局部值，再把控制权还给调用方。等待中的调用链、闭包与捕获对象由队列经堆对象保持存活。
4. 等待的事件到达时，运行时恢复保存的调用链，`Wait` 返回本次传入的值。之前已完成的操作不会再次执行。一次性回调返回后移出队列。应用可在卸载脚本时取消其尚未恢复的任务。

### 事件派发与通道唤醒

脚本调用宿主方法时，方法内部注册的任务归当前脚本所有。`host.Dispatch` 只推进宿主自己的队列。SDK 要求事件值为有限的 `float64`，可以是负数。`event.Wait` 必须在调度中的任务或事件回调里调用，从普通同步入口直接等待会触发陷阱。

每次派发开始时，调度器对队列取快照，执行匹配的回调、等待本次事件的任务和已就绪的 goroutine。仍有任务等待通道时，调度器在该队列上最多再运行 1,024 轮以推进通信。这些额外轮次不会重复派发事件。等待 `event.Wait(42)` 的任务仍需事件 42，等待 `<-ch` 的任务需要发送或关闭通道。两种等待都在挂起时保存调用链。调度轮次上限无法中断始终不让出执行权的任务。

`event/event.go` 提供 Go 工具可识别的签名。go2wasm 编译时会生成对共享调度器的调用。标准 Go 编译器不提供这个运行时，直接调用这些声明会触发 panic。

### 通过 SDK 观察两帧的分数

在仓库根目录按第 6 节构建 CLI，然后编译 `examples/events`。宿主包 `example.org/stage` 约定事件 `0` 表示启动，事件 `1` 的值表示相邻帧间隔的秒数。`Stage.OnStart` 封装 `event.Once(0, f)`，`Stage.WaitNextFrame` 封装 `event.Wait(1)`。示例脚本直接调用这两个宿主方法。

```sh
./go2wasm build -buildmode=host -hostpath example.org/stage -o stage.wasm ./examples/events/host
./go2wasm build -buildmode=guest -host stage.wasm -o script.wasm ./examples/events/guest
./go2wasm run -host stage.wasm -func Setup -event 0 -event 1=0.016 -event 1=0.012 script.wasm 5
```

`Setup(5)` 注册闭包并返回预期分数 `15`，CLI 打印这个返回值。观察实际状态需要保留实例并逐次调用 `Value`。在新宿主上，注册后分数为 `0`。启动回调通过 `scorer` 接口调用 `Stage.Add` 加 5 分，然后等待事件 `1`。第一帧到达后，回调加上本地包 `example.org/script/rules` 计算的 10 分奖励并返回。第二帧到达时分数仍是 `15`，因为一次性回调已经完成。

在 Go 中导入 `context`、`fmt` 和 `github.com/go-wyvern/go2wasm`，把 `stage.wasm` 和 `script.wasm` 的内容依次传给 `play`。

```go
func play(ctx context.Context, stage, script []byte) error {
    host, err := go2wasm.New().NewHost(ctx, stage)
    if err != nil {
        return err
    }
    defer host.Close(ctx)
    guest, err := host.Load(ctx, script)
    if err != nil {
        return err
    }
    defer guest.Close(ctx)
    if _, err := guest.Call(ctx, "Setup", 5); err != nil {
        return err
    }
    steps := []struct {
        id    uint32
        value float64
    }{
        {0, 0},
        {1, 0.016},
        {1, 0.012},
    }
    for _, step := range steps {
        if err := guest.Dispatch(ctx, step.id, step.value); err != nil {
            return err
        }
        score, err := guest.Call(ctx, "Value")
        if err != nil {
            return err
        }
        fmt.Println(score[0]) // 5, 15, 15
    }
    return nil
}
```

### 在浏览器中编译宿主与脚本

打开在线编辑器，在浏览器控制台执行以下代码。`mode: "host"` 构建使用自定义导入路径的宿主，向 `run` 传入宿主字节就会按客体模式编译脚本。两个实例都在同一个执行 Worker 内，脚本收到指定事件后就能调用宿主函数。

```js
const sdk = await import("./go2wasm.js")
const host = await sdk.compile({
  mode: "host",
  hostPath: "example.org/numbers",
  files: {"host.go": `package numbers
func Twice(x int32) int32 { return 2 * x }`}
})
const guest = await sdk.run({
  host,
  files: {"main.go": `package main
import "example.org/numbers"
import "github.com/go-wyvern/go2wasm/event"
var total int32
func main() {
    event.Once(42, func() { total = numbers.Twice(21) })
}
func Total() int32 { return total }`}
})
try {
  await guest.dispatch(42, 0)
  console.log(await guest.call("Total"))  // 42
} finally {
  guest.stop()
}
```

若只编译脚本，可将脚本源码放在 `files` 中，调用 `await sdk.compile({mode: "guest", host, files})`。保存两个模块后，向 `sdk.run` 同时传入 `host` 和 `wasm` 就能跳过两次编译。每次运行都会创建一组新的宿主和脚本实例。需要替换脚本并保留已有宿主时，可以参考下方直接使用 WebAssembly API 的示例。

### 浏览器直接运行计分示例

通过 HTTP 提供计分示例的 `stage.wasm` 和 `script.wasm`，在浏览器控制台或模块脚本中执行下面的代码。每次 `__go2wasm_dispatch` 对应上面的一次 `guest.Dispatch`。实际应用可以由计时器、输入事件或浏览器帧回调决定派发时机。

```js
async function openModule(file, imports = {}) {
  const bytes = await (await fetch(file)).arrayBuffer()
  const {instance} = await WebAssembly.instantiate(bytes, imports)
  return instance.exports
}
const stage = await openModule("stage.wasm")
const script = await openModule("script.wasm", {host: stage})
script.Setup(5)
for (const [id, value] of [[0, 0], [1, 0.016], [1, 0.012]]) {
  script.__go2wasm_dispatch(id, value)
  console.log(script.Value()) // 5, 15, 15
}
script.__go2wasm_close()
```

### 只替换一个脚本

另一个示例 `examples/link` 演示两个脚本共用同一宿主。用第 6 节的动态链接命令生成 `host.wasm` 和 `guest.wasm`，在新的页面中执行以下代码。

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

### 运行边界

- 宿主与脚本共享线性内存。`CompileHost` 和 `CompileHostPackage` 的上限为 256 MiB，`CompileHostPackages` 的上限为 1 GiB。函数表默认分为 64 组，每组 256 个槽位。每个脚本占一组，可用 255 个槽位。宿主使用第一组，并按公开函数、方法和内部回调的数量连续预留更多组。例如，宿主需要 256 个回调槽位时会占用两组，剩下的空间可同时加载 62 个脚本。编译器至少会为脚本留出一组。
- 大型脚本可以用 `go build -tags go2wasm_wide ./cmd/go2wasm` 构建编译器，再用它编译 Host 和 Guest。此时每组有 4,096 个槽位，每个脚本可用 4,095 个，共享函数表预留 262,144 个表项。两种布局不能混用。
- Go SDK 串行执行调用、加载和卸载。导入不兼容时原宿主仍可用。执行陷阱或运行中的调用被取消时，SDK 会关闭整组实例。直接使用浏览器 API 时，发生陷阱后应主动丢弃整组实例。
- Go SDK 会复用最近卸载的相同 Wasm 实例，重新分配全局区并执行初始化。wazero 1.10.1 会为函数表保留参与过的实例引用。频繁替换为不同的二进制时，Go 进程内存可能增长到关闭宿主为止。线性内存统计不包括引擎本身。

## 6. 验证方法

- 关闭 cgo 构建，清空外部工具搜索路径后再编译示例。编译过程无需调用 Go 命令、LLVM、LLD 或外部汇编器。
- 用原生 Go 对照纯 Go 引擎和 JavaScript WebAssembly 引擎的执行结果，同时检查模块的导入表与导出函数。
- 在源码发生变化后重新运行保存的文件，测试无效模块、缺少导出和不支持的语法。
- 分开测量编译和引擎启动。小型标量示例用于验证正确性，并为后续比较提供基线。

使用 Go 1.26 或更高版本，克隆仓库后运行示例。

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

### 6.3 通道验证

[在线运行 Pipeline](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=channels)，与命令行中相同的 `examples/channels/main.go` 对照。示例测试会比较原生 Go 与 Wasm 结果。`web/go2wasm.test.mjs` 覆盖连续调用，并检查在全新浏览器上下文中加载已保存模块时是否跳过编译器下载。`TestLinkChannelWake` 验证脚本在宿主函数内等待、挂起期间执行 GC 和卸载时取消等待。

```sh
go test ./examples/channels
go test -run 'Test(CompileChannels|CompileSelect|Channel|LinkSharedChannel|LinkChannel)' .
./go2wasm run -func Pipeline ./examples/channels 4   # 30
./go2wasm build -o channels.wasm ./examples/channels
./go2wasm run -func Pipeline channels.wasm 10        # 385
```

### 6.2 异常处理验证

[打开 Timeout](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=unwind)。参数为 `0` 时，辅助函数触发 panic。后登记的函数先执行，恢复后设置默认值 `5`。先登记的函数再乘以 `1000`，最终得到 `5000`。参数为 `2` 时正常返回 `2000`。浏览器和 CLI 使用同一个 `examples/unwind/main.go`。

```sh
go test ./examples/unwind
go test -run 'Test(CompileDefers|CompileRangeDefers|NestedPanic|PanicGC|RuntimeRecovery|LinkUnwind|LinkSuspendDuringUnwind)' .
go run ./cmd/go2wasm run -func Timeout ./examples/unwind 0
go run ./cmd/go2wasm build -o unwind.wasm ./examples/unwind
go run ./cmd/go2wasm run -func Timeout unwind.wasm 2
```

### 6.1 语言特性验证

[在线示例](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=walk)与 CLI 读取同一个 `examples/language/main.go`。路径每走一遍，横向移动 3 个单位，纵向移动 1 个单位。走两遍，距离平方为 `6² + 2² = 40`。走三遍，结果为 `90`。测试对照原生 Go 的 5 组输入。浏览器测试还验证了加载保存的 Wasm 时没有下载编译器。

```sh
go test ./examples/language
go run ./cmd/go2wasm run -func Walk ./examples/language 2
go run ./cmd/go2wasm build -o walk.wasm ./examples/language
go run ./cmd/go2wasm run -func Walk walk.wasm 3
```

### 第五阶段的浏览器验证

运行上面的计数器示例。修改乘数后再从源码运行，确认结果随之变化，同时检查先前保存的字节仍然返回原结果。构建脚本会同时生成独立示例 `web/dist/calc.wasm`。用全新的浏览器配置打开本地页面，禁用网络缓存。在浏览器控制台运行下面的代码。

```js
const {run} = await import("./go2wasm.js")
const session = await run({wasm: "./calc.wasm", entry: "SumSquares", args: [10]})
console.log(session.result) // 385
session.stop()
```

网络记录中应没有 `compiler.worker.js`、`wasm_exec.js` 或 `compiler.wasm.gz` 请求。调用 `stop()` 后，确认执行 Worker 已退出，再次运行。

也可以通过 `npm install --no-save --no-package-lock playwright-core` 安装测试依赖，将 `CHROME_PATH` 设为 Chrome 可执行文件的路径，在仓库根目录运行 `node web/go2wasm.test.mjs web/dist` 进行自动化验证。

### 第四阶段的挂起与恢复测试

第 5 节的脚本适合逐步观察分数。`TestLinkSuspend` 检查跨模块嵌套调用、两次等待之间的 GC、卸载挂起任务和重新加载。`TestLinkGoTasks` 覆盖接口方法、闭包、嵌套任务与不同事件编号的等待。安装 Node.js 后，第二条命令会在 JavaScript 引擎中执行同类测试。

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^TestLink(Suspend|GoTasks)$' .
GOOS=js GOARCH=wasm go test -count=1 -v -run '^TestLinkWebAssemblyEvents' -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" .
```

### 第三阶段动态链接示例

`examples/link` 中的 Host 保存共享计数器，每个 Guest 有独立的调用次数。两个目录里的 `go.mod` 方便用原生 Go 检查示例，go2wasm 编译脚本时只需脚本源码和宿主二进制。

```sh
./go2wasm build -buildmode=host -o host.wasm ./examples/link/host
./go2wasm build -buildmode=guest -host host.wasm -o guest.wasm ./examples/link/guest
./go2wasm run -host host.wasm -func Step guest.wasm 5  # 11
CGO_ENABLED=0 go test -count=1 -v -run '^TestLink' .
GOOS=js GOARCH=wasm go test -count=1 -v -run '^TestLink' -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" .
```

第三阶段使用 ABI v1 构建时，得到 5,912 字节的 Host 和 1,159 字节的 Guest。Chrome 159 中两个脚本分别使用表槽 257 和 513。卸载前者后，后者仍能回调。全部卸载后，只剩宿主表项。继续重复加载、运行和卸载 100 次，线性内存保持在 320 KiB。

独立的 SDK 回归测试用 100 次重载触发 300 次 GC，卸载后存活堆块数为零。另有用例覆盖类型布局不匹配、缺失导入、旧回调失效，以及跨模块保留和释放指针。

### 第二阶段内存示例

`examples/memory` 生成的独立模块为 **5,563 字节**，导入表为空。示例每轮替换 8 个数组，仅在结构体切片中保留指向各数组最后一个元素的指针。`Simulate(10)` 在 CLI 和 Chrome 159 中均返回 `102256`。

| 场景 | 结果 |
|---|---|
| Chrome 159 在同一实例中循环调用 `Simulate(0/4/8/10)` 共 400 次 | 触发 2,200 次 GC，回收 21,589 个块，线性内存保持在 320 KiB。 |
| wazero 自动回收测试，分三次调用累计分配 1.5 MiB 缓冲区 | 自动回收 24 次，首轮和末轮线性内存均为 384 KiB。 |
| 断开全局根后回收两个互相引用的节点 | 存活块数归零。 |
| 在长度为 2、容量为 4 的切片上调用 `At(-1)` 和 `At(2)` | 两次均按长度检查并触发陷阱。 |

以上数字仅描述本例的 Wasm 线性内存，不含浏览器和编译器占用。安装 Node.js 后，也可以在 JavaScript 引擎中运行编译器并复现 400 次调用。

```sh
GOOS=js GOARCH=wasm go test -count=1 -v -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./examples/memory
```

### 第一阶段标量示例

第一阶段示例产物为 **288 字节**，导入表为空。CLI 和 Chrome 159 加载了同一份文件。下面列出在 Apple M5、Go 1.27.1、关闭 cgo 的条件下，三轮原生 Go 基准测试的中位数。

| 测量内容 | 单次耗时 |
|---|---:|
| 内存中编译源码，包含解析和 SSA 构建 | 28.34 µs |
| 创建新解释器、校验、实例化和关闭 | 14.36 µs |
| 复用已有解释器，校验、实例化和关闭模块 | 14.21 µs |
| 在已就绪的实例上调用 `SumSquares(10)` | 1.61 µs |

各行单独测量，启动耗时已经包含实例化。数据仅对应这个四函数示例，不包括命令行进程启动、浏览器下载或完整应用加载。
