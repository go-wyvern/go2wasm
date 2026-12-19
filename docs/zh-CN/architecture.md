---
---
# 架构设计

[项目首页](../../README.md) · [技术设计](design.md) · [开发路线](roadmap.md) · [English](../architecture.md)

<!-- guide-body -->

go2wasm 以根包 SDK 为对外接口，CLI 也调用这套接口。**编译端和执行端只通过 Wasm 字节交接。** 应用可以在编辑时编译源码并保存模块，在另一台机器或另一个页面里直接加载，无需原始 Go 文件。

## 1. 目录与包边界

第一阶段使用四个内部包。后续目录随对应能力的实现逐步加入。

```text
go2wasm/
├── go2wasm.go          Engine 和 New
├── compile.go          Compile 和 CompileFiles
├── run.go              Run 和 Call
├── cmd/go2wasm/        命令入口、文件筛选与结果输出
├── internal/
│   ├── frontend/       Go 源文件 → 带类型的 Go SSA
│   ├── codegen/        SSA 函数 → Wasm 函数
│   ├── wasm/           模块结构、指令与二进制编码
│   └── engine/         加载并执行已有 Wasm
├── examples/
│   └── standalone/     同一程序的原生 Go 与 Wasm 对照
└── docs/               双语文档与 GitHub Pages
```

测试和被测代码放在同一个目录。后续将共享的测试输入放在 `testdata/`，性能负载放在 `benchmark/`，对外示例放在 `examples/`。编译器内部包不依赖任何示例应用。

## 2. 文件选择与类型检查

| 边界 | 输入 | 输出 |
|---|---|---|
| CLI 或 SDK 调用方 | 文件、目录或虚拟文件 | 选定的 Go 源文件内容 |
| `frontend.Build` | 按文件名组织的单个 Go 包 | SSA 包或诊断信息 |
| `codegen.Lower` | Go SSA | 有确定顺序的 Wasm 函数 |
| `wasm.Encode` | 函数签名、局部变量和指令 | 独立 Wasm 二进制 |

CLI 对目录使用 js/wasm 构建条件筛选文件并关闭 cgo。SDK 调用方自行选择文件。对文件名排序能避免 Go map 的遍历顺序影响输出。

前端在内存里调用 `go/parser`、`go/types` 和 `golang.org/x/tools/go/ssa`。目标数据模型规定 `int` 和 `uint` 为 32 位，常量检查也遵守这一约定。构建标签决定哪些文件参与编译，类型布局单独定义。模块边界建议用明确位宽的类型。

## 3. 从 SSA 到 Wasm 字节

后端先为函数分配稳定的索引，使递归调用和对后续函数的引用可以直接解析。然后逐个函数生成指令。第一阶段每次仍然编译整个包。

| 文件 | 职责 |
|---|---|
| `codegen/codegen.go` | 收集函数、分配索引、选择导出符号。 |
| `codegen/function.go` | 转换签名、分配局部变量、处理调用。 |
| `codegen/controlflow.go` | 转换分支、循环和 Phi 节点。 |
| `codegen/arithmetic.go` | 选择运算指令并处理 Go 的边界语义。 |
| `wasm/module.go` | 表示函数签名、局部变量、导出和指令流。 |
| `wasm/opcode.go` | 定义 Wasm 值类型与指令码，不引入 Go SSA。 |
| `wasm/encode.go` | 编码段长度、整数立即数和完整模块。 |

直线函数直接输出指令。遇到多个基本块时，用局部变量记录当前块编号，在循环内用 `br_table` 分派。跳转到下一个块之前，并行写入该块 Phi 节点的输入。例如 `x, y = y, x` 必须先读完两个旧值，再写回两个目标变量。

Go 和 Wasm 的整数语义有差异。例如左移量大于等于位宽时，Go 要求结果为零，Wasm 会截断移位量。最小有符号整数除以负一时，Go 要求结果仍是该最小值。这些差异由代码生成层处理，二进制编码器只负责 Wasm 格式。

## 4. 模块如何执行

```text
Compile / CompileFiles → Wasm 字节 → 保存到文件
                            ↓
文件或内嵌字节 → Run / Call → 执行引擎 → 结果或错误
```

独立模块导出 Go 公开函数和主包入口。第一阶段的标量子集无需外部导入、堆或 Go 运行时，执行时仍需要 Wasm 引擎。

SDK 通过 `internal/engine` 调用纯 Go 引擎。每次调用都会创建新实例。`Run` 执行 `main`，`Call` 接收可取消的上下文、导出名和原始 Wasm 参数。i32 与 f32 占低 32 位，浮点参数可通过 Go 的 `math.Float32bits` 或 `math.Float64bits` 转换。

其他引擎也能直接实例化同一个文件。浏览器互操作测试把编译器输出的字节交给 JavaScript 的 WebAssembly API，独立验证产物格式。

## 5. 后续能力放在哪里

| 计划中的包 | 职责 |
|---|---|
| `internal/abi` | 统一类型布局、符号名、调用约定和版本化宿主契约。 |
| `internal/linker` | 解析符号、预留内存和函数表区间，完成客体重定位。 |
| `internal/runtime` | 在模块内提供内存分配、GC、调度等 Go 运行时服务。 |
| `internal/cache` | 跟踪源码、编译选项、依赖变化和失效函数。 |

独立模块按需携带运行时。宿主导出运行时服务和应用 API，兼容的客体导入这些服务，并复用内存和函数表。共享可写内存要求双方互信。运行时还需要保证跨模块对象在回调结束前存活，之后才能安全卸载客体。

运行时随程序或宿主一起发布，执行引擎由嵌入环境提供。两者分开后，同一产物可以由不同引擎执行。宿主与客体动态链接、浏览器 Worker 和增量编译均属于后续阶段。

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
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -run '^$' -bench . -count=3 ./examples/standalone
```

第一阶段示例产物为 **288 字节**，导入表为空。CLI 和 Chrome 159 加载了同一份文件。下面列出在 Apple M5、Go 1.27.1、关闭 cgo 的条件下，三轮原生 Go 基准测试的中位数。

| 测量内容 | 单次耗时 |
|---|---:|
| 内存中编译源码，包含解析和 SSA 构建 | 28.34 µs |
| 创建新解释器、校验、实例化和关闭 | 14.36 µs |
| 复用已有解释器，校验、实例化和关闭模块 | 14.21 µs |
| 在已就绪的实例上调用 `SumSquares(10)` | 1.61 µs |

各行单独测量，启动耗时已经包含实例化。数据仅对应这个四函数示例，不包括命令行进程启动、浏览器下载或完整应用加载。
