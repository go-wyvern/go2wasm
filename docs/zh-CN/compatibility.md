---
---
# Go 兼容性

[架构设计](architecture.md) · [开发路线](roadmap.md) · [English](../compatibility.md)

<!-- guide-body -->

## 当前能运行什么

go2wasm 用 `go/types` 检查 Go 1.26 源码，再从 Go SSA 直接生成 Wasm。命令行、Go SDK 和浏览器 Worker 共用同一套导入器。按 Go 1.26.0 的 `js/wasm` 清单，176 个公开包里有 **44 个**可以离线导入并完成初始化。具体项目还需要对照所用 API，检查运行结果是否与原生 Go 一致。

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
| 类型 | 泛型可以实例化，宿主导出接口需要具体签名。暂不支持完整反射、汇编和 cgo。 |
| `unsafe` | 布局、指针运算、切片及字符串视图使用 wasm32 偏移。调用方须保证底层对象存活。仅链接可信代码，无效指针可能覆盖共享运行时。 |
| 调度 | `sync`、`sync/atomic` 和通道基于单实例协作式调度。原子操作不能用于跨 Worker 同步。`GOMAXPROCS` 和 `NumCPU` 返回 1。 |
| `fmt` | 支持常见标量、部分切片、错误、Stringer、格式化输出和 `%w`。尚未支持扫描输入、自定义 Formatter 和任意结构体的反射格式化。 |
| `time` | 支持 `Duration`、单位、解析、取整和格式化。尚未提供系统时钟、定时器和 `Sleep`。 |
| `encoding/binary` | 支持字节序、变长整数、定长整数、布尔、浮点数及对应切片。结构体和数组所需的反射编解码尚未接入。 |
| `sort` 与 `errors` | `sort.Slice*` 通过静态类型识别切片，`errors.As` 接收指向错误类型的指针。以 `any` 传参的代码可能需要调整。 |
| 宿主服务 | SDK 不会自动访问文件系统或网络。应用依赖需要显式提供。`os`、`net/http` 和 `encoding/json` 等包仍有缺口。 |

CLI 在调用成功后输出 `print`、`println` 和 `fmt.Print*` 的缓冲内容。Go 宿主可设置 `engine.Output = os.Stdout`，浏览器可传入 `run({ files, onOutput: s => console.log(s) })`。Go SDK 未设置输出时会丢弃内容。6.4 生成的宿主和脚本共享同一个由 GC 跟踪的输出缓冲区。一起重建宿主和脚本后，跨模块调用和回调中的输出也能保持先后顺序。

## 差分测试

- `TestLinkLanguageCompatibility` 把 `testdata/compat/language.go` 的 44 个函数分别放到原生 Go、独立 Wasm 和链接后的 Guest 中执行，覆盖 `new(expr)`、泛型别名、函数迭代、嵌套移位、通道、闭包和异常恢复等场景。
- `TestLibraryCompatibility` 的 22 组用例与原生 Go 比较，覆盖 Unicode、正则、CSV、文本解析、数值转换和并发同步。数学、位运算、格式化、原子操作和 GC 另有专项测试。
- 原生 Go 编译测试程序并提供预期结果。被测模块都走 go2wasm 自己的 SSA 后端。保存的独立示例没有 Wasm 导入项。

## Go 1.26.0 官方用例

go2wasm 用自己的 SSA 后端编译 [Go 官方测试目录](https://github.com/golang/go/tree/go1.26.0/test)里的单文件程序，用 go2wasm 的 Go SDK 通过 wazero 解释执行 Wasm。**711 / 946 个运行用例的输出与 Go 官方预期完全一致。** 通过率的分母保留了缺依赖和编译失败的用例。每组测试衡量不同能力，不能把结果相加当作完整 Go 的覆盖率。

| 结果 | `// run` | `// compile` | 标准库示例 |
| --- | ---: | ---: | ---: |
| 原始样本 | 1006 | 481 | 538 |
| 构建条件排除 | 60 | 5 | 0 |
| 没有预期输出 | 0 | 0 | 14 |
| 适用样本 | 946 | 476 | 524 |
| 缺少依赖 | 151 | 6 | 61 |
| 编译失败 | 54 | 20 | 33 |
| 检查时 panic | 0 | 1 | 0 |
| 运行报错 | 16 | 0 | 0 |
| 超时 | 2 | 0 | 0 |
| 输出不一致 | 12 | 0 | 38 |
| 通过 | 711 | 449 | 392 |
| **通过率** | **75.2%** | **94.3%** | **74.8%** |

[下载编译与运行明细 CSV](../assets/go1.26.0/testdir.csv) · [下载标准库示例明细 CSV](../assets/go1.26.0/examples.csv)

### 不同目录的表现

下表展示通过数与适用数。`fixedbugs` 包含 Go 历史缺陷的回归测试，`typeparam` 覆盖泛型，`chan` 覆盖通道。横线表示没有符合筛选条件的用例。顶层 141 个运行用例已包含在内。

| 目录 | `// run` | `// compile` |
| --- | ---: | ---: |
| `test/` | 78 / 132 | 8 / 12 |
| `ken/` | 36 / 40 | — |
| `chan/` | 9 / 17 | — |
| `interface/` | 8 / 11 | 1 / 1 |
| `dwarf/` | 1 / 1 | — |
| `fixedbugs/` | 444 / 583 | 396 / 417 |
| `abi/` | 10 / 14 | — |
| `typeparam/` | 119 / 140 | 40 / 42 |
| `typeparam/mdempsky/` | 6 / 8 | 4 / 4 |
| `simd/` | — | — |

### 如何判断结果

- **筛选范围**沿用 [Go 1.26.0 测试器](https://github.com/golang/go/blob/go1.26.0/src/cmd/internal/testdir/testdir_test.go)扫描的 14 个目录。从 2,650 个 Go 文件中选出 1,487 个只标注 `// run` 或 `// compile` 的单文件用例，再按 `js/wasm`、关闭 cgo 的构建条件筛选。没有执行多包目录、编译器专用参数、错误诊断匹配或汇编指令检查。
- **运行测试**直接编译原文件。调用 `main` 后将 CRLF 统一为 LF，逐字节比对同名 `.out` 文件。没有 `.out` 时应无输出。执行上限为每例 90 秒。`fixedbugs/issue13169.go` 和 `fixedbugs/issue30977.go` 两次运行均超时。
- **仅编译测试**给同一个包增加一个单独的空导出函数，满足独立模块入口要求。保留原文件，验证 Wasm 字节码，不执行包初始化或 `main`。没有实例化的泛型不会生成可执行代码。
- **标准库示例**来自 44 个内置包的 `*_test.go`。`go/doc.Examples` 生成单独可运行的程序，按 Go 的 `Output` 或 `Unordered output` 注释检查结果，单例执行上限为 5 秒。未标注预期结果的 14 个示例不计入分母。这里没有运行整个标准库的单元测试。

### 缺口集中在哪里

- 缺少依赖的 151 个运行用例中，有 123 个需要 `os` 或 `reflect`，其中 3 个同时需要两者。编译阶段还遇到 `runtime.SetFinalizer`、`runtime.Callers`、`time.Sleep` 和超出 32 位 `int` 的常量。
- 运行时的差异包括深递归导致的栈溢出、协作调度下的长任务和 panic 诊断文本。`fixedbugs/issue19040.go` 会比较 nil 接收者的方法调用报错。
- 仅编译用例中，17 个使用了没有函数体的外部声明。`typeparam/issue51832.go` 触发了代码生成器的 panic，提示缺少 `enterFrame`。
- `strings` 的 57 个、`math` 的 35 个、`unicode/utf8` 的 16 个带预期输出的示例全部通过。38 个标准库示例的输出含有 `<unsupported>`，涉及嵌套切片、map 和结构体格式化。某个包的示例失败也可能由它调用的 `fmt` 引起。

### 本地复现

在仓库根目录运行。最后一条命令会下载并按 SHA-256 校验 Go 1.26.0 官方源码包，在临时目录解压测试，结束后清理并保留两份 CSV。有可信的本地源码时可把 `GO2WASM_GO_TEST` 指向它的 `test` 目录，跳过源码包下载。日常 `go test ./...` 不会触发这项下载。脚本检查原有 77 个运行用例和至少 392 个标准库示例是否通过。查看明细可了解全部结果。

```sh
CGO_ENABLED=0 go test ./...
GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go
GO2WASM_REPORT_DIR=./upstream-results sh scripts/test-go.sh
```

## 标准库清单

以 Go 1.26.0 的 `js/wasm` 为参照，关闭 cgo。176 个公开包中，44 个通过检查，132 个未内置，已提供的包中有 0 个初始化失败。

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
| `fmt` | 通过 | 15 / 29 |
| `go/version` | 通过 | 3 / 3 |
| `hash` | 通过 | 5 / 5 |
| `hash/adler32` | 通过 | 3 / 3 |
| `hash/crc64` | 通过 | 8 / 8 |
| `hash/fnv` | 通过 | 6 / 6 |
| `io` | 通过 | 52 / 52 |
| `iter` | 通过 | 4 / 4 |
| `maps` | 通过 | 10 / 10 |
| `math` | 通过 | 97 / 97 |
| `math/bits` | 通过 | 50 / 50 |
| `math/cmplx` | 通过 | 27 / 27 |
| `path` | 通过 | 9 / 9 |
| `regexp` | 通过 | 9 / 9 |
| `regexp/syntax` | 通过 | 78 / 78 |
| `runtime` | 通过 | 12 / 51 |
| `slices` | 通过 | 40 / 40 |
| `sort` | 通过 | 22 / 22 |
| `strconv` | 通过 | 38 / 38 |
| `strings` | 通过 | 60 / 60 |
| `sync` | 通过 | 12 / 12 |
| `sync/atomic` | 通过 | 47 / 47 |
| `text/scanner` | 通过 | 21 / 21 |
| `text/tabwriter` | 通过 | 9 / 9 |
| `time` | 通过 | 8 / 73 |
| `unicode` | 通过 | 294 / 294 |
| `unicode/utf16` | 通过 | 7 / 7 |
| `unicode/utf8` | 通过 | 19 / 19 |
| `unsafe` | 通过 | 9 / 9 |

### 未内置的包

`archive/tar`, `archive/zip`, `compress/bzip2`, `compress/flate`, `compress/gzip`, `compress/lzw`, `compress/zlib`, `context`, `crypto`, `crypto/aes`, `crypto/cipher`, `crypto/des`, `crypto/dsa`, `crypto/ecdh`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/elliptic`, `crypto/fips140`, `crypto/hkdf`, `crypto/hmac`, `crypto/hpke`, `crypto/md5`, `crypto/mlkem`, `crypto/mlkem/mlkemtest`, `crypto/pbkdf2`, `crypto/rand`, `crypto/rc4`, `crypto/rsa`, `crypto/sha1`, `crypto/sha256`, `crypto/sha3`, `crypto/sha512`, `crypto/subtle`, `crypto/tls`, `crypto/x509`, `crypto/x509/pkix`, `database/sql`, `database/sql/driver`, `debug/buildinfo`, `debug/dwarf`, `debug/elf`, `debug/gosym`, `debug/macho`, `debug/pe`, `debug/plan9obj`, `embed`, `encoding/asn1`, `encoding/gob`, `encoding/json`, `encoding/xml`, `expvar`, `flag`, `go/ast`, `go/build`, `go/build/constraint`, `go/constant`, `go/doc`, `go/doc/comment`, `go/format`, `go/importer`, `go/parser`, `go/printer`, `go/scanner`, `go/token`, `go/types`, `hash/crc32`, `hash/maphash`, `html`, `html/template`, `image`, `image/color`, `image/color/palette`, `image/draw`, `image/gif`, `image/jpeg`, `image/png`, `index/suffixarray`, `io/fs`, `io/ioutil`, `log`, `log/slog`, `log/syslog`, `math/big`, `math/rand`, `math/rand/v2`, `mime`, `mime/multipart`, `mime/quotedprintable`, `net`, `net/http`, `net/http/cgi`, `net/http/cookiejar`, `net/http/fcgi`, `net/http/httptest`, `net/http/httptrace`, `net/http/httputil`, `net/http/pprof`, `net/mail`, `net/netip`, `net/rpc`, `net/rpc/jsonrpc`, `net/smtp`, `net/textproto`, `net/url`, `os`, `os/exec`, `os/signal`, `os/user`, `path/filepath`, `plugin`, `reflect`, `runtime/coverage`, `runtime/debug`, `runtime/metrics`, `runtime/pprof`, `runtime/race`, `runtime/trace`, `structs`, `syscall`, `syscall/js`, `testing`, `testing/cryptotest`, `testing/fstest`, `testing/iotest`, `testing/quick`, `testing/slogtest`, `testing/synctest`, `text/template`, `text/template/parse`, `time/tzdata`, `unique`, `weak`

在仓库根目录执行 `GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go` 可生成英文清单。统计已排除命令行程序、内部包及 vendor 依赖。
