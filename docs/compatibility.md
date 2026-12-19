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

## Upstream tests and reproduction

The survey considers only top-level, single-file `// run` fixtures in Go 1.26.0's `test` directory. Of 141 fixtures, 9 were excluded by build constraints and 33 required missing packages. **78 of the remaining 99** compiled and matched expected output, 15 failed compilation and 6 trapped. There were no timeouts in this run. This sample does not measure overall language coverage.

Compilation gaps include finalizers, runtime profiling, timers, static data size and a constant that overflows a 32-bit `int`. Runtime failures involve deep recursion (`peano.go`, `stack.go`, `stackobj2.go`), panic diagnostics (`recover2.go` and `recover3.go`) and an implementation-specific check for identical addresses of zero-sized objects (`zerosize.go`).

Run from the repository root. For the optional last command, point the variable at a trusted, unpacked Go 1.26.0 source distribution. The test executes those programs and checks for regressions among previously passing cases. Each program has a 90-second execution timeout. The long arithmetic stress test is reported separately from the required baseline.

```sh
CGO_ENABLED=0 go test ./...
GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go
GO2WASM_GO_TEST=/path/to/go/test GOTOOLCHAIN=go1.26.0 go test -count=1 -v -run '^TestUpstreamRun$' .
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
