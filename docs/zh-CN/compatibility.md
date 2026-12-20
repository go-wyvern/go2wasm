---
---
# Go 兼容性

[架构设计](architecture.md) · [开发路线](roadmap.md) · [English](../compatibility.md)

<!-- guide-body -->

## 当前能运行什么

go2wasm 用 `go/types` 检查 Go 1.26 源码，再从 Go SSA 直接生成 Wasm。命令行、Go SDK 和浏览器 Worker 共用同一套导入器。按 Go 1.26.0 的 `js/wasm` 清单，176 个公开包里有 **47 个**可以离线导入并完成初始化。具体项目还需要对照所用 API，检查运行结果是否与原生 Go 一致。

[在线运行标准库示例](https://go-wyvern.github.io/go2wasm/play/?lang=zh&example=stdlib)。`Score(7)` 将四个测量值排序，打印 `samples [2 5 7 9]` 和 `mean 5.75`，返回 `6`。参数改成 `0` 再运行，浏览器会复用同一份 Wasm，结果变成 `4`。

```sh
go run ./cmd/go2wasm run -func Score ./examples/stdlib 7
go run ./cmd/go2wasm build -o score.wasm ./examples/stdlib
go run ./cmd/go2wasm run -func Score score.wasm 0
```

## 运行语义与 API 边界

| 范围 | 使用时需要注意 |
| --- | --- |
| 目标平台 | `int`、`uint` 和指针占 32 位，`int64`、`uint64` 保持 64 位。线性内存上限为 256 MiB，调用栈有限。 |
| 类型 | 泛型可以实例化，宿主导出接口需要具体签名。反射依赖各模块生成的类型信息。暂不支持汇编和 cgo。 |
| `unsafe` | 布局、指针运算、切片及字符串视图使用 wasm32 偏移。调用方须保证底层对象存活。仅链接可信代码，无效指针可能覆盖共享运行时。 |
| 调度 | `sync`、`sync/atomic` 和通道基于单实例协作式调度。原子操作不能用于跨 Worker 同步。`GOMAXPROCS` 和 `NumCPU` 返回 1。 |
| `reflect` | 支持类型与字段查询、取值和赋值、构造类型、转换、`DeepEqual`、`Call` 和 `MakeFunc`。动态调用需要编译器生成对应签名的适配代码。跨模块方法集和动态嵌入方法仍有限制。 |
| `os` | 文件、目录和环境变量只存在于模块内，单文件上限 16 MiB。默认 `Args` 为 `["wasm"]`，标准输入初始为空，标准输出与错误输出共用缓冲区。`Exit` 跳过 defer，将退出码交给 SDK。无法直接操作宿主文件、符号链接或进程。 |
| `fmt` | 支持常用格式、切片、结构体、map、`Stringer`、`Formatter`、`Scanner`、`%w` 和 `Scan` 系列。部分泛型值和边界格式仍有输出差异。 |
| `runtime` | 支持堆统计、当前任务在模块内的调用栈和源码位置。独立模块支持 `AddCleanup` 和直接传入 `*T` 与 `func(*T)` 的 `SetFinalizer`。显式 `GC` 调度就绪回调，保守扫描有时会延长对象寿命。`Goexit` 和内存采样仍未实现。 |
| `time` | 提供日期、时区数据库、解析、格式化、定时器和 `Sleep`。默认本地时区是 UTC。SDK 在进入模块时同步宿主时间，未同步时从 Unix 纪元开始。协作式定时器推进逻辑时间，`Sleep` 不保证宿主经过相同时长。 |
| `encoding/binary` | 支持字节序、变长整数、定长整数、布尔、浮点数及对应切片。结构体和数组所需的反射编解码尚未接入。 |
| `sort` 与 `errors` | `sort.Slice*` 通过静态类型识别切片，`errors.As` 接收指向错误类型的指针。以 `any` 传参的代码可能需要调整。 |
| 宿主服务 | SDK 不会自动访问宿主文件系统或网络。应用依赖需要显式提供。`net/http` 和 `encoding/json` 等包仍有缺口。 |

CLI 在调用成功后输出 `print`、`println` 和 `fmt.Print*` 的缓冲内容。Go 宿主可设置 `engine.Output = os.Stdout`，浏览器可传入 `run({ files, onOutput: s => console.log(s) })`。Go SDK 未设置输出时会丢弃内容。当前编译器生成的宿主和脚本共享同一个由 GC 跟踪的输出缓冲区。一起重建宿主和脚本后，跨模块调用和回调中的输出也能保持先后顺序。

## 差分测试

- `TestLinkLanguageCompatibility` 把 `testdata/compat/language.go` 的 44 个函数分别放到原生 Go、独立 Wasm 和链接后的 Guest 中执行，覆盖 `new(expr)`、泛型别名、函数迭代、嵌套移位、通道、闭包和异常恢复等场景。
- `TestLibraryCompatibility` 的 22 组用例与原生 Go 比较，覆盖 Unicode、正则、CSV、文本解析、数值转换和并发同步。数学、位运算、格式化、原子操作和 GC 另有专项测试。
- 原生 Go 编译测试程序并提供预期结果。被测模块都走 go2wasm 自己的 SSA 后端。保存的独立示例没有 Wasm 导入项。

## Go 1.26.0 官方用例

go2wasm 用自己的 SSA 后端编译 [Go 官方测试目录](https://github.com/golang/go/tree/go1.26.0/test)里的单文件程序，用 go2wasm 的 Go SDK 通过 wazero 解释执行 Wasm。**857 / 946 个运行用例的输出与 Go 官方预期完全一致。** 通过率的分母保留了缺依赖和编译失败的用例。每组测试衡量不同能力，不能把结果相加当作完整 Go 的覆盖率。

| 结果 | `// run` | `// compile` | 标准库示例 |
| --- | ---: | ---: | ---: |
| 原始样本 | 1006 | 481 | 573 |
| 构建条件排除 | 60 | 5 | 0 |
| 没有预期输出 | 0 | 0 | 29 |
| 适用样本 | 946 | 476 | 544 |
| 缺少依赖 | 38 | 3 | 35 |
| 编译失败 | 11 | 21 | 0 |
| 运行报错 | 27 | 0 | 0 |
| 超时 | 6 | 0 | 0 |
| 输出不一致 | 7 | 0 | 7 |
| 通过 | 857 | 452 | 502 |
| **通过率** | **90.6%** | **95.0%** | **92.3%** |

[下载编译与运行明细 CSV](../assets/go1.26.0/testdir.csv) · [下载标准库示例明细 CSV](../assets/go1.26.0/examples.csv)

### 不同目录的表现

下表展示通过数与适用数。`fixedbugs` 包含 Go 历史缺陷的回归测试，`typeparam` 覆盖泛型，`chan` 覆盖通道。横线表示没有符合筛选条件的用例。顶层 141 个运行用例已包含在内。

| 目录 | `// run` | `// compile` |
| --- | ---: | ---: |
| `test/` | 110 / 132 | 8 / 12 |
| `ken/` | 38 / 40 | — |
| `chan/` | 15 / 17 | — |
| `interface/` | 11 / 11 | 1 / 1 |
| `dwarf/` | 1 / 1 | — |
| `fixedbugs/` | 529 / 583 | 398 / 417 |
| `abi/` | 13 / 14 | — |
| `typeparam/` | 133 / 140 | 41 / 42 |
| `typeparam/mdempsky/` | 7 / 8 | 4 / 4 |
| `simd/` | — | — |

### 如何判断结果

- **筛选范围**沿用 [Go 1.26.0 测试器](https://github.com/golang/go/blob/go1.26.0/src/cmd/internal/testdir/testdir_test.go)扫描的 14 个目录。从 2,650 个 Go 文件中选出 1,487 个只标注 `// run` 或 `// compile` 的单文件用例，再按 `js/wasm`、关闭 cgo 的构建条件筛选。没有执行多包目录、编译器专用参数、错误诊断匹配或汇编指令检查。
- **运行测试**直接编译原文件。调用 `main` 后将 CRLF 统一为 LF，逐字节比对同名 `.out` 文件。没有 `.out` 时应无输出。执行上限为每例 90 秒。最多四路并行，宿主负载可能影响耗时。CSV 保留本轮全部超时记录。本次新增 147 个输出正确的用例，原来通过的 711 个用例中只有 `divmod.go` 超时。
- **仅编译测试**给同一个包增加一个单独的空导出函数，满足独立模块入口要求。保留原文件，验证 Wasm 字节码，不执行包初始化或 `main`。没有实例化的泛型不会生成可执行代码。
- **标准库示例**来自 47 个内置包的 `*_test.go`。`go/doc.Examples` 生成单独可运行的程序，按 Go 的 `Output` 或 `Unordered output` 注释检查结果，单例执行上限为 5 秒。未标注预期结果的 29 个示例不计入分母。这里没有运行整个标准库的单元测试。

### 五个常用包的实测结果

| 包 | 公开名称 | 示例通过 / 适用 | 当前能力 |
| --- | ---: | ---: | --- |
| `reflect` | 64 / 76 | 7 / 8 | 读写字段、类型构造、转换、深度比较、动态调用和 `MakeFunc` |
| `os` | 85 / 119 | 5 / 9 | 模块内存文件系统、环境变量、标准输入输出和退出码 |
| `fmt` | 29 / 29 | 17 / 17 | 复合类型打印、`Formatter`、`Scanner` 和 `Scan` 系列 |
| `runtime` | 27 / 51 | 2 / 2 | GC 统计、清理回调、终结器、调用栈和源码位置 |
| `time` | 73 / 73 | 36 / 39 | 日期、格式化、解析、时区数据库和虚拟定时器 |

上次的 524 个标准库示例中，通过数从 392 增至 489。新增的 20 个适用示例另有 13 个通过。上次输出不一致的 38 个示例中，37 个已通过。包级公开名称不含方法，也不代表每个签名和行为都兼容。

- `runtime` 的两个示例覆盖了临时文件清理和 `main` 的调用栈。额外的回归测试检查取消清理、同一对象上的多个回调、循环引用、终结器顺序和异常展开。
- `os` 的四个示例依赖 `log`，`reflect.ExampleStructOf` 依赖 `encoding/json`。这些依赖缺失时，示例在编译前就停止。三个 `time` 示例依赖美国太平洋时区，本次保留模块默认的 UTC。
- 运行用例中，有 38 个缺少依赖，常见的是 `log` 和 `runtime/debug`。其他差异包括 32 位整数范围、深递归、panic 文本、调度超时和未实现的运行时接口。编译用例还包括没有函数体的外部声明。

### 尚未提供的包级名称

以 Go 1.26.0 的 `js/wasm` 导出数据为准。`fmt` 和 `time` 已包含所有包级名称，使用时仍需注意上文列出的行为差异。

- **`reflect`** · `FuncOf`、`MakeChan`、`Select`、`SelectCase`、`SelectDefault`、`SelectDir`、`SelectRecv`、`SelectSend`、`SliceAt`、`TypeAssert`、`ValueError`、`VisibleFields`
- **`os`** · `Chown`、`CopyFS`、`ErrNoHandle`、`ErrProcessDone`、`Executable`、`FindProcess`、`Getegid`、`Geteuid`、`Getgid`、`Getgroups`、`Getpid`、`Getppid`、`Getuid`、`Hostname`、`Interrupt`、`Kill`、`Lchown`、`Link`、`NewFile`、`NewSyscallError`、`OpenInRoot`、`OpenRoot`、`Pipe`、`ProcAttr`、`Process`、`ProcessState`、`Readlink`、`Root`、`Signal`、`StartProcess`、`Symlink`、`SyscallError`、`UserCacheDir`、`UserConfigDir`
- **`runtime`** · `BlockProfile`、`BlockProfileRecord`、`CPUProfile`、`GOROOT`、`Goexit`、`GoroutineProfile`、`LockOSThread`、`MemProfile`、`MemProfileRate`、`MemProfileRecord`、`MutexProfile`、`NumCgoCall`、`Pinner`、`ReadTrace`、`SetBlockProfileRate`、`SetCPUProfileRate`、`SetCgoTraceback`、`SetDefaultGOMAXPROCS`、`SetMutexProfileFraction`、`StackRecord`、`StartTrace`、`StopTrace`、`ThreadCreateProfile`、`UnlockOSThread`

### 本地复现

在仓库根目录运行。最后一条命令会下载并按 SHA-256 校验 Go 1.26.0 官方源码包，在临时目录解压测试，结束后清理并保留两份 CSV。有可信的本地源码时可把 `GO2WASM_GO_TEST` 指向它的 `test` 目录，跳过源码包下载。日常 `go test ./...` 不会触发这项下载。脚本检查原有 77 个运行用例和至少 502 个标准库示例是否通过，并为上述五个包分别检查最低通过数。查看明细可了解全部结果。

```sh
CGO_ENABLED=0 go test ./...
GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go
GO2WASM_REPORT_DIR=./upstream-results sh scripts/test-go.sh
```

## 标准库清单

以 Go 1.26.0 的 `js/wasm` 为参照，关闭 cgo。176 个公开包中，47 个通过检查，129 个未内置，已提供的包中有 0 个初始化失败。

每个包单独用离线 SDK 编译空导入并运行空的 main 函数，检查包初始化。名称统计只比较包级公开标识符，不包括方法，也不校验签名或行为。

| 包 | 编译和运行 | 已提供名称 / 上游名称 |
| --- | --- | ---: |
| `bufio` | 通过 | 25 / 25 |
| `bytes` | 通过 | 64 / 64 |
| `cmp` | 通过 | 4 / 4 |
| `container/heap` | 通过 | 6 / 6 |
| `container/list` | 通过 | 3 / 3 |
| `container/ring` | 通过 | 2 / 2 |
| `encoding` | 通过 | 6 / 6 |
| `encoding/ascii85` | 通过 | 6 / 6 |
| `encoding/base32` | 通过 | 9 / 9 |
| `encoding/base64` | 通过 | 11 / 11 |
| `encoding/binary` | 通过 | 22 / 22 |
| `encoding/csv` | 通过 | 9 / 9 |
| `encoding/hex` | 通过 | 14 / 14 |
| `encoding/pem` | 通过 | 4 / 4 |
| `errors` | 通过 | 7 / 7 |
| `fmt` | 通过 | 29 / 29 |
| `go/version` | 通过 | 3 / 3 |
| `hash` | 通过 | 5 / 5 |
| `hash/adler32` | 通过 | 3 / 3 |
| `hash/crc64` | 通过 | 8 / 8 |
| `hash/fnv` | 通过 | 6 / 6 |
| `io` | 通过 | 52 / 52 |
| `io/fs` | 通过 | 48 / 48 |
| `iter` | 通过 | 4 / 4 |
| `maps` | 通过 | 10 / 10 |
| `math` | 通过 | 97 / 97 |
| `math/bits` | 通过 | 50 / 50 |
| `math/cmplx` | 通过 | 27 / 27 |
| `os` | 通过 | 85 / 119 |
| `path` | 通过 | 9 / 9 |
| `reflect` | 通过 | 64 / 76 |
| `regexp` | 通过 | 9 / 9 |
| `regexp/syntax` | 通过 | 78 / 78 |
| `runtime` | 通过 | 27 / 51 |
| `slices` | 通过 | 40 / 40 |
| `sort` | 通过 | 22 / 22 |
| `strconv` | 通过 | 38 / 38 |
| `strings` | 通过 | 60 / 60 |
| `sync` | 通过 | 12 / 12 |
| `sync/atomic` | 通过 | 47 / 47 |
| `text/scanner` | 通过 | 21 / 21 |
| `text/tabwriter` | 通过 | 9 / 9 |
| `time` | 通过 | 73 / 73 |
| `unicode` | 通过 | 294 / 294 |
| `unicode/utf16` | 通过 | 7 / 7 |
| `unicode/utf8` | 通过 | 19 / 19 |
| `unsafe` | 通过 | 9 / 9 |

### 未内置的包

`archive/tar`, `archive/zip`, `compress/bzip2`, `compress/flate`, `compress/gzip`, `compress/lzw`, `compress/zlib`, `context`, `crypto`, `crypto/aes`, `crypto/cipher`, `crypto/des`, `crypto/dsa`, `crypto/ecdh`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/elliptic`, `crypto/fips140`, `crypto/hkdf`, `crypto/hmac`, `crypto/hpke`, `crypto/md5`, `crypto/mlkem`, `crypto/mlkem/mlkemtest`, `crypto/pbkdf2`, `crypto/rand`, `crypto/rc4`, `crypto/rsa`, `crypto/sha1`, `crypto/sha256`, `crypto/sha3`, `crypto/sha512`, `crypto/subtle`, `crypto/tls`, `crypto/x509`, `crypto/x509/pkix`, `database/sql`, `database/sql/driver`, `debug/buildinfo`, `debug/dwarf`, `debug/elf`, `debug/gosym`, `debug/macho`, `debug/pe`, `debug/plan9obj`, `embed`, `encoding/asn1`, `encoding/gob`, `encoding/json`, `encoding/xml`, `expvar`, `flag`, `go/ast`, `go/build`, `go/build/constraint`, `go/constant`, `go/doc`, `go/doc/comment`, `go/format`, `go/importer`, `go/parser`, `go/printer`, `go/scanner`, `go/token`, `go/types`, `hash/crc32`, `hash/maphash`, `html`, `html/template`, `image`, `image/color`, `image/color/palette`, `image/draw`, `image/gif`, `image/jpeg`, `image/png`, `index/suffixarray`, `io/ioutil`, `log`, `log/slog`, `log/syslog`, `math/big`, `math/rand`, `math/rand/v2`, `mime`, `mime/multipart`, `mime/quotedprintable`, `net`, `net/http`, `net/http/cgi`, `net/http/cookiejar`, `net/http/fcgi`, `net/http/httptest`, `net/http/httptrace`, `net/http/httputil`, `net/http/pprof`, `net/mail`, `net/netip`, `net/rpc`, `net/rpc/jsonrpc`, `net/smtp`, `net/textproto`, `net/url`, `os/exec`, `os/signal`, `os/user`, `path/filepath`, `plugin`, `runtime/coverage`, `runtime/debug`, `runtime/metrics`, `runtime/pprof`, `runtime/race`, `runtime/trace`, `structs`, `syscall`, `syscall/js`, `testing`, `testing/cryptotest`, `testing/fstest`, `testing/iotest`, `testing/quick`, `testing/slogtest`, `testing/synctest`, `text/template`, `text/template/parse`, `time/tzdata`, `unique`, `weak`

在仓库根目录执行 `GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go` 可生成英文清单。统计已排除命令行程序、内部包及 vendor 依赖。
