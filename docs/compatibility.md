---
---
# Go compatibility

[Architecture](architecture.md) · [Roadmap](roadmap.md) · [简体中文](zh-CN/compatibility.md)

<!-- guide-body -->

## What runs today

Go 1.26 source goes through `go/types` and Go SSA to the project's own Wasm emitter. The CLI, Go SDK and browser Worker share the importer. The offline compiler can initialize **160 of 176** public packages from the Go 1.26.0 `js/wasm` inventory. For a real project, check the APIs you use and compare results with native Go. Package initialization alone gives a much weaker guarantee.

[Run the standard library example](https://go-wyvern.github.io/go2wasm/play/?example=stdlib). `Score(7)` sorts four measurements, prints `samples [2 5 7 9]` and `mean 5.75` and returns `6`. Change the argument to `0` and run again. The browser reuses the same module and returns `4`.

```sh
go run ./cmd/go2wasm run -func Score ./examples/stdlib 7
go run ./cmd/go2wasm build -o score.wasm ./examples/stdlib
go run ./cmd/go2wasm run -func Score score.wasm 0
```

## Runtime and API limits

| Area | What to expect |
| --- | --- |
| Target | `int`, `uint` and pointers occupy 32 bits. `int64` and `uint64` retain 64 bits. Standalone linear memory can grow to 1 GiB. Hosts and guests share a maximum of 256 MiB with `CompileHost` or `CompileHostPackage`, and 1 GiB with `CompileHostPackages`. The shadow stack reserves 256 KiB by default or 1 MiB for directly recursive standalone entry packages. The engine has a separate call stack limit. |
| Types | Concrete generic instantiations work. Host exports need concrete signatures. Reflection depends on the type information emitted with each module. Assembly and cgo are unavailable. |
| `unsafe` | Layout, pointer arithmetic, slice and string views use wasm32 offsets. Keep backing objects alive. Only link trusted code. Invalid pointers can overwrite the shared runtime. |
| Tasks | `sync`, `sync/atomic` and channels use the cooperative scheduler in one instance. Atomics do not synchronize separate Workers. `GOMAXPROCS` and `NumCPU` report one. |
| `log` | Standard loggers, custom output, prefixes, dates, file names and line numbers. Stdout and stderr share the module’s output buffer. |
| `context` | Cancellation causes, values, timeouts, deadlines and `AfterFunc`. Timers follow virtual time inside the module. |
| `runtime/debug` | `Stack` and `PrintStack` inspect the active task in this module. GC statistics come from the Wasm allocator, without host pause samples. `FreeOSMemory` collects garbage but cannot shrink Wasm linear memory. `ReadBuildInfo` returns `false` without a linker record. |
| Reflected channels | `MakeChan`, `Send`, `Recv`, `TrySend`, `TryRecv`, `Close` and `Select` share scheduling and wakeups with ordinary channels. `Select` accepts up to 65,536 cases. |
| `reflect` | Inspect and set values, build types, convert, compare with `DeepEqual` and use `Call` or `MakeFunc`. Dynamic calls need an adapter for the signature emitted at compile time. Cross-module method sets and dynamically embedded methods have limitations. |
| `os` | Each module has private in-memory files (16 MiB per file), directories and environment variables. `Args` defaults to `["wasm"]`. Stdin starts empty. Stdout and stderr share a buffer. `Exit` skips defers and reports the exit code to the SDK. The native CLI and Go SDK can expose a read-only `/goroot` explicitly. |
| `fmt` | Common verbs, slices, structs, maps, `Stringer`, `Formatter`, `Scanner`, `%w` and the `Scan` family. Some generic values and formatting edge cases still differ. |
| `runtime` | Heap statistics, source positions and the current task’s stack in this module. Standalone modules support `AddCleanup` and direct `SetFinalizer` pairs of `*T` and `func(*T)`. Explicit `GC` dispatches ready callbacks. Conservative scanning can delay them. `Goexit` runs defers and ends the current task. Standalone `MemProfile` records up to 1,024 size and stack combinations. |
| `time` | Dates, time zone data, parsing, formatting, timers and `Sleep`. Local time defaults to UTC. The SDK samples host time on entry. An unseeded clock starts at the Unix epoch. For a trusted JS host importing `syscall/js`, `instantiateHost(module, {javascript:true, realtime:true})` samples elapsed time during synchronous calls to `time.Now`. Cooperative timers advance virtual time, so `Sleep` does not guarantee the same delay on the host. |
| `encoding/binary` | Byte orders, varints and reflection-based codecs for fixed-size values, structs, arrays and slices. |
| `sort` and `errors` | `sort.Slice*` uses static slice types. `errors.As` uses a typed pointer to an error type. Dynamically typed arguments can require changes. |
| `runtime/pprof` | The text `goroutine` profile shows the current stack and the number of other tasks. Suspended tasks lack full traces. |
| `testing` | Sequential subtests, cleanups and allocation counts. The full `go test` driver and parallel tests need external tooling. |
| `syscall/js` | Standalone and host modules can call JavaScript and use `FuncOf` for synchronous callbacks. Native runs use goja. Browsers require `javascript: true` for trusted code. The Worker exposes network APIs. A host explicitly loaded in a Window also has DOM access. See [host services](architecture.md). |
| `crypto/rand` | Standalone modules and hosts use Go's secure random source on native systems and Web Crypto in browsers. Guests can request random bytes through a host API. The portable implementations have no FIPS validation or timing guarantees across Wasm engines. |
| `runtime.GOROOT` | Empty by default. Set `-goroot` or `Engine.GOROOT` for both native compilation and execution to list directories and read metadata and files under `/goroot`. This mount is unavailable in browsers. |
| Host services | The SDK has no implicit network or host filesystem access. `os/exec` can look up commands inside the module but cannot launch processes. `syscall` has limited process and signal support. |
| `net` and `net/http` | In-memory pipes, module-local loopback connections, HTTP requests, responses, handlers and recorders. RPC works over supplied streams. `http.Client` supports caller-supplied `RoundTripper` implementations, including redirects. External dialing, a built-in network transport and TLS are unavailable. |
| `go/importer` | Reads source from the virtual filesystem. Native export data and cgo are unavailable. |
| `runtime/metrics` | Reports counters from the Wasm heap and scheduler. `runtime/race` and `runtime/coverage` have the behavior of an uninstrumented build. Process signals are unavailable. |
| `unique` | Interned values live until the instance closes. |
| `crypto/x509` | RSA public key encoding and decoding only. The module cannot validate certificates. |

The CLI writes buffered `print`, `println` and `fmt.Print*` output after successful calls. Set `engine.Output = os.Stdout` in the embedding Go application or use `run({ files, onOutput: s => console.log(s) })` in JavaScript. With a nil writer the SDK discards the output. Hosts and guests built together share one GC-rooted output buffer, including during callbacks. Rebuild both to preserve the order of interleaved writes.

## Differential tests

- `TestLinkLanguageCompatibility` executes 44 functions from `testdata/compat/language.go` in native Go, standalone Wasm and a linked guest. Cases include `new(expr)`, generic aliases, range over functions, nested shifts, channels, closures and panic recovery.
- `TestLibraryCompatibility` compares 22 groups against native Go, including Unicode, regular expressions, CSV, parsing, number conversion and synchronization. Additional tests exercise math, bit operations, formatting, atomic operations and GC.
- The Go reference compiler builds the test harness and computes expected values. Each tested module goes through go2wasm's SSA backend. The standalone scalar example has an empty Wasm import table. Programs using the optional services import `go2wasm.js.call`, `go2wasm.fs.read` or `go2wasm.random.fill` as needed.

## Tests from Go 1.26.0

The Go SDK compiles programs from the [Go test directory](https://github.com/golang/go/tree/go1.26.0/test) through the direct SSA backend. The table shows the macOS arm64 run and compile checks. If wazero encounters its native function size limit before instantiation, the SDK retries with the same Wasm in its interpreter.

| Outcome | `// run` | `// compile` |
| --- | ---: | ---: |
| Total | 1006 | 481 |
| Excluded by build constraints | 60 | 5 |
| Eligible | 946 | 476 |
| Missing imports | 0 | 0 |
| Compile error | 0 | 1 |
| Execution error | 0 | 0 |
| Output mismatch | 0 | 0 |
| Passed | 946 | 475 |
| **Pass rate** | **100%** | **99.8%** |

[Latest results and Wasm sizes](https://go-wyvern.github.io/go2wasm-bench/) · [Test directory CSV](https://go-wyvern.github.io/go2wasm-bench/api/testdir.csv) · [Library examples CSV](https://go-wyvern.github.io/go2wasm-bench/api/examples.csv)

The [example survey](https://github.com/go-wyvern/go2wasm-bench/tree/main/suite) checks a fixed set of 610 examples with reference output. Each CSV records all outcomes, including timeouts. Newly bundled packages run separately in `examples-extra`.

### Results by directory

Each cell shows passes over eligible fixtures. `fixedbugs` covers historical regressions, `typeparam` covers generics and `chan` covers channels. A dash means no eligible fixtures. The 141 top-level run programs are included.

| Directory | `// run` | `// compile` |
| --- | ---: | ---: |
| `test/` | 132 / 132 | 12 / 12 |
| `ken/` | 40 / 40 | — |
| `chan/` | 17 / 17 | — |
| `interface/` | 11 / 11 | 1 / 1 |
| `dwarf/` | 1 / 1 | — |
| `fixedbugs/` | 583 / 583 | 416 / 417 |
| `abi/` | 14 / 14 | — |
| `typeparam/` | 140 / 140 | 42 / 42 |
| `typeparam/mdempsky/` | 8 / 8 | 4 / 4 |
| `simd/` | — | — |

### What passes mean

- **Selection** follows the 14 directories used by the [Go 1.26.0 test driver](https://github.com/golang/go/blob/go1.26.0/src/cmd/internal/testdir/testdir_test.go). Of 2,650 Go files, 1,487 have plain `// run` or `// compile` directives. We apply `js/wasm` build constraints with cgo disabled. Multi-package directories, compiler-specific flags, diagnostic matching and assembly checks are outside this sample.
- **Run fixtures** compile the original file and call `main`. Output must match the sibling `.out` file byte for byte after normalizing CRLF to LF. Missing `.out` means empty output. Each execution has a 90-second limit. Up to four workers run in parallel. Host load can affect timeouts. The CSV includes every timeout in the measured run.
- **Compile-only fixtures** get an empty exported function in a separate file to satisfy the standalone entry point requirement. The original file is unchanged. Validation checks the Wasm binary without executing package initializers or `main`. Uninstantiated generic functions have no executable bodies to check.
- **Library examples** retain their original package and function names. The driver reproduces the upstream working directory, stdout capture and time zone where needed. Of 672 original examples, 60 have no expected output and two lack standalone programs. SDK calls have a five-second deadline. Sizes and times include the driver and may differ from the earlier `main` wrapper.
- **External functions** become typed `go2wasm.extern` imports in standalone modules. Execution requires a provider. The sole remaining compile failure, `fixedbugs/issue6036.go`, uses array lengths beyond signed 32-bit `int` and offsets beyond 4 GiB. Go's standard js/wasm ABI uses 64-bit integers.

### Standard library package results

| Package | Exported names | Supported operations |
| --- | ---: | --- |
| `syscall/js` | 20 / 20 | Properties, constructors, synchronous callbacks and byte array copies |
| `encoding/json` | 25 / 25 | Objects, structs, streams and `RawMessage` |
| `encoding/xml` | 32 / 32 | Struct tags, attributes and streaming codecs |
| `math/big` | 25 / 25 | Arbitrary-precision integers, rationals and floats |
| `log` | 27 / 27 | Loggers, output flags, file and line numbers, `Fatal` and `Panic` |
| `runtime/debug` | 13 / 19 | Stack traces, GC statistics, heap and shadow stack limits, build info parsing |
| `context` | 17 / 17 | Cancellation causes, deadlines, timeouts, values and `AfterFunc` |
| `runtime` | 33 / 51 | `Goexit`, unwinding, heap samples, finalizers and stack frames |
| `reflect` | 72 / 76 | `TypeAssert`, dynamic types, `MakeFunc`, `MakeChan`, blocking and nonblocking sends and receives, close and `Select` |
| `os` | 99 / 119 | In-memory files, read-only Go tree, environment, streams and exit codes |
| `fmt` | 29 / 29 | Composite values, `Formatter`, `Scanner` and the `Scan` family |
| `time` | 73 / 73 | Dates, formatting, parsing, time zones and virtual timers |
| `runtime/trace` | 10 / 13 | User tasks, regions and log events |
| `flag` | 44 / 44 | Command-line flags, `FlagSet` and user-defined values |
| `math/rand` | 23 / 23 | Pseudorandom sources and reproducible seeded sequences |
| `go/ast` | 108 / 108 | Syntax tree traversal, filtering and printing |
| `go/token` | 96 / 96 | Tokens, file sets and source positions |
| `go/scanner` | 7 / 7 | Tokenization of Go source |
| `path/filepath` | 27 / 27 | Path operations and walking the module filesystem |
| `io/ioutil` | 8 / 8 | In-memory files and streams |
| `crypto/md5` | 4 / 4 | Checksums |
| `os/exec` | 7 / 9 | Executable lookup within the module, no process execution |
| `syscall` | 234 / 318 | Error values, constants, module environment and working directory |
| `testing` | 8 / 27 | Sequential subtests, cleanup and `AllocsPerRun` |
| `runtime/pprof` | 3 / 14 | Text snapshot of the current stack and task count |

Names count package-level exports. A matching name gives no guarantee about behavior or signatures.

### How the last two run fixtures passed

The source files, build constraints, timeouts and output comparisons are unchanged. All 944 previous passes still match. Only these two rows changed in the test directory report.

| Run fixture | Previous result | What passed |
| --- | --- | --- |
| `winbatch.go` | Execution error | The program reads `src/all.bat`, walks the mounted Go tree and checks batch files for CRLF endings. A separate negative test with a malformed file in a temporary tree named the file and exited with a nonzero status. |
| `fixedbugs/issue38093.go` | Missing import | The program interleaves timers and channels with synchronous calls back into Go using `js.FuncOf`, `Function.New` and `Invoke`. It exits with status 0. |

### Interpreting 100%

This percentage covers the eligible single-file `// run` programs for `js/wasm`. Three matching outputs exercise limited behavior.

- `const7.go` returns early on `js`.
- `fixedbugs/issue13268.go` accepts the error from a missing `go` executable, so it never checks a compiler diagnostic.
- `sigchld.go` ignores the `ENOSYS` result of `syscall.Kill`. No signal is delivered.

Counting these as failures would give **943 / 946 (99.7%)**. The CSV links show individual results. `syscall/js.ExampleFuncOf` has no reference output and contributes no pass to the example count.

The CSV results come from the native Go SDK. In a separate Chrome 159 check using the Web SDK, the original `issue38093.go` exited successfully both from source and from saved Wasm. An instrumented run counted 648 callbacks into Go. The count varies with timer scheduling. Browser checks also cover a JSON round trip through the in-memory filesystem and cancellation printing `worker stopped` from both source and saved Wasm. Run the upstream survey separately from other CPU-intensive jobs to reduce timing variability.

### Missing package-level names

Names are compared against Go 1.26.0 export data for `js/wasm`. Counts do not verify signatures or behavior.

- **`reflect`** · `FuncOf`, `SliceAt`, `ValueError`, `VisibleFields`
- **`runtime`** · `BlockProfile`, `BlockProfileRecord`, `CPUProfile`, `GoroutineProfile`, `LockOSThread`, `MutexProfile`, `NumCgoCall`, `Pinner`, `ReadTrace`, `SetBlockProfileRate`, `SetCPUProfileRate`, `SetCgoTraceback`, `SetDefaultGOMAXPROCS`, `SetMutexProfileFraction`, `StartTrace`, `StopTrace`, `ThreadCreateProfile`, `UnlockOSThread`
- **`runtime/debug`** · `CrashOptions`, `SetCrashOutput`, `SetMaxThreads`, `SetPanicOnFault`, `SetTraceback`, `WriteHeapDump`
- **`runtime/trace`** · `FlightRecorder`, `FlightRecorderConfig`, `NewFlightRecorder`

### Reproduce locally

Run from a [go2wasm-bench checkout](https://github.com/go-wyvern/go2wasm-bench) alongside go2wasm. The combined test command downloads the Go 1.26.0 source archive, checks its SHA-256 digest, extracts temporary fixtures and leaves two CSV reports. To skip the archive download, point `GO2WASM_GO_TEST` at a trusted Go 1.26.0 source tree's `test` directory. Regular `go test ./...` runs skip the download. The test runner mounts the active Go 1.26.0 toolchain's `runtime.GOROOT()` read-only. Use a full installation with `src/all.bat`. The script requires a 100% pass rate on the 946 eligible run fixtures, 80 specific run fixtures and at least 537 passing examples, with separate minimums for `log`, `context`, `encoding/json`, `encoding/xml`, `fmt`, `math/big`, `os`, `reflect`, `runtime` and `time`. Consult the reports for individual failures.

```sh
(cd ../go2wasm && CGO_ENABLED=0 go test ./...)
sh scripts/test-go.sh ../go2wasm audit
GO2WASM_REPORT_DIR=./out sh scripts/test-go.sh ../go2wasm
GO2WASM_REPORT_DIR=./out sh scripts/test-go.sh ../go2wasm examples-extra
```

## Standard library inventory

Go 1.26.0 `js/wasm`, cgo disabled. Of 176 public packages, 160 passed and 16 are unavailable.

Each probe compiles a blank import and runs an empty main with the offline SDK. This checks initialization. Name counts exclude methods and do not verify signatures or behavior.

[Browse package results and Wasm sizes by commit](https://go-wyvern.github.io/go2wasm-bench/#stdlib)

| Package | Compile and run | Exported names present / upstream |
| --- | --- | ---: |
| `archive/tar` | Pass | 31 / 31 |
| `archive/zip` | Pass | 19 / 19 |
| `bufio` | Pass | 25 / 25 |
| `bytes` | Pass | 64 / 64 |
| `cmp` | Pass | 4 / 4 |
| `compress/bzip2` | Pass | 2 / 2 |
| `compress/flate` | Pass | 16 / 16 |
| `compress/gzip` | Pass | 13 / 13 |
| `compress/lzw` | Pass | 7 / 7 |
| `compress/zlib` | Pass | 15 / 15 |
| `container/heap` | Pass | 6 / 6 |
| `container/list` | Pass | 3 / 3 |
| `container/ring` | Pass | 2 / 2 |
| `context` | Pass | 17 / 17 |
| `crypto` | Pass | 31 / 31 |
| `crypto/aes` | Pass | 3 / 3 |
| `crypto/cipher` | Pass | 16 / 16 |
| `crypto/des` | Pass | 4 / 4 |
| `crypto/dsa` | Pass | 13 / 13 |
| `crypto/hkdf` | Pass | 3 / 3 |
| `crypto/hmac` | Pass | 2 / 2 |
| `crypto/md5` | Pass | 4 / 4 |
| `crypto/pbkdf2` | Pass | 1 / 1 |
| `crypto/rand` | Pass | 5 / 5 |
| `crypto/rc4` | Pass | 3 / 3 |
| `crypto/rsa` | Pass | 1 / 24 |
| `crypto/sha1` | Pass | 4 / 4 |
| `crypto/sha256` | Pass | 7 / 7 |
| `crypto/sha3` | Pass | 16 / 16 |
| `crypto/sha512` | Pass | 13 / 13 |
| `crypto/subtle` | Pass | 8 / 8 |
| `crypto/x509` | Pass | 4 / 112 |
| `crypto/x509/pkix` | Pass | 10 / 10 |
| `database/sql` | Pass | 40 / 40 |
| `database/sql/driver` | Pass | 46 / 46 |
| `debug/buildinfo` | Pass | 3 / 3 |
| `debug/dwarf` | Pass | 249 / 249 |
| `debug/elf` | Pass | 1567 / 1567 |
| `debug/gosym` | Pass | 10 / 10 |
| `debug/macho` | Pass | 128 / 128 |
| `debug/pe` | Pass | 114 / 114 |
| `debug/plan9obj` | Pass | 12 / 12 |
| `embed` | Pass | 1 / 1 |
| `encoding` | Pass | 6 / 6 |
| `encoding/ascii85` | Pass | 6 / 6 |
| `encoding/asn1` | Pass | 36 / 36 |
| `encoding/base32` | Pass | 9 / 9 |
| `encoding/base64` | Pass | 11 / 11 |
| `encoding/binary` | Pass | 22 / 22 |
| `encoding/csv` | Pass | 9 / 9 |
| `encoding/gob` | Pass | 9 / 9 |
| `encoding/hex` | Pass | 14 / 14 |
| `encoding/json` | Pass | 25 / 25 |
| `encoding/pem` | Pass | 4 / 4 |
| `encoding/xml` | Pass | 32 / 32 |
| `errors` | Pass | 7 / 7 |
| `expvar` | Pass | 15 / 15 |
| `flag` | Pass | 44 / 44 |
| `fmt` | Pass | 29 / 29 |
| `go/ast` | Pass | 108 / 108 |
| `go/build` | Pass | 16 / 16 |
| `go/build/constraint` | Pass | 11 / 11 |
| `go/constant` | Pass | 39 / 39 |
| `go/doc` | Pass | 19 / 19 |
| `go/doc/comment` | Pass | 16 / 16 |
| `go/format` | Pass | 2 / 2 |
| `go/importer` | Pass | 4 / 4 |
| `go/parser` | Pass | 13 / 13 |
| `go/printer` | Pass | 8 / 8 |
| `go/scanner` | Pass | 7 / 7 |
| `go/token` | Pass | 96 / 96 |
| `go/types` | Pass | 161 / 161 |
| `go/version` | Pass | 3 / 3 |
| `hash` | Pass | 5 / 5 |
| `hash/adler32` | Pass | 3 / 3 |
| `hash/crc32` | Pass | 12 / 12 |
| `hash/crc64` | Pass | 8 / 8 |
| `hash/fnv` | Pass | 6 / 6 |
| `hash/maphash` | Pass | 7 / 7 |
| `html` | Pass | 2 / 2 |
| `html/template` | Pass | 37 / 37 |
| `image` | Pass | 51 / 51 |
| `image/color` | Pass | 34 / 34 |
| `image/color/palette` | Pass | 2 / 2 |
| `image/draw` | Pass | 10 / 10 |
| `image/gif` | Pass | 10 / 10 |
| `image/jpeg` | Pass | 8 / 8 |
| `image/png` | Pass | 13 / 13 |
| `index/suffixarray` | Pass | 2 / 2 |
| `io` | Pass | 52 / 52 |
| `io/fs` | Pass | 48 / 48 |
| `io/ioutil` | Pass | 8 / 8 |
| `iter` | Pass | 4 / 4 |
| `log` | Pass | 27 / 27 |
| `log/slog` | Pass | 75 / 75 |
| `log/syslog` | Pass | 33 / 33 |
| `maps` | Pass | 10 / 10 |
| `math` | Pass | 97 / 97 |
| `math/big` | Pass | 25 / 25 |
| `math/bits` | Pass | 50 / 50 |
| `math/cmplx` | Pass | 27 / 27 |
| `math/rand` | Pass | 23 / 23 |
| `math/rand/v2` | Pass | 28 / 28 |
| `mime` | Pass | 10 / 10 |
| `mime/multipart` | Pass | 10 / 10 |
| `mime/quotedprintable` | Pass | 4 / 4 |
| `net` | Pass | 42 / 102 |
| `net/http` | Pass | 140 / 187 |
| `net/http/cookiejar` | Pass | 4 / 4 |
| `net/http/httptest` | Pass | 5 / 9 |
| `net/http/httptrace` | Pass | 7 / 7 |
| `net/http/httputil` | Pass | 13 / 18 |
| `net/mail` | Pass | 9 / 9 |
| `net/netip` | Pass | 19 / 19 |
| `net/rpc` | Pass | 22 / 25 |
| `net/rpc/jsonrpc` | Pass | 5 / 5 |
| `net/textproto` | Pass | 14 / 14 |
| `net/url` | Pass | 16 / 16 |
| `os` | Pass | 99 / 119 |
| `os/exec` | Pass | 7 / 9 |
| `os/signal` | Pass | 6 / 6 |
| `os/user` | Pass | 11 / 11 |
| `path` | Pass | 9 / 9 |
| `path/filepath` | Pass | 27 / 27 |
| `plugin` | Pass | 3 / 3 |
| `reflect` | Pass | 72 / 76 |
| `regexp` | Pass | 9 / 9 |
| `regexp/syntax` | Pass | 78 / 78 |
| `runtime` | Pass | 33 / 51 |
| `runtime/coverage` | Pass | 5 / 5 |
| `runtime/debug` | Pass | 13 / 19 |
| `runtime/metrics` | Pass | 11 / 11 |
| `runtime/pprof` | Pass | 3 / 14 |
| `runtime/race` | Pass | 0 / 0 |
| `runtime/trace` | Pass | 10 / 13 |
| `slices` | Pass | 40 / 40 |
| `sort` | Pass | 22 / 22 |
| `strconv` | Pass | 38 / 38 |
| `strings` | Pass | 60 / 60 |
| `structs` | Pass | 1 / 1 |
| `sync` | Pass | 12 / 12 |
| `sync/atomic` | Pass | 47 / 47 |
| `syscall` | Pass | 234 / 318 |
| `syscall/js` | Pass | 20 / 20 |
| `testing` | Pass | 8 / 27 |
| `testing/fstest` | Pass | 3 / 3 |
| `testing/iotest` | Pass | 10 / 10 |
| `testing/quick` | Pass | 8 / 8 |
| `testing/slogtest` | Pass | 2 / 2 |
| `text/scanner` | Pass | 21 / 21 |
| `text/tabwriter` | Pass | 9 / 9 |
| `text/template` | Pass | 16 / 16 |
| `text/template/parse` | Pass | 54 / 54 |
| `time` | Pass | 73 / 73 |
| `time/tzdata` | Pass | 0 / 0 |
| `unicode` | Pass | 294 / 294 |
| `unicode/utf16` | Pass | 7 / 7 |
| `unicode/utf8` | Pass | 19 / 19 |
| `unique` | Pass | 2 / 2 |
| `unsafe` | Pass | 9 / 9 |

### Unavailable packages

`crypto/ecdh`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/elliptic`, `crypto/fips140`, `crypto/hpke`, `crypto/mlkem`, `crypto/mlkem/mlkemtest`, `crypto/tls`, `net/http/cgi`, `net/http/fcgi`, `net/http/pprof`, `net/smtp`, `testing/cryptotest`, `testing/synctest`, `weak`

Reproduce in go2wasm-bench with `sh scripts/test-go.sh ../go2wasm audit`. The inventory excludes commands, internal packages and vendored dependencies.
