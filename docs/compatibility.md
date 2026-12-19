---
---
# Go compatibility

[Architecture](architecture.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/compatibility.md)

<!-- guide-body -->

## What runs today

Go 1.26 source goes through `go/types` and Go SSA to the project's own Wasm emitter. The CLI, Go SDK and browser Worker share the importer. The offline compiler can initialize **44 of 176** public packages from the Go 1.26.0 `js/wasm` inventory. For a real project, check the APIs you use and compare results with native Go. Package initialization alone gives a much weaker guarantee.

[Run the standard library example](https://go-wyvern.github.io/go2wasm/play/?example=stdlib). `Score(7)` sorts four measurements, prints `samples [2 5 7 9]` and `mean 5.75` and returns `6`. Change the argument to `0` and run again. The browser reuses the same module and returns `4`.

```sh
go run ./cmd/go2wasm run -func Score ./examples/stdlib 7
go run ./cmd/go2wasm build -o score.wasm ./examples/stdlib
go run ./cmd/go2wasm run -func Score score.wasm 0
```

## Runtime and API limits

| Area | What to expect |
| --- | --- |
| Target | `int`, `uint` and pointers occupy 32 bits. `int64` and `uint64` retain 64 bits. Linear memory has a 256 MiB limit. Stack space is finite. |
| Types | Concrete generic instantiations work. Host exports need concrete signatures. Reflection, assembly and cgo remain outside this backend. |
| `unsafe` | Layout, pointer arithmetic, slice and string views use wasm32 offsets. Keep backing objects alive. Only link trusted code. Invalid pointers can overwrite the shared runtime. |
| Tasks | `sync`, `sync/atomic` and channels use the cooperative scheduler in one instance. Atomics do not synchronize separate Workers. `GOMAXPROCS` and `NumCPU` report one. |
| `fmt` | Common scalar types, selected slices, errors, Stringer, formatted writes and `%w`. No Scan family, custom Formatter or general reflection over structs. |
| `time` | `Duration`, units, parsing, rounding and formatting. No wall clock, timers or `Sleep`. |
| `encoding/binary` | Byte orders, varints, fixed-width integer, boolean and floating-point values and slices. Struct and array codecs requiring reflection are unavailable. |
| `sort` and `errors` | `sort.Slice*` uses static slice types. `errors.As` uses a typed pointer to an error type. Dynamically typed arguments can require changes. |
| Host services | The SDK has no implicit network or filesystem. Supply application dependencies explicitly. `os`, `net/http` and `encoding/json` are examples of missing packages. |

The CLI writes buffered `print`, `println` and `fmt.Print*` output after successful calls. Set `engine.Output = os.Stdout` in the embedding Go application or use `run({ files, onOutput: s => console.log(s) })` in JavaScript. With a nil writer the SDK discards the output. Hosts and guests built with 6.4 share one GC-rooted output buffer, including during callbacks. Rebuild both to preserve the order of interleaved writes.

## Differential tests

- `TestLinkLanguageCompatibility` executes 44 functions from `testdata/compat/language.go` in native Go, standalone Wasm and a linked guest. Cases include `new(expr)`, generic aliases, range over functions, nested shifts, channels, closures and panic recovery.
- `TestLibraryCompatibility` compares 22 groups against native Go, including Unicode, regular expressions, CSV, parsing, number conversion and synchronization. Additional tests exercise math, bit operations, formatting, atomic operations and GC.
- The Go reference compiler builds the test harness and computes expected values. Each tested module goes through go2wasm's SSA backend. A saved standalone example has an empty Wasm import table.

## Tests from Go 1.26.0

go2wasm compiles single-file fixtures from the [Go test directory](https://github.com/golang/go/tree/go1.26.0/test) with its own SSA backend and executes them through wazero’s interpreter in the go2wasm Go SDK. **711 of 946 eligible run fixtures matched the expected output.** Missing imports and compilation errors remain in the denominator. Each suite measures a different capability. The results cannot be added together to estimate support for all of Go.

| Outcome | `// run` | `// compile` | Library examples |
| --- | ---: | ---: | ---: |
| Total | 1006 | 481 | 538 |
| Excluded by build constraints | 60 | 5 | 0 |
| No expected output | 0 | 0 | 14 |
| Eligible | 946 | 476 | 524 |
| Missing imports | 151 | 6 | 61 |
| Compile error | 54 | 20 | 33 |
| Panic during the check | 0 | 1 | 0 |
| Execution error | 16 | 0 | 0 |
| Timeout | 2 | 0 | 0 |
| Output mismatch | 12 | 0 | 38 |
| Passed | 711 | 449 | 392 |
| **Pass rate** | **75.2%** | **94.3%** | **74.8%** |

[Download test directory results (CSV)](assets/go1.26.0/testdir.csv) · [Download library example results (CSV)](assets/go1.26.0/examples.csv)

### Results by directory

Each cell shows passes over eligible fixtures. `fixedbugs` covers historical regressions, `typeparam` covers generics and `chan` covers channels. A dash means no eligible fixtures. The 141 top-level run programs are included.

| Directory | `// run` | `// compile` |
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

### What passes mean

- **Selection** follows the 14 directories used by the [Go 1.26.0 test driver](https://github.com/golang/go/blob/go1.26.0/src/cmd/internal/testdir/testdir_test.go). Of 2,650 Go files, 1,487 have plain `// run` or `// compile` directives. We apply `js/wasm` build constraints with cgo disabled. Multi-package directories, compiler-specific flags, diagnostic matching and assembly checks are outside this sample.
- **Run fixtures** compile the original file and call `main`. Output must match the sibling `.out` file byte for byte after normalizing CRLF to LF. Missing `.out` means empty output. Each execution has a 90-second limit. `fixedbugs/issue13169.go` and `fixedbugs/issue30977.go` timed out in both runs.
- **Compile-only fixtures** get an empty exported function in a separate file to satisfy the standalone entry point requirement. The original file is unchanged. Validation checks the Wasm binary without executing package initializers or `main`. Uninstantiated generic functions have no executable bodies to check.
- **Library examples** come from `*_test.go` in the 44 bundled packages. We compile each playable program synthesized by `go/doc.Examples`, compare `Output` or `Unordered output` as Go does and allow five seconds per execution. The 14 examples without an output expectation are excluded. This covers examples only, a fraction of the full standard library test suite.

### Where programs fail

- Of the 151 run fixtures with missing imports, 123 require `os` or `reflect`, including three that need both. Other compile failures include `runtime.SetFinalizer`, `runtime.Callers`, `time.Sleep` and constants that exceed the 32-bit `int` range.
- Deep recursion can overflow the stack. Long-running goroutines can exhaust the timeout under cooperative scheduling. Some programs check exact panic text, including the nil receiver diagnostic in `fixedbugs/issue19040.go`.
- Among compile-only fixtures, 17 use external declarations without function bodies. `typeparam/issue51832.go` causes the code generator to panic with a missing `enterFrame` helper.
- All 57 `strings`, 35 `math` and 16 `unicode/utf8` examples with reference output matched. All 38 example mismatches contain `<unsupported>` when formatting values such as nested slices, maps and structs. An example can therefore fail because of `fmt` even if the package under test produced the correct value.

### Reproduce locally

Run from the repository root. The last command downloads the Go 1.26.0 source archive, checks its SHA-256 digest, extracts temporary fixtures and leaves two CSV reports. To skip the archive download, point `GO2WASM_GO_TEST` at a trusted Go 1.26.0 source tree's `test` directory. Regular `go test ./...` runs skip the download. The script requires 77 previously passing run fixtures and at least 392 passing examples. Consult the reports for individual failures.

```sh
CGO_ENABLED=0 go test ./...
GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go
GO2WASM_REPORT_DIR=./upstream-results sh scripts/test-go.sh
```

## Standard library inventory

Go 1.26.0 `js/wasm`, cgo disabled. Of 176 public packages, 44 passed, 132 are unavailable and 0 failed.

Each probe compiles a blank import and runs an empty main with the offline SDK. This checks initialization. Name counts exclude methods and do not verify signatures or behavior.

| Package | Compile and run | Exported names present / upstream |
| --- | --- | ---: |
| `bufio` | Pass | 25 / 25 |
| `bytes` | Pass | 64 / 64 |
| `cmp` | Pass | 4 / 4 |
| `container/heap` | Pass | 6 / 6 |
| `container/list` | Pass | 3 / 3 |
| `container/ring` | Pass | 2 / 2 |
| `encoding` | Pass | 6 / 6 |
| `encoding/ascii85` | Pass | 6 / 6 |
| `encoding/base32` | Pass | 9 / 9 |
| `encoding/base64` | Pass | 11 / 11 |
| `encoding/binary` | Pass | 22 / 22 |
| `encoding/csv` | Pass | 9 / 9 |
| `encoding/hex` | Pass | 14 / 14 |
| `encoding/pem` | Pass | 4 / 4 |
| `errors` | Pass | 7 / 7 |
| `fmt` | Pass | 15 / 29 |
| `go/version` | Pass | 3 / 3 |
| `hash` | Pass | 5 / 5 |
| `hash/adler32` | Pass | 3 / 3 |
| `hash/crc64` | Pass | 8 / 8 |
| `hash/fnv` | Pass | 6 / 6 |
| `io` | Pass | 52 / 52 |
| `iter` | Pass | 4 / 4 |
| `maps` | Pass | 10 / 10 |
| `math` | Pass | 97 / 97 |
| `math/bits` | Pass | 50 / 50 |
| `math/cmplx` | Pass | 27 / 27 |
| `path` | Pass | 9 / 9 |
| `regexp` | Pass | 9 / 9 |
| `regexp/syntax` | Pass | 78 / 78 |
| `runtime` | Pass | 12 / 51 |
| `slices` | Pass | 40 / 40 |
| `sort` | Pass | 22 / 22 |
| `strconv` | Pass | 38 / 38 |
| `strings` | Pass | 60 / 60 |
| `sync` | Pass | 12 / 12 |
| `sync/atomic` | Pass | 47 / 47 |
| `text/scanner` | Pass | 21 / 21 |
| `text/tabwriter` | Pass | 9 / 9 |
| `time` | Pass | 8 / 73 |
| `unicode` | Pass | 294 / 294 |
| `unicode/utf16` | Pass | 7 / 7 |
| `unicode/utf8` | Pass | 19 / 19 |
| `unsafe` | Pass | 9 / 9 |

### Unavailable packages

`archive/tar`, `archive/zip`, `compress/bzip2`, `compress/flate`, `compress/gzip`, `compress/lzw`, `compress/zlib`, `context`, `crypto`, `crypto/aes`, `crypto/cipher`, `crypto/des`, `crypto/dsa`, `crypto/ecdh`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/elliptic`, `crypto/fips140`, `crypto/hkdf`, `crypto/hmac`, `crypto/hpke`, `crypto/md5`, `crypto/mlkem`, `crypto/mlkem/mlkemtest`, `crypto/pbkdf2`, `crypto/rand`, `crypto/rc4`, `crypto/rsa`, `crypto/sha1`, `crypto/sha256`, `crypto/sha3`, `crypto/sha512`, `crypto/subtle`, `crypto/tls`, `crypto/x509`, `crypto/x509/pkix`, `database/sql`, `database/sql/driver`, `debug/buildinfo`, `debug/dwarf`, `debug/elf`, `debug/gosym`, `debug/macho`, `debug/pe`, `debug/plan9obj`, `embed`, `encoding/asn1`, `encoding/gob`, `encoding/json`, `encoding/xml`, `expvar`, `flag`, `go/ast`, `go/build`, `go/build/constraint`, `go/constant`, `go/doc`, `go/doc/comment`, `go/format`, `go/importer`, `go/parser`, `go/printer`, `go/scanner`, `go/token`, `go/types`, `hash/crc32`, `hash/maphash`, `html`, `html/template`, `image`, `image/color`, `image/color/palette`, `image/draw`, `image/gif`, `image/jpeg`, `image/png`, `index/suffixarray`, `io/fs`, `io/ioutil`, `log`, `log/slog`, `log/syslog`, `math/big`, `math/rand`, `math/rand/v2`, `mime`, `mime/multipart`, `mime/quotedprintable`, `net`, `net/http`, `net/http/cgi`, `net/http/cookiejar`, `net/http/fcgi`, `net/http/httptest`, `net/http/httptrace`, `net/http/httputil`, `net/http/pprof`, `net/mail`, `net/netip`, `net/rpc`, `net/rpc/jsonrpc`, `net/smtp`, `net/textproto`, `net/url`, `os`, `os/exec`, `os/signal`, `os/user`, `path/filepath`, `plugin`, `reflect`, `runtime/coverage`, `runtime/debug`, `runtime/metrics`, `runtime/pprof`, `runtime/race`, `runtime/trace`, `structs`, `syscall`, `syscall/js`, `testing`, `testing/cryptotest`, `testing/fstest`, `testing/iotest`, `testing/quick`, `testing/slogtest`, `testing/synctest`, `text/template`, `text/template/parse`, `time/tzdata`, `unique`, `weak`

Reproduce from the repository root with `GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go`. The inventory excludes commands, internal packages and vendored dependencies.
