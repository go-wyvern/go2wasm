# Original SPX host and guest validation

Local work is on `codex/original-spx-host-guest`. HEAD, main and origin/main remain `2ddf298f1eafb31ce1a68c0e801a61879a63ea5a`. Changes are uncommitted. This report is an intermediate checkpoint, not a claim that all seven milestones or acceptance conditions are complete.

## Go compatibility

| Bench suite | Passing / eligible | Evidence |
| --- | ---: | --- |
| Single-file runs | 946 / 946 | `/private/tmp/go2wasm-final-compat-runs.log` |
| Compile only | 476 / 476 | Same run and `go2wasm-final-compat-runs/testdir.csv` |
| Library examples | 610 / 610 | `/private/tmp/go2wasm-final-compat-examples-expanded.log` |
| Library imports and initialization | 176 / 176 | `/private/tmp/go2wasm-final-compat/stdlib.csv` |

The eligible corpus and expectations are retained. The compile-only fixtures explicitly select the 64-bit Go integer model used by upstream js/wasm; ordinary runs retain the original 32-bit default. Physical pointers remain 32-bit in both modes. The previously missing packages include actual upstream implementations and functional interoperability checks; weak pointers and synctest use real GC and scheduling support.

The complete compiler suite passed after the aggregate lifetime, shared panic and metadata changes, and again after initial scalar fusion and trace optimizations. Relevant logs are `/private/tmp/go2wasm-final-with-bubbles.log`, `/private/tmp/go2wasm-reflect-cache-full.log`, and `/private/tmp/go2wasm-inline-scalar-full.log`. Subsequent nil-check and wider scalar-fusion changes passed focused linking, model, lifetime, panic and pointer tests; a final full run is still required after optimization stabilizes.

## Architecture and source compilation

The isolated bench worktree is `/private/tmp/go2wasm-bench-original`, with integration under `games/runner-original` and `games/native-original`. Both modules are compiled by go2wasm and use original SPX v4.0.4 and scratchcompat. Generated game Go is unchanged; a separate lifecycle file queues main through an ordinary shared channel service. The original SPX random streams, coroutine budgets and event code remain intact. No SPX import-path branches occur in the general compiler or runtime.

The full Host includes XGo and go2wasm. Its browser source path uses the running Host's export-data manifest, rather than replacement packages or embedded stale type declarations. Browser checks compiled both raw generated Go and original `.spx`, instantiated the resulting Guest, and completed game 376411458's replay. The source-built game matched the stock ixgo sprite transforms, positions and velocities at all 580 common observed ticks. The older diagnostic misses the first two native startup ticks, so this does not establish complete frame equality.

That tested full Host is `/private/tmp/ispx-source-full/ispx.wasm`, 86,580,846 bytes, SHA256 `3003e1804cc44b1620e7d262861e2a3f5beb351f5359015d84f6adf1aa45f2a5`. Its report is `source-replay.json` in the same directory. A configurable, fingerprinted maximum of 1 GiB lets a self-hosted compiler exceed the legacy 256 MiB shared limit. Defaults and legacy contracts retain their original limit. Native linking tests verify a Guest can access memory beyond 256 MiB only with the explicit larger Host contract.

## Favorite coverage and remaining size work

The corpus contains 54 Favorite games. Every raw generated Go source compiled in complete scans. Source hashes and actual byte denominators are recorded per game. No source rewriting or denominator inflation is used.

An intermediate exact pair is Host `/private/tmp/ispx-compiler-fast/ispx.wasm` (85,934,194 bytes, SHA256 `4888c979a6b613f199ccaf68b241b2ccdd0254a06dbc056f96213fb125703287`) with Guests and measurements under `/private/tmp/go2wasm-favorite-fast`. At that snapshot, 54/54 compiled and 11/54 met the 5x size target; median ratio was 6.28x. Later metadata column/delta packing, trace reduction, scalar fusion and nil-check elimination further reduce output and require a fresh complete scan. These counts must not be presented as the current final acceptance result.

The sharing and size improvements are general: shared exact Go types and callback shapes, Host-owned typed panic helpers, generic receiver adapters, complete promoted method sets with shared ancestor records, compact Wasm symbol names, constant interface-array folding, metadata relocation tables and literal packing. Tests preserve method callability, private type identity, mutable literal backing storage, GC and unload behavior.

## Replay and runtime performance

With the corrected wide slice layout, game 376411458 matched 580 common tick state traces and its final screenshot had zero differing pixels. Game 211393717 also had zero differing final pixels. Complete per-frame image equality for every game remains unverified.

The old-snapshot 54-game gameplay diagnostic is running sequentially in `/private/tmp/ispx-all54-diagnostic-e9kaahcr`; it fixes Host/Guest/SDK hashes, reuses original replay input and seed behavior, and requires maxFPS 90 and complete input consumption. Measurements during concurrent compiler work are diagnostic. Several games fall below 55 FPS, with hundreds of thousands of allocations per frame. New general aggregate lifetime optimizations reduce time-operation allocations in a separate microprobe, but fresh controlled gameplay results are required.

A separate frame capture harness records state and framebuffer hashes without producing FPS samples. It installs observers before startup to cover the initial ticks. A completed replay or a matching final screenshot is insufficient for the requested frame-by-frame acceptance.

## Compilation time

The new paired benchmark under `games/native-original/compile.cjs` uses exact identical generated Go in serial Chrome workers. Its benchmark-only Host entry measures the actual compileSources path, excluding source transfer and Wasm instantiation. Host preparation is reported separately. Each pair uses three trials and alternates backend order.

For game 376411458, the initial browser Go-to-Wasm median was 3346.6 ms versus ixgo 70.4 ms. The optimized snapshot in `/private/tmp/ispx-compiler-fast/376411458-paired.json` reduced it to 440.8 ms, versus ixgo 106.4 ms during that diagnostic run. The requested time target remains unmet. Native compilation timings are reported separately and do not substitute for this browser comparison.

The remaining acceptance work is to complete all-game state/image comparison, finish size convergence for every Guest, reduce real compiler and gameplay costs, and repeat the full paired performance matrix under controlled conditions. Integration has not been migrated into the SPX repository.

## Latest full-corpus checkpoint

The current local compiler passed a clean-cache full suite after the result-cell, import-compaction, root-liveness and defer fixes (`/private/tmp/go2wasm-final-current-full.log`; clean-cache rerun `/private/tmp/go2wasm-result-full-cache` also passed). The final current native Host/Guest scan used Host `/private/tmp/ispx-final-current2/ispx.wasm`, SHA256 `6fefdf8cb23c6c05ebe8439e163ce6611248ef80567bbe7e15fa76285ef5fd1f`, 77,949,322 bytes. All 54 Guests compiled with matching cold/prepared Wasm bytes and no errors. The scan has 35/54 size passes, median ratio 4.495x and maximum 6.757x; 19 games remain above 5x. Report: `/private/tmp/go2wasm-favorite-current2/report.json`.

The final browser pair for game 376411458, using a benchmark-tagged current Host and the same generated Go source in serial Chrome workers, measured Go→Wasm 263.20 ms versus ixgo Go→interp 69.00 ms. Report/log: `/private/tmp/ispx-compile-current/376.log`. This remains above the requested compilation-time target.

The fixed full-frame diagnostic compared stock ixgo Host and the pinned go2wasm Candidate over every Favorite replay. Both sides had complete state and framebuffer coverage for all 54 games with no missing or duplicate ticks. 49/54 games were exactly equivalent in observed engine state and complete RGBA framebuffer hashes. Five had first differences: 28741666 at tick 231, 30746682 at framebuffer tick 173 while observed state remained equal, 122887581 at tick 157, 866853951 at tick 319, and 976295365 at tick 628. Full report: `/private/tmp/ispx-all54-diagnostic-e9kaahcr/full54-comparison.json`; raw reports are `ixgo-all54-frames.json` and `candidate-all54-frames.json` in that directory. This is the complete diagnostic result and leaves five replay-equivalence failures to investigate.

The older fixed-candidate replay performance diagnostic measured 47/54 at or above 55 FPS, with seven below the threshold. The fresh result-cell optimization reduced time constructor allocations in a real Host/Guest probe from 160,000 to 70,000 per 10,000 operations and improved representative 307 FPS modestly, but controlled all-game FPS measurements against ixgo are still outstanding. No FPS result is inferred from the full-frame hash run because its state queries and framebuffer readbacks intentionally perturb timing.
