# Original SPX integration inventory

This inventory records local stage 1 experiments on 2026-12-21. Compiler changes are on `codex/original-spx-host-guest`, based on `2ddf298f1eafb31ce1a68c0e801a61879a63ea5a`. The probes use the working compiler changes and SPX v4.0.4 from the module cache. No SPX or scratchcompat source was rewritten.

## Inputs and package selection

`go list` for the original SPX and scratchcompat packages under `GOOS=js GOARCH=wasm CGO_ENABLED=0` returned 240 packages. There were 197 standard-library dependencies and 43 nonstandard packages, with 2,428,993 selected nonstandard Go source bytes before the portable gid selection.

The local SPX checkout has a dev branch at `c722f8f81c5e5f8414d86bdbc653d6cd821da28f` from 2026-12-14. Its active branch is `codex/forward-xgo-web` at `60b6465955888b1dbeccc8baa1613b61039170bb`, with unrelated untracked files. The probe uses the benchmark's pinned module version and leaves that checkout untouched. A later dev revision needs a separately identified paired baseline.

All 54 cached generated Go files in `/private/tmp/go2bench.GvEEW2Jk/work74/measure/src` match the `goSHA256` values in the benchmark archive for compiler `2ddf298f1eafb31ce1a68c0e801a61879a63ea5a`. They are the original XGo output before the scene adaptation step.

The original SPX package exports the generic function `XGot_Game_XGox_GetWidget[T]`. The generated corpus contains no direct selector-based generic instantiation of SPX functions. Generic functions also occur within dependencies, including spbase math operations, coroutine channel waits, engine factories, and base slice helpers. The host compiler must specialize their actual internal uses.

## Actual original-source build results

| Probe | Observed result |
| --- | --- |
| Original Go file selection | `github.com/visualfc/gid.fastGet` requires its gc-runtime assembly implementation |
| Upstream portable gid selection | Advances to missing `net/http.Client` in original SPX ZIP registration |
| General HTTP Client support | Advances to the old one-package export restriction on `spx.AllOtherScripts`, whose type is defined in `internal/core/event` |
| New `CompileHostPackages` with SPX and scratchcompat | Original-package host builds successfully |

The gid experiment selects upstream `gid.go` and `gid_slow.go`. These provide the library's existing `runtime.Stack` fallback. The selected SPX and scratchcompat source files remain unchanged. The standard Go js/wasm file selection chooses `gid_fast.go`, which accesses the standard gc runtime's goroutine register and is unsuitable for another Go runtime.

The HTTP repair retains upstream Go 1.26 Client policy over a `RoundTripper`, including redirects, cookie jars, context and legacy cancellation, and timeouts. The portable default transport explicitly reports unsupported outbound networking. Applications can install a transport. This allows the original ZIP scheme registration to compile while accurately exposing the remaining network capability limit. Native and Node.js Wasm semantic tests passed.

The successful host build used `-tags go2wasm_wide` and

```go
e.CompileHostPackages(app, "github.com/goplus/spx/v4", "github.com/goplus/spx/v4/pkg/scratchcompat")
```

It produced 26,636,849 bytes in approximately 3.095 seconds on this machine. The app exports a seed function and a call to original scratchcompat random behavior. This measurement establishes compilation of the original package graph. It does not establish initialization, gameplay, protocol, or performance acceptance.

The first complete direct guest scan produced 3 successful builds, 43 callback-limit failures, 5 unknown host callback failures, and 3 integer-overflow failures. The callback failure involving `scratch.Value.Equal` follows an exported SPX alias back to its defining package. Many callback-limit failures occur while boxing `*Game` or a sprite with many promoted SPX methods.

The actual integer-overflow cases are

- `527174167` passes `109017817990` to `spx.NewList`.
- `939292384` passes `161722101116090000` to `spx.NewList`.
- `976295365` passes `190000000000000000` to `SetLayer__1`.

These are original Go sources and require the reference's integer semantics. The data-model work is needed by real Favorite games as well as the compile-only `issue6036` fixture.

The three initial successful guest modules are substantially above the size target. Their source-to-Wasm measurements are `211393717` at 10,188 to 1,408,268 bytes, `376411458` at 5,504 to 1,393,786 bytes, and `471782939` at 27,246 to 2,624,611 bytes. These are diagnostic baseline results during linker development and require renewed measurement after the callback and type-retention work.

## Reference protocol and timing scope

Original `pkg/ispx/bridge_js.go` registers `ispx_build`, `ispx_start`, `ispx_stop`, `ispx_input_recording_finish`, and `ispx_input_session_status`. Build accepts an object of byte arrays or array buffers. Go errors are returned as JavaScript Error objects. Start and stop launch their long-running operations asynchronously.

Replay and record preparation happen before the asynchronous run. Recording finish returns JSON bytes in a Uint8Array. Input status includes mode, phase, completion, exhaustion, current tick, next frame, frame count, and an optional error. Runtime failures call `gdspx_ext_on_runtime_panic` and request a reset through `gdspx_ext_request_reset`.

`BuildFS` stops the previous run and releases the previous interpreter. It generates Go with XGo, calls `LoadFile`, optionally applies the SSA transform, and constructs the interpreter. The project resource schema is published only after these steps succeed. The default benchmark Go-to-interpreter scope measures `LoadFile` and `NewInterp`, with interpreter setup and XGo generation reported separately.

The host preloads SPX, scratchcompat, standard library packages, and selected qiniu packages. It also supplies a generic widget lookup patch for ixgo's type-specialization requirements. The go2wasm path needs its own general generic-body and specialization support.

## Replay clocks and current observations

Original replay sessions install a fixed engine delta time and deterministic seed 1. The random state uses separate streams by coroutine ID after rebasing against the scheduler's last allocated ID. SPX initialization installs the Scratch list random source in the shared scratch package.

Additional scheduler rounds depend on wall time. `frame.go` uses a script budget of three quarters of the default stepping interval, and `queueNextRound` compares `time.Now()` with its work deadline. Warp loops have a separate 500 millisecond budget. Main watchdog checks also use wall time. A fixed engine delta does not control all these inputs.

Two stock ixgo screenshot diagnostics of game `30746682` completed the same 60 Hz replay with the same input digest and tick range. Their captured images and final visible material counts differed. The existing diagnostic captures a checkpoint during the first default-framebuffer submission. An attempted microtask capture observed the current input tick advancing before the capture callback. This makes capture alignment an explicit issue to resolve before attributing intermediate-frame differences to game execution.

A separate terminal-state probe waits for replay completion and two animation-frame callbacks, rechecks the frozen replay status, and saves the complete raw RGBA buffer. Both runs completed and exhausted at tick 1039 with nextFrame and frameCount both 1040. The 691,200-byte RGBA buffers differ at 3,904 pixels, including 3,744 pixels within the material area. The final visible sand and water counts were 2,496 and 2,715 in the first run, and 2,496 and 2,795 in the second run.

The frozen RGBA hashes are `f308395218ff9fb6a0ef3d3a8aeb00e1549ed404cda2bf990af2a806b202f9d0` and `3967219f6eee2c48f750d1720d986bb40dc98fa1f4e650d6fc19f41b42fba84b`. This difference remains after removing intermediate checkpoint capture and checking the same terminal state, so the intermediate draw-hook timing does not explain it. The underlying cause remains unproven. Wall-time admission of script rounds is a concrete candidate. The original source specifies seed 1 at session creation, but this experiment did not instrument the released binary's random state.

These probes are diagnostic runs and provide no FPS measurements. They establish that this reference workload's frozen rendered output is not identical across these two runs. They do not establish a first divergent state or prove that all reference workloads vary.

The stock reference uses ispx SHA-256 `f754641d26c249e465500d67d48cf6b9f66e6bc810fc8b1af2d96d7e9e0a976f` and engine SHA-256 `f9cf8153109c97af35ee456232419edf8ffe87d822398bf633a89028744e26cf`. The local browser is Chrome `159.0.8154.110` on macOS, headless, at 480 by 360 with `maxFPS=90`. The sand-and-water replay digest is `50123fae906293aa1ae040d6d4b153a11bffa356f7fdf0987ce11df68e63ca97`.

## Reproduction artifacts

The actual original-package protocol runner now builds from the selected
`games/runner-original` files in the isolated bench worktree. Its `main` installs
the JavaScript protocol and starts a persistent control worker. Each raw XGo
Guest gets only a separate lifecycle entry file; the generated source stays
unchanged. Shared scheduler cooperation allows a synchronous Host channel wait
to run ready Guest peers while keeping each task's cancellation ownership.

Three paired browser replays completed with the original source Host and the
released ixgo player. These exploratory runs used the earlier virtual clock:

| Favorite | go2wasm FPS | ixgo FPS | Different final pixels |
| --- | ---: | ---: | ---: |
| 30746682 | 12.44 | 38.62 | 37,826 |
| 376411458 | 60.006 | 60.018 | 2,736 |
| 211393717 | 60.005 | 59.885 | 972 |

Each pair used the same replay bytes, original SPX 4.0.4 engine, 60 Hz input,
`maxFPS=90`, Chrome 159, and 480 by 360 headless canvas. Reports, screenshots,
pixel differences, and input hashes are under
`/private/tmp/ispx-crossqueue/representative`. These runs establish actual
playback and input completion for these three games; the output and performance
criteria are not satisfied. The terminal screenshots are not a frame-by-frame
comparison. For 30746682 the board-redraw activity counts also differed, 502
versus 146, so the timing samples did not perform equivalent simulation work.

The default `time.Now` reads the cooperative virtual clock, which cannot expire
an SPX wall-time script budget during a long Wasm call. The optional general
`WallClock` service now samples elapsed system time on each call. New paired
measurements must use that capability before assessing original scheduler
behavior or optimizing the slow 30746682 result.

Subsequent original-source measurements enabled `WallClock` and repaired the
64-bit language model's optimized slice-header operations. They supersede the
virtual-clock figures for these representative games. Game `376411458` matched
the stock player's scene transforms and native positions and velocities at all
580 common sampled replay ticks, and the final screenshots differed at zero
pixels. Game `211393717` also ended with zero different screenshot pixels.
Their measured replay rates were respectively 60.005 and 60.009 FPS. The state
trace and reports are under `/private/tmp/ispx-slices`; the read-only diagnostic
harness is `/private/tmp/ispx-physics-trace.cjs`. Terminal screenshot equality
for `211393717` alone does not establish full frame equivalence.

The same corrected configuration measured `30746682` at 44.094 FPS, compared
with the paired stock run's 38.926 FPS. It still failed the 55 FPS requirement
and did not match the stock terminal image. The go2wasm run admitted 168 board
redraw activities versus the stock run's 147. It allocated approximately
7.93 MB and 282,999 objects per measured frame and spent 6.76 milliseconds per
frame collecting garbage. The reports are
`/private/tmp/ispx-slices/30746682-replay.json` and
`/private/tmp/ispx-wallclock/30746682-ixgo-replay.json`. A copied-SDK allocation
sampler identified aggregate value copies in time, string, and Scratch list
paths as optimization candidates. The sampler changes execution cost and is
diagnostic evidence only.

A general aggregate lifetime optimization now follows direct pointer-helper
uses of value parameters and places proven confined, pointer-free snapshots in
the current nonsuspending frame. Escaping, returned, captured, and suspended
values retain their required lifetimes. The semantic regressions exercise
both language models and Host/Guest calls, including collection during a
consumer call and mutation of the original source. The focused regressions
and the full native `go test ./...` passed. Later conservative guards restrict
borrowing to allocation-free, nonblocking direct Go calls and reject typed
service imports whose fallback bodies may be replaced. Focused regressions
passed after these guards, including a reentrant Host clock service mutating
the original value while a consumer holds its snapshot.

Seven further replay measurements used a frozen intermediate compiler build,
before that final proof tightening. They share Host SHA-256
`77bf791f76d0b59361d0742923258d39ace681df4e71c99383f695e1c24cfe14`
(46,469,094 bytes). They are iteration evidence and do not establish acceptance
for the latest source or for the complete corpus.

| Favorite | Replay FPS | Allocations per frame | GC milliseconds per frame |
| --- | ---: | ---: | ---: |
| 30746682 | 43.790 | 278,097 | 5.514 |
| 766263554 | 18.542 | 697,880 | 13.810 |
| 512092081 | 32.007 | 330,634 | 7.390 |
| 464239537 | 41.287 | 268,643 | 5.725 |
| 527174167 | 56.498 | 107,982 | 2.977 |
| 376411458 | 60.014 | 3,839 | 0.199 |
| 211393717 | 60.003 | 4,241 | 0.248 |

All seven completed input replay. The last two terminal screenshots again
matched the stock screenshots exactly. The sand-and-water terminal image still
differed at 6,080 pixels and admitted 183 board activities, so its performance
comparison still does not represent equal simulation work. Exact artifact
hashes, input hashes, reports, screenshots, and an iteration comparison are
under `/private/tmp/ispx-escape`, including `provenance.json` and
`representative-summary.json`. Four of these seven replay rates remain below
55 FPS. Further allocation work must preserve the original scheduling budget.

The scratch directory `/private/tmp/go2wasm-original-spx-20261221` contains the dependency JSON, original and portable gid selections, probe programs, original-package host, direct guest results, protocol source references, browser logs, and image captures. `metadata.json` records the input versions and artifact hashes.

The main compiler probes run from the compiler repository with

```sh
GOCACHE=/private/tmp/go2wasm-task-gocache go run -tags go2wasm_wide /private/tmp/go2wasm-original-spx-20261221/probe.go
GOCACHE=/private/tmp/go2wasm-task-gocache go run -tags go2wasm_wide /private/tmp/go2wasm-original-spx-20261221/guests.go
GOCACHE=/private/tmp/go2wasm-task-gocache go test . -run '^TestHTTPClientTransportPolicy$' -count=1
```

All benchmark input directories and the benchmark checkout remain unchanged.
