---
---
# Where go2wasm could fit

[Overview](../README.md) · [Design](design.md) · [简体中文](zh-CN/use-cases.md)

<!-- guide-body -->

All four workflows have runnable examples. The [roadmap](roadmap.md) tracks the capabilities each one requires.

## 1. A calculation shared between a service and a web page

A charting library needs exactly the same numerical transformation in its browser preview and its server-side export. Its author maintains a Go function and publishes one standalone Wasm file.

- **Build** the file in CI. Export the calculation with explicit argument widths.
- **Run** the same bytes through a Wasm engine in each environment. Pass data through the function arguments and return the result.
- **Check** edge cases against the Go function on both targets. Include signed overflow, rounding and invalid input.

The module can now process a slice of records internally. In `examples/memory`, `Simulate(10)` updates eight records and returns `102256`. Use scalar parameters and results to exchange data across instances.

## 2. A browser playground or teaching tool

Open the [playground](https://go-wyvern.github.io/go2wasm/play/) and select Run. The example evaluates `SumSquares(10)` to `385`. Change the argument to reuse the current module. Edit the Go code to trigger a fresh build on the next run.

Try [Pipeline](https://go-wyvern.github.io/go2wasm/play/?example=channels) with `4`. A goroutine squares each number while the caller uses `select` to send work and collect results. Change `make(chan int32, 2)` to `make(chan int32)` and run again. Both versions return `30`. With no buffer, each send must meet a receiver before the worker can continue.

Try `2` and `0` in [Timeout](https://go-wyvern.github.io/go2wasm/play/?example=unwind) to compare a normal return with recovery. Swap the two `defer` statements and run with `0` again. The result changes from `5000` to `5` because the unit conversion now runs before the default is assigned.

Use [Walk](https://go-wyvern.github.io/go2wasm/play/?example=walk) to explore how the same generic counter works with different keys. Replace the arrows in both the path and the lookup keys with `R`, `L`, `U` and `D`, then change `[]rune` to `[]byte`. Both versions should give the same result. A rune represents one code point, while each arrow in this path takes three UTF-8 bytes.

Select Save Wasm, open the editor in a new window and load the file you saved. Running it needs only the execution Worker. You can also start with the [prebuilt example](https://go-wyvern.github.io/go2wasm/play/?example=wasm). Compilation and execution happen locally. The source stays in the browser.

The editor accepts multiple Go files from one package or a standalone module. A custom application can supply packages, hosts and events through the [browser SDK](architecture.md). Plan a separate isolation policy for third-party code.

The [sample mean example](https://go-wyvern.github.io/go2wasm/play/?example=stdlib) displays both printed text and a return value. Change an argument to reuse the module, then edit a measurement to trigger compilation. Check the [library inventory and limits](compatibility.md) before porting existing lessons.

## 3. Trusted plugins and rules in a Go application

Consider a form builder with a stable validation API and many small field rules. Rebuilding the application for each change makes rules difficult to distribute independently.

A host could expose selected validation operations. A rule author could import their Go declarations and compile a guest against the host contract. The application would verify the guest contract, instantiate it and call its validation entry point.

When a rule changes, publish only the new guest if the contract is unchanged. A change to type layouts, calling conventions or required capabilities can require rebuilding guests.

For rules supplied by unrelated tenants, prefer independent instances, explicit data exchange and execution limits. Shared writable memory makes the host and guest a single trust domain.

In `examples/link` the host owns a shared counter. Each guest tracks its own call count. Calling `Step(5)` on two new guests in turn returns `11` and `21`. Removing the first guest preserves the second guest’s count and the host total.

## 4. Scriptable games and interactive editors

[Play one of the 54 Favorite games](showcase.html). Select **Precompiled** to load the game’s `game.wasm` directly. Switch to **Compile live** to build the same game in a Web Worker and see how long XGo → Go and Go → Wasm take in your browser.

A game editor has stable rendering, input, audio and scheduling services. Designers frequently change the scripts that call them.

| User action | Proposed behavior |
|---|---|
| Run a source project | A language adapter produces Go files. Compile the guest, attach it to the host and start it. |
| Open a project containing a compatible prebuilt guest | Validate and run that module directly. Skip compiler initialization. |
| Change an image or sound | Refresh the resource through the application. Recompile only when a compilation input changes. |
| Stop a running script | Release subscriptions, suspended callbacks and references before unloading the guest. |

In `examples/events` the host defines `Stage.WaitNextFrame()` as a call to `event.Wait(1)`. The script pauses there. On the next frame the application calls `guest.Dispatch(ctx, 1, seconds)` and the method returns the elapsed seconds. Other IDs could represent input or timers. See the [architecture guide](architecture.md) for a runnable example.

The [SPX player](https://github.com/go-wyvern/go2wasm-bench/tree/main/games) preloads the game and its selected runtime. Both modes use the same measured SPX Host from the [pinned SPX checkout](https://github.com/go-wyvern/go2wasm-bench/blob/main/games/spx-revision). **Precompiled** loads it from `ispx-lite.wasm` and **Compile live** from `ispx.wasm`. The [player catalog](https://go-wyvern.github.io/go2wasm-bench/play/catalog.json) records the commit and module hashes. The Worker and player instantiate that module separately so compilation and SPX initialization can run in parallel. Only the guest shares the host’s memory and function table.

Switch games within the same mode to reuse the engine. In live mode the Worker also reuses packages prepared by `Engine.PrepareGuests`. The player caches shared binaries by version when browser storage is available. [Benchmark runs](https://go-wyvern.github.io/go2wasm-bench/games.html) use fresh Workers and measure compilation separately from startup.

## How to choose

Start with **standalone** if values cross the boundary through a small function API. Choose **host + guest** when many trusted scripts need stable shared services or object identity. A product can use both modes for different tasks.

If a workload requires arbitrary Go packages, cgo, a complete Go runtime or a specific system interface, check the relevant milestone before planning adoption.
