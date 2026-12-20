---
---
# Roadmap

[Overview](../README.md) · [Design](design.md) · [Use cases](use-cases.md) · [简体中文](zh-CN/roadmap.md)

<!-- guide-body -->

The first five milestones and the first four parts of phase 6 have working prototypes. The compiler still targets a subset of Go.

## 1. Go SSA to standalone WebAssembly

**Question** — Can a pure Go library turn an in-memory Go package into a portable, executable Wasm file?

- Parse and type check selected files. Build Go SSA, lower scalar operations and emit binary Wasm directly.
- Exercise arithmetic, branching, Phi copies in loops, private helpers, recursion and multiple files through the CLI and SDK.
- Reject unsupported language constructs with useful errors. Keep source compilation separate from loading a saved file.

**Acceptance** — Build with cgo disabled. Compile a small package with no tools on the subprocess search path. Validate an empty import table and run the same bytes in a pure Go engine and a browser-compatible engine. Compare with native Go, including `SumSquares(10) = 385`, `Fib(10) = 55`, integer edge cases and simultaneous variable swaps. Record module size and compile time separately from engine startup.

## 2. Data, memory and standalone runtime

**Verified.** The wasm32 layout covers static data, a shadow stack and a heap. The compiler handles pointers, arrays, structs, slices, multiple results, bounds checks and package initialization. Standalone modules include an allocator and a non-moving, conservative collector when needed.

**Acceptance results** are reproducible with `examples/memory`. Chrome and the pure Go engine both returned `102256` for `Simulate(10)` from the same file. Across 400 calls on one browser instance, results matched native Go and linear memory stayed at 320 KiB. Both `At(-1)` and `At(2)` trapped. Separate tests cover automatic GC, unreachable cycles and memory reuse.

## 3. Host and guest linking

**Verified.** A host exports its memory, function table, allocator and GC. Guests use `import "host"` to reference exported functions and their associated types. The host uses `call_indirect` to invoke named guest callbacks synchronously.

**Acceptance results** cover two simultaneous guests, replacing one guest, cross-module pointer lifetime, stale callbacks and incompatible layouts. The pure Go test ran 100 load, call and unload cycles with 300 collections and zero remaining heap blocks. Chrome checked memory and table identity and confirmed that guest slots were cleared after unload.

## 4. Imports and scripting semantics

**Verified.** The CLI resolves source packages offline. The SDK accepts a map of import paths to files. One build shares type and SSA information for each dependency. Scripts can import the host package and use methods, interfaces, closures and cooperative `go` tasks.

**Acceptance results** come from `examples/events`. Chrome reported 0 after setup and 5 after startup. A collection and an unrelated event left the score at 5. The first frame raised it to 15, and a second frame left it at 15. Reloading a script while it was waiting did not resume its old task. `TestLinkGoTasks` also exercises two independent tasks waiting for different events.

The phase 4 scheduler yielded at `event.Wait`. Phase 6.3 extends it to channels and explicit yields. Cross-build caching remains open.

## 5. Browser editing and distribution

**Verified.** The [playground](https://go-wyvern.github.io/go2wasm/play/) builds Wasm in a compiler Worker. Once it transfers the bytes, the SDK terminates that Worker and starts a separate execution Worker. Open the [prebuilt example](https://go-wyvern.github.io/go2wasm/play/?example=wasm) and click Run to inspect the requests.

**Acceptance results** come from Chrome 159. Editing a dependency changed the result from 14 to 21 for the same input. A fresh browser context ran saved Wasm without requesting the compiler Worker, Go support script or compiler binary. The live Worker count returned to zero after compile cancellation, invalid source and three interruptions of a busy loop. `web/go2wasm.test.mjs` also checks compiling and linking a host and guest, then resuming a suspended event handler.

## 6. Expand Go language coverage

Each batch extends the same direct Go SSA to Wasm pipeline. Compare results with native Go, then run from source and saved Wasm through the CLI and browser. Dependencies must also fit the supported language features.

### 6.1 Values and generics · verified

- Byte indexing, slicing, concatenation, ordering and UTF-8 iteration cover invalid encodings, empty strings and cross-module lifetime.
- Map creation, updates, lookups with presence checks, deletion, clearing and iteration cover growth, composite keys, interface keys and GC.
- Concrete uses specialize generic functions, types and their methods. Public host declarations still require concrete types.
- Numeric support includes integer and float conversions, `min`, `max`, complex arithmetic and conversions.

[Run Walk](https://go-wyvern.github.io/go2wasm/play/?example=walk). `Walk(2)` returns `40`. Save the module and open it in a new window. Invoke `Walk` with `3` to get `90`. In `TestLinkRangeResume` a task pauses during string and map iteration. Forced GC between resumptions preserves both iterators and the total reaches `25`.

### 6.2 Unwinding and recovery · verified

- Registration captures the function, receiver and arguments. Tests cover loops, function iterators, closures, generics, interface methods and named results.
- Panics unwind through recursive calls, hosts and guest callbacks. Tests cover direct recovery, nested panics, re-panic, `panic(nil)` and common runtime errors.
- `TestLinkSuspendDuringUnwind` waits inside deferred calls, interleaves another task and forces GC while suspended. The final value is `99`.

[Run Timeout](https://go-wyvern.github.io/go2wasm/play/?example=unwind). Input `0` returns `5000`. Input `2` returns `2000`. The saved module also runs directly. Phase 6.2 introduced ABI v3 for linked hosts and guests.

### 6.3 Channels and cooperative scheduling · verified

- `TestCompileChannels` checks FIFO delivery, directional channel types, buffer wraparound, `range` and the zero value after a closed channel drains. `TestCompileSelect` covers disabled nil cases, `default`, operand evaluation and multiple ready cases.
- `TestChannelSchedule` exercises blocking sends and receives, wakeups on close, and suspension inside a deferred function. `TestChannelRecovery` checks recoverable send and close errors. `TestChannelDeadlock` checks that a synchronous call traps when no task can make progress.
- `TestChannelPoll` checks that other tasks can run during polling and that 2,048 buffered send/receive pairs trigger no additional GC cycles. `TestLinkChannelBudget` verifies that the host regains control and can deliver a stop event to a polling task.
- `TestLinkChannelWake` parks a guest inside a host `select`, runs GC, then delivers an event that wakes the receiver. The result is `42`. Unloading a waiting guest removes its pending cases.

[Run Pipeline](https://go-wyvern.github.io/go2wasm/play/?example=channels). `Pipeline(4)` returns `30`. Save the module and call `Pipeline(10)` to get `385`. Both work without external events. Rebuild linked hosts and guests together for ABI v4.

### 6.4 Compatibility checks and portable library sources

The [compatibility report](compatibility.md) separates import coverage, exported names, differential tests and upstream fixtures. It compares 44 language cases in standalone modules and linked guests with native Go and runs 22 groups of library behavior tests. Fixes include generic `unsafe` layout, nested shifts, empty string slices and panic diagnostics. The CLI, Go SDK and browser Worker support printed output.

### Task exit, cancellation and reflected channels

Added `log`, `context`, `runtime/debug`, `runtime.Goexit`, `reflect.MakeChan` and `reflect.Select`.

### Recursion, memory management and concurrency stress tests

The offline bundle adds 13 public packages. The runtime drops dead roots earlier, indexes dense heaps, groups free blocks by size and reuses saved frames. It supports deeper recursion, finalizer resurrection and bounded heap sampling.

[Go 1.26.0 results](compatibility.md) include 946 / 946 single-file run fixtures, 475 / 476 compile-only fixtures and 160 / 176 import and initialization checks passing. Standalone modules now support synchronous `syscall/js` callbacks. The native CLI and Go SDK also support an explicit read-only GOROOT mount.

### Future performance work

Measure a numeric library, a plugin host and an interactive editor built through an external adapter. Track cold compilation, changed-function rebuilds, module size, peak memory, startup and steady-state performance independently.

**Acceptance** — Publish reproducible inputs, environment details, comparison baselines and repeated measurements. For incremental builds, check that edited programs match clean builds, including changes that invalidate callers or types. For interactive programs, include frame-time percentiles alongside average throughput.
