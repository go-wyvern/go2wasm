---
---
# Roadmap

[Overview](../README.md) · [Design](design.md) · [Use cases](use-cases.md) · [简体中文](zh-CN/roadmap.md)

<!-- guide-body -->

The first four milestones have working prototypes. Milestones 5 and 6 describe planned work and its acceptance criteria.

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

**Remaining work** includes cross-build caching, strings, maps, channels, `defer` and panic recovery. Tasks yield explicitly through `event.Wait`. The scheduler cannot preempt a busy loop.

## 5. Browser editing and distribution

Package the compiler for a Web Worker. Transfer the resulting module to a separate execution environment. Keep the compiler out of the path for saved modules.

**Acceptance** — Test editing, compilation, execution, stop and restart. Record browser requests showing that the precompiled path skips compiler downloads. Check that repeated runs release Worker resources.

## 6. Workloads and incremental compilation

Measure a numeric library, a plugin host and an interactive editor built through an external adapter. Track cold compilation, changed-function rebuilds, module size, peak memory, startup and steady-state performance independently.

**Acceptance** — Publish reproducible inputs, environment details, comparison baselines and repeated measurements. For incremental builds, check that edited programs match clean builds, including changes that invalidate callers or types. For interactive programs, include frame-time percentiles alongside average throughput.
