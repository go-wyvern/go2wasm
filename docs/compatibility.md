---
---
# Go compatibility

[Architecture](architecture.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/compatibility.md)

<!-- guide-body -->

## What runs today

Go 1.26 source goes through `go/types` and Go SSA to the project's own Wasm emitter. The CLI, Go SDK and browser Worker share the importer. The offline compiler can initialize **66 of 176** public packages from the Go 1.26.0 `js/wasm` inventory. For a real project, check the APIs you use and compare results with native Go. Package initialization alone gives a much weaker guarantee.

[Run the standard library example](https://go-wyvern.github.io/go2wasm/play/?example=stdlib). `Score(7)` sorts four measurements, prints `samples [2 5 7 9]` and `mean 5.75` and returns `6`. Change the argument to `0` and run again. The browser reuses the same module and returns `4`.

```sh
go run ./cmd/go2wasm run -func Score ./examples/stdlib 7
go run ./cmd/go2wasm build -o score.wasm ./examples/stdlib
go run ./cmd/go2wasm run -func Score score.wasm 0
```

## Runtime and API limits

| Area | What to expect |
| --- | --- |
| Target | `int`, `uint` and pointers occupy 32 bits. `int64` and `uint64` retain 64 bits. Standalone linear memory can grow to 1 GiB. A host and its guests share 256 MiB. The shadow stack reserves 256 KiB by default or 1 MiB for directly recursive standalone entry packages. The engine has a separate call stack limit. |
| Types | Concrete generic instantiations work. Host exports need concrete signatures. Reflection depends on the type information emitted with each module. Assembly and cgo are unavailable. |
| `unsafe` | Layout, pointer arithmetic, slice and string views use wasm32 offsets. Keep backing objects alive. Only link trusted code. Invalid pointers can overwrite the shared runtime. |
| Tasks | `sync`, `sync/atomic` and channels use the cooperative scheduler in one instance. Atomics do not synchronize separate Workers. `GOMAXPROCS` and `NumCPU` report one. |
| `log` | Standard loggers, custom output, prefixes, dates, file names and line numbers. Stdout and stderr share the module’s output buffer. |
| `context` | Cancellation causes, values, timeouts, deadlines and `AfterFunc`. Timers follow virtual time inside the module. |
| `runtime/debug` | `Stack` and `PrintStack` inspect the active task in this module. GC statistics come from the Wasm allocator, without host pause samples. `FreeOSMemory` collects garbage but cannot shrink Wasm linear memory. `ReadBuildInfo` returns `false` without a linker record. |
| Reflected channels | `MakeChan`, `Send`, `Recv`, `TrySend`, `TryRecv`, `Close` and `Select` share scheduling and wakeups with ordinary channels. `Select` accepts up to 65,536 cases. |
| `reflect` | Inspect and set values, build types, convert, compare with `DeepEqual` and use `Call` or `MakeFunc`. Dynamic calls need an adapter for the signature emitted at compile time. Cross-module method sets and dynamically embedded methods have limitations. |
| `os` | Each module has private in-memory files (16 MiB per file), directories and environment variables. `Args` defaults to `["wasm"]`. Stdin starts empty. Stdout and stderr share a buffer. `Exit` skips defers and reports the exit code to the SDK. Host files, symlinks and processes are unavailable. |
| `fmt` | Common verbs, slices, structs, maps, `Stringer`, `Formatter`, `Scanner`, `%w` and the `Scan` family. Some generic values and formatting edge cases still differ. |
| `runtime` | Heap statistics, source positions and the current task’s stack in this module. Standalone modules support `AddCleanup` and direct `SetFinalizer` pairs of `*T` and `func(*T)`. Explicit `GC` dispatches ready callbacks. Conservative scanning can delay them. `Goexit` runs defers and ends the current task. Standalone `MemProfile` records up to 1,024 size and stack combinations. |
| `time` | Dates, time zone data, parsing, formatting, timers and `Sleep`. Local time defaults to UTC. The SDK samples host time on entry. An unseeded clock starts at the Unix epoch. Cooperative timers advance virtual time, so `Sleep` does not guarantee the same delay on the host. |
| `encoding/binary` | Byte orders, varints, fixed-width integer, boolean and floating-point values and slices. Struct and array codecs requiring reflection are unavailable. |
| `sort` and `errors` | `sort.Slice*` uses static slice types. `errors.As` uses a typed pointer to an error type. Dynamically typed arguments can require changes. |
| `runtime/pprof` | The text `goroutine` profile shows the current stack and the number of other tasks. Suspended tasks lack full traces. |
| `testing` | Sequential subtests, cleanups and allocation counts. The full `go test` driver and parallel tests need external tooling. |
| Host services | The SDK has no implicit network or host filesystem access. `os/exec` can look up commands inside the module but cannot launch processes. `syscall` has limited process and signal support. `net/http` and `syscall/js` are unavailable. |

The CLI writes buffered `print`, `println` and `fmt.Print*` output after successful calls. Set `engine.Output = os.Stdout` in the embedding Go application or use `run({ files, onOutput: s => console.log(s) })` in JavaScript. With a nil writer the SDK discards the output. Hosts and guests built together share one GC-rooted output buffer, including during callbacks. Rebuild both to preserve the order of interleaved writes.

## Differential tests

- `TestLinkLanguageCompatibility` executes 44 functions from `testdata/compat/language.go` in native Go, standalone Wasm and a linked guest. Cases include `new(expr)`, generic aliases, range over functions, nested shifts, channels, closures and panic recovery.
- `TestLibraryCompatibility` compares 22 groups against native Go, including Unicode, regular expressions, CSV, parsing, number conversion and synchronization. Additional tests exercise math, bit operations, formatting, atomic operations and GC.
- The Go reference compiler builds the test harness and computes expected values. Each tested module goes through go2wasm's SSA backend. A saved standalone example has an empty Wasm import table.

## Tests from Go 1.26.0

go2wasm compiles single-file fixtures from the [Go test directory](https://github.com/golang/go/tree/go1.26.0/test) with its own SSA backend and executes them with wazero in the go2wasm Go SDK. This run used the native execution backend on macOS arm64. **944 of 946 eligible run fixtures matched the expected output.** Missing imports and compilation errors remain in the denominator. Each suite measures a different capability. The results cannot be added together to estimate support for all of Go.

| Outcome | `// run` | `// compile` | Library examples |
| --- | ---: | ---: | ---: |
| Total | 1006 | 481 | 671 |
| Excluded by build constraints | 60 | 5 | 0 |
| No expected output | 0 | 0 | 59 |
| No standalone program | 0 | 0 | 2 |
| Eligible | 946 | 476 | 610 |
| Missing imports | 1 | 1 | 13 |
| Compile error | 0 | 21 | 3 |
| Execution error | 1 | 0 | 2 |
| Output mismatch | 0 | 0 | 8 |
| Passed | 944 | 454 | 584 |
| **Pass rate** | **99.8%** | **95.4%** | **95.7%** |

[Download test directory results (CSV)](assets/go1.26.0/testdir.csv) · [Download library example results (CSV)](assets/go1.26.0/examples.csv)

### Results by directory

Each cell shows passes over eligible fixtures. `fixedbugs` covers historical regressions, `typeparam` covers generics and `chan` covers channels. A dash means no eligible fixtures. The 141 top-level run programs are included.

| Directory | `// run` | `// compile` |
| --- | ---: | ---: |
| `test/` | 131 / 132 | 8 / 12 |
| `ken/` | 40 / 40 | — |
| `chan/` | 17 / 17 | — |
| `interface/` | 11 / 11 | 1 / 1 |
| `dwarf/` | 1 / 1 | — |
| `fixedbugs/` | 582 / 583 | 400 / 417 |
| `abi/` | 14 / 14 | — |
| `typeparam/` | 140 / 140 | 41 / 42 |
| `typeparam/mdempsky/` | 8 / 8 | 4 / 4 |
| `simd/` | — | — |

### What passes mean

- **Selection** follows the 14 directories used by the [Go 1.26.0 test driver](https://github.com/golang/go/blob/go1.26.0/src/cmd/internal/testdir/testdir_test.go). Of 2,650 Go files, 1,487 have plain `// run` or `// compile` directives. We apply `js/wasm` build constraints with cgo disabled. Multi-package directories, compiler-specific flags, diagnostic matching and assembly checks are outside this sample.
- **Run fixtures** compile the original file and call `main`. Output must match the sibling `.out` file byte for byte after normalizing CRLF to LF. Missing `.out` means empty output. Each execution has a 90-second limit. Up to four workers run in parallel. Host load can affect timeouts. The CSV includes every timeout in the measured run.
- **Compile-only fixtures** get an empty exported function in a separate file to satisfy the standalone entry point requirement. The original file is unchanged. Validation checks the Wasm binary without executing package initializers or `main`. Uninstantiated generic functions have no executable bodies to check.
- **Library examples** come from `*_test.go` in the 66 available packages. Programs extracted by `go/doc.Examples` retain source filenames and line numbers. Up to two packages run in parallel, with sequential examples inside each package. We compare `Output` or `Unordered output` with a five-second execution limit. We exclude 59 examples without expected output and 2 without standalone programs. This suite covers examples only.

### Standard library package results

| Package | Exported names | Examples passed / eligible | Supported operations |
| --- | ---: | ---: | --- |
| `encoding/json` | 25 / 25 | 13 / 13 | Objects, structs, streams and `RawMessage` |
| `encoding/xml` | 32 / 32 | 5 / 5 | Struct tags, attributes and streaming codecs |
| `math/big` | 25 / 25 | 14 / 14 | Arbitrary-precision integers, rationals and floats |
| `log` | 27 / 27 | 2 / 2 | Loggers, output flags, file and line numbers, `Fatal` and `Panic` |
| `runtime/debug` | 13 / 19 | — | Stack traces, GC statistics, heap and shadow stack limits, build info parsing |
| `context` | 17 / 17 | 4 / 5 | Cancellation causes, deadlines, timeouts, values and `AfterFunc` |
| `runtime` | 33 / 51 | 2 / 2 | `Goexit`, unwinding, heap samples, finalizers and stack frames |
| `reflect` | 72 / 76 | 8 / 8 | `TypeAssert`, dynamic types, `MakeFunc`, `MakeChan`, blocking and nonblocking sends and receives, close and `Select` |
| `os` | 86 / 119 | 5 / 9 | In-memory files, environment, standard streams and exit codes |
| `fmt` | 29 / 29 | 17 / 17 | Composite values, `Formatter`, `Scanner` and the `Scan` family |
| `time` | 73 / 73 | 36 / 39 | Dates, formatting, parsing, time zones and virtual timers |
| `runtime/trace` | 10 / 13 | — | User tasks, regions and log events |
| `flag` | 44 / 44 | 1 / 5 | Command-line flags, `FlagSet` and user-defined values |
| `math/rand` | 23 / 23 | 2 / 2 | Pseudorandom sources and reproducible seeded sequences |
| `go/ast` | 108 / 108 | 0 / 4 | Syntax tree traversal, filtering and printing |
| `go/token` | 96 / 96 | 0 / 1 | Tokens, file sets and source positions |
| `go/scanner` | 7 / 7 | 1 / 1 | Tokenization of Go source |
| `path/filepath` | 27 / 27 | 10 / 10 | Path operations and walking the module filesystem |
| `io/ioutil` | 8 / 8 | 1 / 2 | In-memory files and streams |
| `crypto/md5` | 4 / 4 | 2 / 2 | Checksums |
| `os/exec` | 7 / 9 | — | Executable lookup within the module, no process execution |
| `syscall` | 234 / 318 | — | Error values, constants, module environment and working directory |
| `testing` | 8 / 27 | — | Sequential subtests, cleanup and `AllocsPerRun` |
| `runtime/pprof` | 3 / 14 | — | Text snapshot of the current stack and task count |

Name counts exclude methods. Examples check the expected output in Go 1.26.0. A dash means there is no eligible example with reference output. Heap limits apply to the Wasm allocator. Context deadlines use the module’s virtual clock.

### What changed in the run suite

The survey used the same 946 programs and build constraints. All 909 previous passes still match. Of the 37 remaining cases, **35 now match**. The previous outcomes of those programs were 14 missing imports, 8 compilation errors, 8 execution errors, 4 timeouts and 1 output mismatch.

- **Dependencies** include `encoding/json`, `encoding/xml`, `math/big`, Go syntax packages and filesystem helpers. Reflection retains method descriptors for imported types reached through exported fields. Both upstream `json.RawMessage` examples pass.
- **Recursion and GC** cover `stack.go`, the three `stackobj` programs, `mallocfin.go`, `finprofiled.go` and `heapsampling.go`. The collector drops dead roots earlier and permits finalizer resurrection. The allocator groups small free blocks by size.
- **Scheduling** reuses saved frames and channel records. `copy.go`, `gcgort.go`, `chan/doubleselect.go` and `fixedbugs/issue13169.go` now finish within 90 seconds. Returning an interface from `reflect.MakeFunc` no longer allocates a temporary zero value and copies it again. `fixedbugs/issue39541.go` exercises one million calls across 100 goroutines.

The compile-only suite gained `fixedbugs/bug387.go` after `path/filepath` became available. Its Wasm passes validation. The suite does not call `filepath.Glob`.

### Remaining failures and host limits

| Run fixture | Result | Reason |
| --- | --- | --- |
| `winbatch.go` | Execution error | It reads `GOROOT/src/all.bat` and walks the Go source tree. The module has a private filesystem without those files. |
| `fixedbugs/issue38093.go` | Missing import | The program constructs a JavaScript function and calls back into Go via `syscall/js`. The standalone SDK has no JavaScript host bridge. |

Three output matches deserve context. `const7.go` returns early on `js`. `fixedbugs/issue13268.go` accepts the error from a missing `go` executable, so it never tests a compiler diagnostic. `sigchld.go` ignores the `ENOSYS` result of `syscall.Kill`. No signal is delivered. Counting all three as failures would give **941 / 946 (99.5%)**.

Of the previous 558 eligible library examples, 538 matched. The newly available packages contributed 46 matches out of 52 eligible examples. Chrome also tests a JSON round trip through the in-memory filesystem and checks that cancellation prints `worker stopped` from both source and saved Wasm. The CSV reports use the Go SDK. Run the upstream survey separately from other CPU-intensive jobs to reduce timing variability.

### Missing package-level names

Names are compared against Go 1.26.0 export data for `js/wasm`. Counts do not verify signatures or behavior.

- **`reflect`** · `FuncOf`, `SliceAt`, `ValueError`, `VisibleFields`
- **`runtime`** · `BlockProfile`, `BlockProfileRecord`, `CPUProfile`, `GoroutineProfile`, `LockOSThread`, `MutexProfile`, `NumCgoCall`, `Pinner`, `ReadTrace`, `SetBlockProfileRate`, `SetCPUProfileRate`, `SetCgoTraceback`, `SetDefaultGOMAXPROCS`, `SetMutexProfileFraction`, `StartTrace`, `StopTrace`, `ThreadCreateProfile`, `UnlockOSThread`
- **`runtime/debug`** · `CrashOptions`, `SetCrashOutput`, `SetMaxThreads`, `SetPanicOnFault`, `SetTraceback`, `WriteHeapDump`
- **`runtime/trace`** · `FlightRecorder`, `FlightRecorderConfig`, `NewFlightRecorder`
- **`os`** · `Chown`, `CopyFS`, `ErrNoHandle`, `ErrProcessDone`, `Executable`, `FindProcess`, `Getegid`, `Geteuid`, `Getgid`, `Getgroups`, `Getpid`, `Getppid`, `Getuid`, `Hostname`, `Interrupt`, `Kill`, `Lchown`, `Link`, `NewFile`, `NewSyscallError`, `OpenInRoot`, `OpenRoot`, `Pipe`, `ProcAttr`, `Process`, `ProcessState`, `Root`, `Signal`, `StartProcess`, `Symlink`, `SyscallError`, `UserCacheDir`, `UserConfigDir`

### Reproduce locally

Run from the repository root. The last command downloads the Go 1.26.0 source archive, checks its SHA-256 digest, extracts temporary fixtures and leaves two CSV reports. To skip the archive download, point `GO2WASM_GO_TEST` at a trusted Go 1.26.0 source tree's `test` directory. Regular `go test ./...` runs skip the download. The script requires a 99% pass rate on the 946 eligible run fixtures, 80 specific run fixtures and at least 537 passing examples, with separate minimums for `log`, `context`, `encoding/json`, `encoding/xml`, `fmt`, `math/big`, `os`, `reflect`, `runtime` and `time`. Consult the reports for individual failures.

```sh
CGO_ENABLED=0 go test ./...
GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go
GO2WASM_REPORT_DIR=./upstream-results sh scripts/test-go.sh
```

## Standard library inventory

Go 1.26.0 `js/wasm`, cgo disabled. Of 176 public packages, 66 passed, 110 are unavailable and 0 failed.

Each probe compiles a blank import and runs an empty main with the offline SDK. This checks initialization. Name counts exclude methods and do not verify signatures or behavior.

| Package | Compile and run | Exported names present / upstream |
| --- | --- | ---: |
| `bufio` | Pass | 25 / 25 |
| `bytes` | Pass | 64 / 64 |
| `cmp` | Pass | 4 / 4 |
| `container/heap` | Pass | 6 / 6 |
| `container/list` | Pass | 3 / 3 |
| `container/ring` | Pass | 2 / 2 |
| `context` | Pass | 17 / 17 |
| `crypto/md5` | Pass | 4 / 4 |
| `encoding` | Pass | 6 / 6 |
| `encoding/ascii85` | Pass | 6 / 6 |
| `encoding/base32` | Pass | 9 / 9 |
| `encoding/base64` | Pass | 11 / 11 |
| `encoding/binary` | Pass | 22 / 22 |
| `encoding/csv` | Pass | 9 / 9 |
| `encoding/hex` | Pass | 14 / 14 |
| `encoding/json` | Pass | 25 / 25 |
| `encoding/pem` | Pass | 4 / 4 |
| `encoding/xml` | Pass | 32 / 32 |
| `errors` | Pass | 7 / 7 |
| `flag` | Pass | 44 / 44 |
| `fmt` | Pass | 29 / 29 |
| `go/ast` | Pass | 108 / 108 |
| `go/scanner` | Pass | 7 / 7 |
| `go/token` | Pass | 96 / 96 |
| `go/version` | Pass | 3 / 3 |
| `hash` | Pass | 5 / 5 |
| `hash/adler32` | Pass | 3 / 3 |
| `hash/crc64` | Pass | 8 / 8 |
| `hash/fnv` | Pass | 6 / 6 |
| `io` | Pass | 52 / 52 |
| `io/fs` | Pass | 48 / 48 |
| `io/ioutil` | Pass | 8 / 8 |
| `iter` | Pass | 4 / 4 |
| `log` | Pass | 27 / 27 |
| `maps` | Pass | 10 / 10 |
| `math` | Pass | 97 / 97 |
| `math/big` | Pass | 25 / 25 |
| `math/bits` | Pass | 50 / 50 |
| `math/cmplx` | Pass | 27 / 27 |
| `math/rand` | Pass | 23 / 23 |
| `os` | Pass | 86 / 119 |
| `os/exec` | Pass | 7 / 9 |
| `path` | Pass | 9 / 9 |
| `path/filepath` | Pass | 27 / 27 |
| `reflect` | Pass | 72 / 76 |
| `regexp` | Pass | 9 / 9 |
| `regexp/syntax` | Pass | 78 / 78 |
| `runtime` | Pass | 33 / 51 |
| `runtime/debug` | Pass | 13 / 19 |
| `runtime/pprof` | Pass | 3 / 14 |
| `runtime/trace` | Pass | 10 / 13 |
| `slices` | Pass | 40 / 40 |
| `sort` | Pass | 22 / 22 |
| `strconv` | Pass | 38 / 38 |
| `strings` | Pass | 60 / 60 |
| `sync` | Pass | 12 / 12 |
| `sync/atomic` | Pass | 47 / 47 |
| `syscall` | Pass | 234 / 318 |
| `testing` | Pass | 8 / 27 |
| `text/scanner` | Pass | 21 / 21 |
| `text/tabwriter` | Pass | 9 / 9 |
| `time` | Pass | 73 / 73 |
| `unicode` | Pass | 294 / 294 |
| `unicode/utf16` | Pass | 7 / 7 |
| `unicode/utf8` | Pass | 19 / 19 |
| `unsafe` | Pass | 9 / 9 |

### Unavailable packages

`archive/tar`, `archive/zip`, `compress/bzip2`, `compress/flate`, `compress/gzip`, `compress/lzw`, `compress/zlib`, `crypto`, `crypto/aes`, `crypto/cipher`, `crypto/des`, `crypto/dsa`, `crypto/ecdh`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/elliptic`, `crypto/fips140`, `crypto/hkdf`, `crypto/hmac`, `crypto/hpke`, `crypto/mlkem`, `crypto/mlkem/mlkemtest`, `crypto/pbkdf2`, `crypto/rand`, `crypto/rc4`, `crypto/rsa`, `crypto/sha1`, `crypto/sha256`, `crypto/sha3`, `crypto/sha512`, `crypto/subtle`, `crypto/tls`, `crypto/x509`, `crypto/x509/pkix`, `database/sql`, `database/sql/driver`, `debug/buildinfo`, `debug/dwarf`, `debug/elf`, `debug/gosym`, `debug/macho`, `debug/pe`, `debug/plan9obj`, `embed`, `encoding/asn1`, `encoding/gob`, `expvar`, `go/build`, `go/build/constraint`, `go/constant`, `go/doc`, `go/doc/comment`, `go/format`, `go/importer`, `go/parser`, `go/printer`, `go/types`, `hash/crc32`, `hash/maphash`, `html`, `html/template`, `image`, `image/color`, `image/color/palette`, `image/draw`, `image/gif`, `image/jpeg`, `image/png`, `index/suffixarray`, `log/slog`, `log/syslog`, `math/rand/v2`, `mime`, `mime/multipart`, `mime/quotedprintable`, `net`, `net/http`, `net/http/cgi`, `net/http/cookiejar`, `net/http/fcgi`, `net/http/httptest`, `net/http/httptrace`, `net/http/httputil`, `net/http/pprof`, `net/mail`, `net/netip`, `net/rpc`, `net/rpc/jsonrpc`, `net/smtp`, `net/textproto`, `net/url`, `os/signal`, `os/user`, `plugin`, `runtime/coverage`, `runtime/metrics`, `runtime/race`, `structs`, `syscall/js`, `testing/cryptotest`, `testing/fstest`, `testing/iotest`, `testing/quick`, `testing/slogtest`, `testing/synctest`, `text/template`, `text/template/parse`, `time/tzdata`, `unique`, `weak`

Reproduce from the repository root with `GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/audit.go`. The inventory excludes commands, internal packages and vendored dependencies.
