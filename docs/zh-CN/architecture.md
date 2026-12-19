---
---
# 架构设计

[项目首页](../../README.md) · [技术设计](design.md) · [开发路线](roadmap.md) · [English](../architecture.md)

<!-- guide-body -->

go2wasm 以根包 SDK 为对外接口，CLI 也调用这套接口。**编译端和执行端只通过 Wasm 字节交接。** 应用可以在编辑时编译源码并保存模块，在另一台机器或另一个页面里直接加载，无需原始 Go 文件。

## 1. 目录与包边界

六个内部包负责生成并执行独立 Wasm 模块。

```text
go2wasm/
├── go2wasm.go          Engine 和 New
├── compile.go          Compile 和 CompileFiles
├── run.go              Run 和 Call
├── cmd/go2wasm/        命令入口、文件筛选与结果输出
├── internal/
│   ├── abi/            wasm32 类型尺寸、对齐和字段偏移
│   ├── runtime/        编译进 Wasm 的分配器、GC 和切片操作
│   ├── frontend/       Go 源文件 → 带类型的 Go SSA
│   ├── codegen/        SSA 函数 → Wasm 函数
│   ├── wasm/           模块结构、指令与二进制编码
│   └── engine/         加载并执行已有 Wasm
├── examples/
│   ├── memory/         内部指针、结构体切片、回收与越界
│   └── standalone/     同一程序的原生 Go 与 Wasm 对照
└── docs/               双语文档与 GitHub Pages
```

测试和被测代码放在同一个目录。后续将共享的测试输入放在 `testdata/`，性能负载放在 `benchmark/`，对外示例放在 `examples/`。编译器内部包不依赖任何示例应用。

## 2. 文件选择与类型检查

| 边界 | 输入 | 输出 |
|---|---|---|
| CLI 或 SDK 调用方 | 文件、目录或虚拟文件 | 选定的 Go 源文件内容 |
| `frontend.Build` | 按文件名组织的单个 Go 包 | SSA 包或诊断信息 |
| `codegen.Lower` | Go SSA | Wasm 函数、内存声明和启动入口 |
| `wasm.Encode` | Wasm 模块结构 | 独立 Wasm 二进制 |

CLI 对目录使用 js/wasm 构建条件筛选文件并关闭 cgo。SDK 调用方自行选择文件。对文件名排序能避免 Go map 的遍历顺序影响输出。

前端在内存里调用 `go/parser`、`go/types` 和 `golang.org/x/tools/go/ssa`。目标数据模型规定 `int` 和 `uint` 为 32 位，常量检查也遵守这一约定。构建标签决定哪些文件参与编译，类型布局单独定义。模块边界建议用明确位宽的类型。

## 3. 从 SSA 到 Wasm 字节

后端先为函数分配稳定的索引，使递归调用和对后续函数的引用可以直接解析。然后逐个函数生成指令。目前每次仍然编译整个包。

| 文件 | 职责 |
|---|---|
| `codegen/codegen.go` | 收集函数、分配索引、选择导出符号。 |
| `codegen/function.go` | 转换函数签名，分配局部变量，维护 GC 根。 |
| `codegen/call.go` | 处理静态调用与运行时内部指令。 |
| `codegen/memory.go` 和 `slice.go` | 计算地址，检查边界，生成读写和切片操作。 |
| `codegen/equal.go` | 逐字段、逐元素比较，跳过填充字节。 |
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

独立模块导出 Go 的公开函数和主包入口，Wasm 导入表为空。纯标量示例无需线性内存。需要内存时，编译器使用同一条 Go SSA 管线编译内置的 `internal/runtime` 源码，缓存生成的运行时函数，随程序一起写入模块。Wasm 的启动函数先初始化堆，再执行包变量初始化和 `init`，每个实例只执行一次。

### wasm32 内存布局

| 数据 | 表示 |
|---|---|
| 指针、`int`、`uint`、`uintptr` | 4 字节，地址 0 表示空指针。 |
| 数组和结构体 | 数组步长为元素大小，结构体按字段对齐并保留尾部填充，最大对齐为 8 字节。赋值时复制值。 |
| 切片 | 12 字节，依次为底层数据地址、长度和容量。复制切片会共享底层数组。 |
| 线性内存 | 前 256 字节预留给零值和元数据，其后依次为静态数据、256 KiB 影子栈和堆。整个实例的线性内存上限为 256 MiB。 |

可以用 `new` 和 `make` 分配对象，用 `append`、`copy` 和 `clear` 操作切片。切片扩容会复制原有元素。重叠拷贝使用 `memory.copy`。空指针解引用、下标越界、非法切片范围和内存耗尽都会触发 Wasm 陷阱。直接使用外部引擎时，应在陷阱后丢弃实例，避免继续使用没能正常退出的栈帧。

### 对象如何存活和回收

1. 分配器优先复用空闲块，必要时按 64 KiB 的页扩展内存。每个分配块按 8 字节对齐，交给程序前先清零。
2. 函数把持有引用的局部变量同步到影子栈。回收器从静态区和活动栈帧开始扫描，借助按地址排序的索引从字段或数组元素地址定位整个对象。即使函数返回后只剩 `&buf[255]`，数组仍能存活。
3. 初始分配预算为 64 KiB。预算用完后，下次分配前自动回收。以后按存活块总字节数调整预算，最低 64 KiB。也可以通过 `import "runtime"` 调用 `runtime.GC()`，这是当前唯一支持的导入接口。
4. 回收器同步标记可达对象，清扫不可达对象并合并相邻空闲块。循环引用可以被回收。存活对象的地址保持不变。空闲内存供后续分配复用，已经增长的 Wasm 线性内存不会缩小。

保守扫描可能把恰好落在对象地址范围的整数视为引用。局部引用槽在被覆盖或函数返回前也可能延长对象寿命。模块导出 `memory` 便于检查。外部保存的裸地址不会自动成为 GC 根，地址仅在原实例内、对象仍存活时有效。

### 调用边界

SDK 通过 `internal/engine` 调用纯 Go 引擎。每次调用都会创建新实例。`Run` 执行 `main`，`Call` 接收可取消的上下文、导出名和原始 Wasm 参数。i32 与 f32 占低 32 位，浮点参数可通过 Go 的 `math.Float32bits` 或 `math.Float64bits` 转换。

其他引擎也能直接实例化同一个文件。浏览器互操作测试把编译器输出的字节交给 JavaScript 的 WebAssembly API，独立验证产物格式。

## 5. 后续能力放在哪里

| 涉及的包 | 职责 |
|---|---|
| `internal/abi` | 在现有布局上扩展符号名、调用约定和版本化宿主契约。 |
| `internal/linker` | 解析符号、预留内存和函数表区间，完成客体重定位。 |
| `internal/runtime` | 在已有分配器和 GC 上扩展调度与跨模块引用管理。 |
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
./go2wasm build -o memory.wasm ./examples/memory
./go2wasm run -func Simulate memory.wasm 10    # 102256
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -v -count=1 -run 'Test(GC|Memory)' . ./examples/memory
CGO_ENABLED=0 go test -run '^$' -bench . -count=3 ./examples/standalone
```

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
