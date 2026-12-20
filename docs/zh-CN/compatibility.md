---
---
# Go 兼容性

[架构设计](architecture.md) · [开发路线](roadmap.md) · [English](../compatibility.md)

<!-- guide-body -->

## 当前能运行什么

go2wasm 用 `go/types` 检查 Go 1.26 源码，再从 Go SSA 直接生成 Wasm。命令行、Go SDK 和浏览器 Worker 共用同一套导入器。按 Go 1.26.0 的 `js/wasm` 清单，176 个公开包里有 **67 个**可以离线导入并完成初始化。具体项目还需要对照所用 API，检查运行结果是否与原生 Go 一致。

[在线运行标准库示例](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=stdlib)。`Score(7)` 将四个测量值排序，打印 `samples [2 5 7 9]` 和 `mean 5.75`，返回 `6`。参数改成 `0` 再运行，浏览器会复用同一份 Wasm，结果变成 `4`。

```sh
go run ./cmd/go2wasm run -func Score ./examples/stdlib 7
go run ./cmd/go2wasm build -o score.wasm ./examples/stdlib
go run ./cmd/go2wasm run -func Score score.wasm 0
```

## 运行语义与 API 边界

| 范围 | 使用时需要注意 |
| --- | --- |
| 目标平台 | `int`、`uint` 和指针占 32 位，`int64`、`uint64` 保持 64 位。独立模块的线性内存上限为 1 GiB，宿主和客体共享 256 MiB。影子栈默认 256 KiB，入口包有直接递归的独立模块为 1 MiB。Wasm 引擎仍有调用栈上限。 |
| 类型 | 泛型可以实例化，宿主导出接口需要具体签名。反射依赖各模块生成的类型信息。暂不支持汇编和 cgo。 |
| `unsafe` | 布局、指针运算、切片及字符串视图使用 wasm32 偏移。调用方须保证底层对象存活。仅链接可信代码，无效指针可能覆盖共享运行时。 |
| 调度 | `sync`、`sync/atomic` 和通道基于单实例协作式调度。原子操作不能用于跨 Worker 同步。`GOMAXPROCS` 和 `NumCPU` 返回 1。 |
| `log` | 支持标准记录器、自定义输出、前缀、日期、文件和行号。标准输出和错误输出共用模块的输出缓冲区。 |
| `context` | 支持取消、取消原因、值、超时、截止时间和 `AfterFunc`。定时器使用模块的逻辑时钟。 |
| `runtime/debug` | `Stack`、`PrintStack` 读取当前任务的模块内调用栈。GC 统计来自 Wasm 分配器，不提供宿主暂停时间采样。`FreeOSMemory` 触发回收，Wasm 线性内存不会缩小。`ReadBuildInfo` 在没有链接器记录时返回 `false`。 |
| `reflect` 通道 | `MakeChan`、`Send`、`Recv`、`TrySend`、`TryRecv`、`Close` 和 `Select` 复用普通通道的调度与唤醒。`Select` 最多接受 65,536 个分支。 |
| `reflect` | 支持类型与字段查询、取值和赋值、构造类型、转换、`DeepEqual`、`Call` 和 `MakeFunc`。动态调用需要编译器生成对应签名的适配代码。跨模块方法集和动态嵌入方法仍有限制。 |
| `os` | 文件、目录和环境变量默认留在模块内，单文件上限 16 MiB。默认 `Args` 为 `["wasm"]`，标准输入初始为空，标准输出与错误输出共用缓冲区。`Exit` 跳过 defer，将退出码交给 SDK。原生 CLI 和 Go SDK 可显式提供只读的 `/goroot`。 |
| `fmt` | 支持常用格式、切片、结构体、map、`Stringer`、`Formatter`、`Scanner`、`%w` 和 `Scan` 系列。部分泛型值和边界格式仍有输出差异。 |
| `runtime` | 支持堆统计、当前任务在模块内的调用栈和源码位置。独立模块支持 `AddCleanup` 和直接传入 `*T` 与 `func(*T)` 的 `SetFinalizer`。显式 `GC` 调度就绪回调，保守扫描有时会延长对象寿命。`Goexit` 执行当前任务的延迟调用后退出。独立模块的 `MemProfile` 最多记录 1,024 种分配大小和调用栈组合。 |
| `time` | 提供日期、时区数据库、解析、格式化、定时器和 `Sleep`。默认本地时区是 UTC。SDK 在进入模块时同步宿主时间，未同步时从 Unix 纪元开始。协作式定时器推进逻辑时间，`Sleep` 不保证宿主经过相同时长。 |
| `encoding/binary` | 支持字节序、变长整数、定长整数、布尔、浮点数及对应切片。结构体和数组所需的反射编解码尚未接入。 |
| `sort` 与 `errors` | `sort.Slice*` 通过静态类型识别切片，`errors.As` 接收指向错误类型的指针。以 `any` 传参的代码可能需要调整。 |
| `runtime/pprof` | 仅支持 `goroutine` 文本快照。输出当前调用栈及其他任务数量，挂起任务没有完整调用栈。 |
| `testing` | 支持顺序子测试、清理和分配计数。完整的 `go test` 驱动和并行测试仍需外部工具。 |
| `syscall/js` | 独立模块可调用 JavaScript，并通过 `FuncOf` 同步回调 Go。原生端使用 goja，浏览器端需要为可信代码启用 `javascript: true`。可访问 Worker 的网络 API，不能直接访问页面 DOM。详见[宿主服务](architecture.md)。 |
| `runtime.GOROOT` | 默认返回空字符串。原生端在编译和运行时都指定 `-goroot` 或 `Engine.GOROOT` 后，可通过 `/goroot` 查看目录、读取元数据和文件。浏览器不支持此挂载。 |
| 宿主服务 | SDK 没有隐式的宿主文件系统或网络访问。`os/exec` 只在模块内查找命令，不能启动子进程。`syscall` 的进程和信号支持有限。未内置 `net/http`。 |

CLI 在调用成功后输出 `print`、`println` 和 `fmt.Print*` 的缓冲内容。Go 宿主可设置 `engine.Output = os.Stdout`，浏览器可传入 `run({ files, onOutput: s => console.log(s) })`。Go SDK 未设置输出时会丢弃内容。当前编译器生成的宿主和脚本共享同一个由 GC 跟踪的输出缓冲区。一起重建宿主和脚本后，跨模块调用和回调中的输出也能保持先后顺序。

## 差分测试

- `TestLinkLanguageCompatibility` 把 `testdata/compat/language.go` 的 44 个函数分别放到原生 Go、独立 Wasm 和链接后的 Guest 中执行，覆盖 `new(expr)`、泛型别名、函数迭代、嵌套移位、通道、闭包和异常恢复等场景。
- `TestLibraryCompatibility` 的 22 组用例与原生 Go 比较，覆盖 Unicode、正则、CSV、文本解析、数值转换和并发同步。数学、位运算、格式化、原子操作和 GC 另有专项测试。
- 原生 Go 编译测试程序并提供预期结果。被测模块都走 go2wasm 自己的 SSA 后端。标量示例没有 Wasm 导入项。使用可选服务的程序按需导入 `go2wasm.js.call` 或 `go2wasm.fs.read`。

## Go 1.26.0 官方用例

go2wasm 用自己的 SSA 后端编译 [Go 官方测试目录](https://github.com/golang/go/tree/go1.26.0/test)里的单文件程序，由 Go SDK 通过 wazero 执行 Wasm。本轮在 macOS arm64 上运行，使用 wazero 的原生执行后端。**946 / 946 个运行用例的输出与 Go 官方预期完全一致。** 通过率的分母保留了缺依赖和编译失败的用例。每组测试衡量不同能力，不能把结果相加当作完整 Go 的覆盖率。

| 结果 | `// run` | `// compile` | 标准库示例 |
| --- | ---: | ---: | ---: |
| 原始样本 | 1006 | 481 | 672 |
| 构建条件排除 | 60 | 5 | 0 |
| 没有预期输出 | 0 | 0 | 60 |
| 无法提取独立程序 | 0 | 0 | 2 |
| 适用样本 | 946 | 476 | 610 |
| 缺少依赖 | 0 | 1 | 13 |
| 编译失败 | 0 | 21 | 3 |
| 运行报错 | 0 | 0 | 2 |
| 输出不一致 | 0 | 0 | 8 |
| 通过 | 946 | 454 | 584 |
| **通过率** | **100%** | **95.4%** | **95.7%** |

[最新基准与 Wasm 体积](https://go-wyvern.github.io/go2wasm-bench/?lang=zh) · [下载运行与编译明细](https://go-wyvern.github.io/go2wasm-bench/api/testdir.csv) · [下载标准库示例明细](https://go-wyvern.github.io/go2wasm-bench/api/examples.csv)

本页保留 `10c1d44` 在 macOS arm64 的基线。上面的 CSV 跟踪最新归档的 CI 提交，基准网站会标明对应版本。

### 不同目录的表现

下表展示通过数与适用数。`fixedbugs` 包含 Go 历史缺陷的回归测试，`typeparam` 覆盖泛型，`chan` 覆盖通道。横线表示没有符合筛选条件的用例。顶层 141 个运行用例已包含在内。

| 目录 | `// run` | `// compile` |
| --- | ---: | ---: |
| `test/` | 132 / 132 | 8 / 12 |
| `ken/` | 40 / 40 | — |
| `chan/` | 17 / 17 | — |
| `interface/` | 11 / 11 | 1 / 1 |
| `dwarf/` | 1 / 1 | — |
| `fixedbugs/` | 583 / 583 | 400 / 417 |
| `abi/` | 14 / 14 | — |
| `typeparam/` | 140 / 140 | 41 / 42 |
| `typeparam/mdempsky/` | 8 / 8 | 4 / 4 |
| `simd/` | — | — |

### 如何判断结果

- **筛选范围**沿用 [Go 1.26.0 测试器](https://github.com/golang/go/blob/go1.26.0/src/cmd/internal/testdir/testdir_test.go)扫描的 14 个目录。从 2,650 个 Go 文件中选出 1,487 个只标注 `// run` 或 `// compile` 的单文件用例，再按 `js/wasm`、关闭 cgo 的构建条件筛选。没有执行多包目录、编译器专用参数、错误诊断匹配或汇编指令检查。
- **运行测试**直接编译原文件。调用 `main` 后将 CRLF 统一为 LF，逐字节比对同名 `.out` 文件。没有 `.out` 时应无输出。执行上限为每例 90 秒。最多四路并行，宿主负载可能影响耗时。CSV 保留本轮全部超时记录。
- **仅编译测试**给同一个包增加一个单独的空导出函数，满足独立模块入口要求。保留原文件，验证 Wasm 字节码，不执行包初始化或 `main`。没有实例化的泛型不会生成可执行代码。
- **标准库示例**来自 67 个可离线导入包的 `*_test.go`。`go/doc.Examples` 生成独立程序，保留文件名和行号。最多两个包并行，包内顺序执行。按 `Output` 或 `Unordered output` 注释核对输出，单例执行上限为 5 秒。排除 60 个没有预期输出的示例和 2 个无法提取独立程序的示例。这里仅覆盖标准库示例。

### 常用标准库包的实测结果

| 包 | 包级公开名称 | 官方示例通过 / 适用 | 支持的操作 |
| --- | ---: | ---: | --- |
| `syscall/js` | 20 / 20 | — | 属性、构造器、同步回调和字节数组复制 |
| `encoding/json` | 25 / 25 | 13 / 13 | 对象、结构体、流和 `RawMessage` |
| `encoding/xml` | 32 / 32 | 5 / 5 | 结构体标签、属性与流式编解码 |
| `math/big` | 25 / 25 | 14 / 14 | 任意精度整数、有理数与浮点数 |
| `log` | 27 / 27 | 2 / 2 | 标准日志、自定义记录器、文件与行号、`Fatal` 和 `Panic` |
| `runtime/debug` | 13 / 19 | — | 调用栈、GC 统计、内存与影子栈限制、解析构建信息 |
| `context` | 17 / 17 | 4 / 5 | 取消与原因、截止时间、超时、键值传递、`AfterFunc` |
| `runtime` | 33 / 51 | 2 / 2 | `Goexit`、异常展开、堆采样、终结器和调用栈 |
| `reflect` | 72 / 76 | 8 / 8 | `TypeAssert`、动态类型、`MakeFunc`、`MakeChan`、阻塞与非阻塞收发、关闭、`Select` |
| `os` | 86 / 119 | 5 / 9 | 内存文件、只读 Go 源码树、环境变量、标准输入输出和退出码 |
| `fmt` | 29 / 29 | 17 / 17 | 复合类型打印、`Formatter`、`Scanner` 和 `Scan` 系列 |
| `time` | 73 / 73 | 36 / 39 | 日期、格式化、解析、时区数据库和虚拟定时器 |
| `runtime/trace` | 10 / 13 | — | 用户任务、区间和日志事件 |
| `flag` | 44 / 44 | 1 / 5 | 命令行参数、`FlagSet` 和自定义值 |
| `math/rand` | 23 / 23 | 2 / 2 | 伪随机数源和可复现的有种子序列 |
| `go/ast` | 108 / 108 | 0 / 4 | 语法树遍历、过滤与输出 |
| `go/token` | 96 / 96 | 0 / 1 | 标记、文件集合与源码位置 |
| `go/scanner` | 7 / 7 | 1 / 1 | Go 源码的词法分析 |
| `path/filepath` | 27 / 27 | 10 / 10 | 路径处理和模块内的目录遍历 |
| `io/ioutil` | 8 / 8 | 1 / 2 | 内存中的文件和流 |
| `crypto/md5` | 4 / 4 | 2 / 2 | 校验和 |
| `os/exec` | 7 / 9 | — | 在模块内查找可执行文件，无法启动进程 |
| `syscall` | 234 / 318 | — | 错误、常量、模块环境和工作目录 |
| `testing` | 8 / 27 | — | 顺序子测试、清理和 `AllocsPerRun` |
| `runtime/pprof` | 3 / 14 | — | 当前调用栈与协作任务数量的文本快照 |

包级名称统计不包括方法。示例按 Go 1.26.0 的预期输出检查。破折号表示没有带预期输出的适用示例。`runtime/debug` 的堆限制作用于 Wasm 分配器，`context` 超时使用模块内的逻辑时钟。

### 最后两个运行用例如何通过

沿用相同的源码、构建条件、超时和输出比对规则。与上一轮逐行比较，原有 944 个通过项全部保留，只有下表两行的结果改变。

| 运行用例 | 上轮 | 本轮验证 |
| --- | --- | --- |
| `winbatch.go` | 运行报错 | 通过。挂载真实的 Go 源码树，读取 `src/all.bat`，遍历目录并检查批处理文件的 CRLF 换行。另用临时目录加入错误换行符，程序能指出文件并以非零状态退出。 |
| `fixedbugs/issue38093.go` | 缺少依赖 | 通过。程序交替处理定时器和通道事件，经 `js.FuncOf`、`Function.New` 和 `Invoke` 同步回调 Go，最终以状态码 0 退出。 |

### 如何理解 100%

这个比例只覆盖按 `js/wasm` 构建条件筛选的单文件 `// run` 样本。以下三项的输出符合预期，但没有覆盖全部行为。

- `const7.go` 在 `js` 平台提前返回。
- `fixedbugs/issue13268.go` 接受找不到 `go` 命令的错误，没有验证编译器诊断。
- `sigchld.go` 忽略 `syscall.Kill` 返回的 `ENOSYS`，没有实际发送信号。

如果将这三项计为失败，结果是 **943 / 946（99.7%）**。仅编译样本和标准库示例仍有未通过项，见上方 CSV。`syscall/js.ExampleFuncOf` 没有预期输出，没有计入标准库示例通过数。

CSV 记录原生 Go SDK 的结果。另在 Chrome 159 用 Web SDK 分别从源码和保存的 Wasm 运行了原版 `issue38093.go`。两次均正常退出，额外一次计数运行记录到 648 次 Go 回调。回调数受定时器调度影响。浏览器回归还检查了内存文件系统中的 JSON 读写，以及从源码和保存的 Wasm 取消任务时的 `worker stopped` 输出。复测时建议单独运行官方用例，避免其他高负载任务影响耗时。

### 尚未提供的包级名称

以 Go 1.26.0 的 `js/wasm` 导出数据为准。名称统计不验证签名和行为。

- **`reflect`** · `FuncOf`、`SliceAt`、`ValueError`、`VisibleFields`
- **`runtime`** · `BlockProfile`、`BlockProfileRecord`、`CPUProfile`、`GoroutineProfile`、`LockOSThread`、`MutexProfile`、`NumCgoCall`、`Pinner`、`ReadTrace`、`SetBlockProfileRate`、`SetCPUProfileRate`、`SetCgoTraceback`、`SetDefaultGOMAXPROCS`、`SetMutexProfileFraction`、`StartTrace`、`StopTrace`、`ThreadCreateProfile`、`UnlockOSThread`
- **`runtime/debug`** · `CrashOptions`、`SetCrashOutput`、`SetMaxThreads`、`SetPanicOnFault`、`SetTraceback`、`WriteHeapDump`
- **`runtime/trace`** · `FlightRecorder`、`FlightRecorderConfig`、`NewFlightRecorder`
- **`os`** · `Chown`、`CopyFS`、`ErrNoHandle`、`ErrProcessDone`、`Executable`、`FindProcess`、`Getegid`、`Geteuid`、`Getgid`、`Getgroups`、`Getpid`、`Getppid`、`Getuid`、`Hostname`、`Interrupt`、`Kill`、`Lchown`、`Link`、`NewFile`、`NewSyscallError`、`OpenInRoot`、`OpenRoot`、`Pipe`、`ProcAttr`、`Process`、`ProcessState`、`Root`、`Signal`、`StartProcess`、`Symlink`、`SyscallError`、`UserCacheDir`、`UserConfigDir`

### 本地复现

在与 go2wasm 同级的 [go2wasm-bench](https://github.com/go-wyvern/go2wasm-bench) 仓库根目录运行。最后一条命令会下载并按 SHA-256 校验 Go 1.26.0 官方源码包，在临时目录解压测试，结束后清理并保留两份 CSV。有可信的本地源码时可把 `GO2WASM_GO_TEST` 指向它的 `test` 目录，跳过源码包下载。日常 `go test ./...` 不会触发这项下载。测试用到当前 Go 1.26.0 工具链的 `runtime.GOROOT()`，请使用包含 `src/all.bat` 的完整安装。脚本检查 80 个指定的运行用例和至少 537 个标准库示例是否通过，要求运行用例通过率达到 100%，并单独检查 `log`、`context`、`encoding/json`、`encoding/xml`、`fmt`、`math/big`、`os`、`reflect`、`runtime` 和 `time` 的最低通过数。查看明细可了解全部结果。

```sh
(cd ../go2wasm && CGO_ENABLED=0 go test ./...)
sh scripts/test-go.sh ../go2wasm audit
GO2WASM_REPORT_DIR=./out sh scripts/test-go.sh ../go2wasm
```

## 标准库清单

以 Go 1.26.0 的 `js/wasm` 为参照，关闭 cgo。176 个公开包中，67 个通过检查，109 个未内置，已提供的包中有 0 个初始化失败。

每个包单独用离线 SDK 编译空导入并运行空的 main 函数，检查包初始化。名称统计只比较包级公开标识符，不包括方法，也不校验签名或行为。

[按提交查看各包的导入与初始化结果、Wasm 体积和运行耗时](https://go-wyvern.github.io/go2wasm-bench/?lang=zh#stdlib)

| 包 | 编译和运行 | 已提供名称 / 上游名称 |
| --- | --- | ---: |
| `bufio` | 通过 | 25 / 25 |
| `bytes` | 通过 | 64 / 64 |
| `cmp` | 通过 | 4 / 4 |
| `container/heap` | 通过 | 6 / 6 |
| `container/list` | 通过 | 3 / 3 |
| `container/ring` | 通过 | 2 / 2 |
| `context` | 通过 | 17 / 17 |
| `crypto/md5` | 通过 | 4 / 4 |
| `encoding` | 通过 | 6 / 6 |
| `encoding/ascii85` | 通过 | 6 / 6 |
| `encoding/base32` | 通过 | 9 / 9 |
| `encoding/base64` | 通过 | 11 / 11 |
| `encoding/binary` | 通过 | 22 / 22 |
| `encoding/csv` | 通过 | 9 / 9 |
| `encoding/hex` | 通过 | 14 / 14 |
| `encoding/json` | 通过 | 25 / 25 |
| `encoding/pem` | 通过 | 4 / 4 |
| `encoding/xml` | 通过 | 32 / 32 |
| `errors` | 通过 | 7 / 7 |
| `flag` | 通过 | 44 / 44 |
| `fmt` | 通过 | 29 / 29 |
| `go/ast` | 通过 | 108 / 108 |
| `go/scanner` | 通过 | 7 / 7 |
| `go/token` | 通过 | 96 / 96 |
| `go/version` | 通过 | 3 / 3 |
| `hash` | 通过 | 5 / 5 |
| `hash/adler32` | 通过 | 3 / 3 |
| `hash/crc64` | 通过 | 8 / 8 |
| `hash/fnv` | 通过 | 6 / 6 |
| `io` | 通过 | 52 / 52 |
| `io/fs` | 通过 | 48 / 48 |
| `io/ioutil` | 通过 | 8 / 8 |
| `iter` | 通过 | 4 / 4 |
| `log` | 通过 | 27 / 27 |
| `maps` | 通过 | 10 / 10 |
| `math` | 通过 | 97 / 97 |
| `math/big` | 通过 | 25 / 25 |
| `math/bits` | 通过 | 50 / 50 |
| `math/cmplx` | 通过 | 27 / 27 |
| `math/rand` | 通过 | 23 / 23 |
| `os` | 通过 | 86 / 119 |
| `os/exec` | 通过 | 7 / 9 |
| `path` | 通过 | 9 / 9 |
| `path/filepath` | 通过 | 27 / 27 |
| `reflect` | 通过 | 72 / 76 |
| `regexp` | 通过 | 9 / 9 |
| `regexp/syntax` | 通过 | 78 / 78 |
| `runtime` | 通过 | 33 / 51 |
| `runtime/debug` | 通过 | 13 / 19 |
| `runtime/pprof` | 通过 | 3 / 14 |
| `runtime/trace` | 通过 | 10 / 13 |
| `slices` | 通过 | 40 / 40 |
| `sort` | 通过 | 22 / 22 |
| `strconv` | 通过 | 38 / 38 |
| `strings` | 通过 | 60 / 60 |
| `sync` | 通过 | 12 / 12 |
| `sync/atomic` | 通过 | 47 / 47 |
| `syscall` | 通过 | 234 / 318 |
| `syscall/js` | 通过 | 20 / 20 |
| `testing` | 通过 | 8 / 27 |
| `text/scanner` | 通过 | 21 / 21 |
| `text/tabwriter` | 通过 | 9 / 9 |
| `time` | 通过 | 73 / 73 |
| `unicode` | 通过 | 294 / 294 |
| `unicode/utf16` | 通过 | 7 / 7 |
| `unicode/utf8` | 通过 | 19 / 19 |
| `unsafe` | 通过 | 9 / 9 |

### 未内置的包

`archive/tar`, `archive/zip`, `compress/bzip2`, `compress/flate`, `compress/gzip`, `compress/lzw`, `compress/zlib`, `crypto`, `crypto/aes`, `crypto/cipher`, `crypto/des`, `crypto/dsa`, `crypto/ecdh`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/elliptic`, `crypto/fips140`, `crypto/hkdf`, `crypto/hmac`, `crypto/hpke`, `crypto/mlkem`, `crypto/mlkem/mlkemtest`, `crypto/pbkdf2`, `crypto/rand`, `crypto/rc4`, `crypto/rsa`, `crypto/sha1`, `crypto/sha256`, `crypto/sha3`, `crypto/sha512`, `crypto/subtle`, `crypto/tls`, `crypto/x509`, `crypto/x509/pkix`, `database/sql`, `database/sql/driver`, `debug/buildinfo`, `debug/dwarf`, `debug/elf`, `debug/gosym`, `debug/macho`, `debug/pe`, `debug/plan9obj`, `embed`, `encoding/asn1`, `encoding/gob`, `expvar`, `go/build`, `go/build/constraint`, `go/constant`, `go/doc`, `go/doc/comment`, `go/format`, `go/importer`, `go/parser`, `go/printer`, `go/types`, `hash/crc32`, `hash/maphash`, `html`, `html/template`, `image`, `image/color`, `image/color/palette`, `image/draw`, `image/gif`, `image/jpeg`, `image/png`, `index/suffixarray`, `log/slog`, `log/syslog`, `math/rand/v2`, `mime`, `mime/multipart`, `mime/quotedprintable`, `net`, `net/http`, `net/http/cgi`, `net/http/cookiejar`, `net/http/fcgi`, `net/http/httptest`, `net/http/httptrace`, `net/http/httputil`, `net/http/pprof`, `net/mail`, `net/netip`, `net/rpc`, `net/rpc/jsonrpc`, `net/smtp`, `net/textproto`, `net/url`, `os/signal`, `os/user`, `plugin`, `runtime/coverage`, `runtime/metrics`, `runtime/race`, `structs`, `testing/cryptotest`, `testing/fstest`, `testing/iotest`, `testing/quick`, `testing/slogtest`, `testing/synctest`, `text/template`, `text/template/parse`, `time/tzdata`, `unique`, `weak`

在 go2wasm-bench 根目录执行 `sh scripts/test-go.sh ../go2wasm audit` 可生成英文清单。统计已排除命令行程序、内部包及 vendor 依赖。
