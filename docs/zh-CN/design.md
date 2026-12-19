---
---
# go2wasm 技术设计

[项目首页](../../readme_zh.md) · [应用场景](use-cases.md) · [架构设计](architecture.md) · [开发路线](roadmap.md) · [English](../design.md)

<!-- guide-body -->

**第三阶段支持独立运行和 Host / Guest 动态链接。** 浏览器内编译与执行已经过验证，打包为 Worker 和增量编译仍在规划中。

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

**前端**使用 `go/parser`、`go/types` 与 `golang.org/x/tools/go/ssa`。一个输入集合表示一个已选好文件的包。后续由包解析器提供依赖的类型信息和可用符号。SDK 无需访问本地 Go 模块缓存。

**后端**把 SSA 的值映射到 Wasm 参数、局部变量和操作数栈。当前使用 `loop`、`block`、`br_table` 分派基本块，在前驱边上并行赋值给 Phi 变量。直线函数直接输出指令。后续依据测量决定哪些控制流需要进一步结构化。

**二进制编码器**写入类型、函数、导出和代码段，按需添加内存段与启动段。模块有外部依赖时才引入导入段。Go 的大位移、有符号除法溢出等语义需要显式转换。遇到无法保持语义的操作，编译器应报告源位置和原因。

**执行器**加载 Wasm 字节。桌面端可以接入纯 Go 引擎，浏览器使用内置 WebAssembly API。引擎决定如何解释或编译 Wasm 指令。SDK 的 `Run` 负责校验、实例化和调用入口。

## 三、两种运行方式，三种构建产物

| 构建模式 | 产物职责 | 运行条件 |
|---|---|---|
| `standalone` | 程序按需携带分配器和 GC。 | Wasm 引擎。导入表为空。 |
| `host` | 包含长期存在的服务和运行时，导出受支持的接口和契约。 | 先创建宿主实例，再加载兼容的客体。 |
| `guest` | 包含脚本逻辑和对宿主的导入。 | 需要满足指定契约的宿主。 |

`host` 和 `guest` 是两个 Wasm 模块实例。宿主提供可复用的内存和函数表，客体按约定导入。二者引用同一个内存对象即可，不要求使用跨线程共享内存。宿主需要管理每个客体可用的数据区和表项，避免地址或索引冲突。

### 宿主契约

构建 Host 时，编译器把公开函数签名、关联类型声明、ABI 版本和指纹写进 `go2wasm.link` 自定义段。构建 Guest 时，前端读取这个段并为 `import "host"` 提供类型信息。只需要 `host.wasm`，不需要提供宿主源码，也无需再次编译分配器和 GC。

同一契约下可以独立更新函数实现。签名、字段布局和 ABI 版本必须相容。SDK 在运行脚本初始化之前验证契约与实际导入。浏览器直接实例化时，带契约指纹的导入名也会阻止错误的组合。

在模块之间传递指针和切片时，双方引用同一片线性内存。脚本可以把包级函数传给宿主，宿主通过函数表发起同步回调。释放脚本时先清理表项和全局根，再触发一次回收。共享写权限只适合互信的模块。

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
```

默认模式是 `standalone`。编译时的 `-host` 提供契约，运行时的 `-host` 指定要实例化的宿主。CLI 负责文件读取和参数处理，编译与执行走同一套根包 API。

| 当前 Go SDK 接口 | 职责 |
|---|---|
| `go2wasm.New()` | 创建编译和执行入口。 |
| `engine.Compile(filename, src)` | 编译单个 Go 文件，返回 Wasm 字节和错误。 |
| `engine.CompileFiles(files)` | 将 `map[string][]byte` 作为一个包编译，返回相同格式的字节和错误。 |
| `engine.Run(module)` | 调用独立模块导出的 `main`。 |
| `engine.Call(ctx, module, name, args...)` | 调用指定导出函数，返回结果或错误，允许取消。 |
| `engine.CompileHost(files)` | 构建宿主并写入契约。 |
| `engine.CompileGuest(files, hostBytes)` | 按保存的宿主契约编译脚本。 |
| `engine.NewHost(ctx, hostBytes)` | 启动一个持久宿主。 |
| `host.Load(ctx, guestBytes)` | 加载一份脚本，返回独立的 Guest 句柄。 |
| `host.Call` 和 `guest.Call` | 通过 `ctx, name, args...` 调用导出函数，保留状态。 |
| `guest.Close(ctx)` 和 `host.Close(ctx)` | 分别卸载单个脚本或关闭整组实例。 |

发布时保存编译返回的 Wasm 字节。独立模块使用 `Run` 或 `Call`。链接模式从 `NewHost` 和 `Load` 开始，替换某个脚本时保留原宿主。

## 五、浏览器与缓存

| 输入 | 编译端 | 执行端 |
|---|---|---|
| 源码 | Worker 内完成编译，转移模块字节后可终止 Worker。 | 主线程或执行 Worker 校验并装载模块。 |
| 预编译模块 | 无需加载编译器。 | 校验并装载同一格式的模块。 |
| 预编译模块与宿主不兼容 | 默认返回错误，应用可显式请求从源码重建。 | 不运行有问题的客体。 |

应用若缓存编译结果，缓存键至少覆盖选中的源码、编译器版本、目标选项、依赖指纹与宿主契约。运行时资源只有在参与代码生成时才需要影响缓存。一次运行和一次编译各有独立生命周期，停止实例无需删除保存的模块。

## 六、当前边界与待定事项

目标为 wasm32。`int`、`uint`、`uintptr` 和指针占 32 位。可在单个包中使用全局变量、`init`、静态调用、多返回值、数组、结构体、指针和切片。模块导出 Go 公开函数以及主包的 `main`。独立模式下 SDK 每次调用都会创建新实例，对外参数和返回值建议使用固定位宽的标量。

支持 `runtime.GC()` 和脚本中的 `import "host"`。自动回收无需导入。当前只支持同步的包级函数回调。通用包解析、方法、闭包、并发、可挂起回调和增量编译仍待实现。

已有的第三方 Wasm 需要单独做契约和互操作验证。
