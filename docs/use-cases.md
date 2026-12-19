---
---
# Where go2wasm could fit

[Overview](../README.md) · [Design](design.md) · [简体中文](zh-CN/use-cases.md)

<!-- guide-body -->

Workflows 1, 3 and 4 have runnable examples. The [roadmap](roadmap.md) tracks the capabilities each one requires.

## 1. A calculation shared between a service and a web page

A charting library needs exactly the same numerical transformation in its browser preview and its server-side export. Its author maintains a Go function and publishes one standalone Wasm file.

- **Build** the file in CI. Export the calculation with explicit argument widths.
- **Run** the same bytes through a Wasm engine in each environment. Pass data through the function arguments and return the result.
- **Check** edge cases against the Go function on both targets. Include signed overflow, rounding and invalid input.

The module can now process a slice of records internally. In `examples/memory`, `Simulate(10)` updates eight records and returns `102256`. Use scalar parameters and results to exchange data across instances.

## 2. A browser playground or teaching tool

A student edits Go code and clicks Run. The editor sends the selected Go files to a Worker, which compiles a standalone module and returns its bytes. The editor can discard the compiler and execute the module in a separate, interruptible environment.

A saved example can ship with its precompiled module. Opening that example should avoid downloading the compiler until the student edits the source.

- A first exercise might call `SumSquares(10)` and display `385`.
- A richer exercise needs explicit facilities for input, output, time limits and cancellation.
- Unknown code needs an isolation policy. A Worker that holds the application’s credentials or sensitive APIs is not a safe place to run arbitrary submissions.

This scenario tests both in-browser compilation and the cost of starting a saved module.

## 3. Trusted plugins and rules in a Go application

Consider a form builder with a stable validation API and many small field rules. Rebuilding the application for each change makes rules difficult to distribute independently.

A host could expose selected validation operations. A rule author could import their Go declarations and compile a guest against the host contract. The application would verify the guest contract, instantiate it and call its validation entry point.

When a rule changes, publish only the new guest if the contract is unchanged. A change to type layouts, calling conventions or required capabilities can require rebuilding guests.

For rules supplied by unrelated tenants, prefer independent instances, explicit data exchange and execution limits. Shared writable memory makes the host and guest a single trust domain.

In `examples/link` the host owns a shared counter. Each guest tracks its own call count. Calling `Step(5)` on two new guests in turn returns `11` and `21`. Removing the first guest preserves the second guest’s count and the host total.

## 4. Scriptable games and interactive editors

A game editor has stable rendering, input, audio and scheduling services. Designers frequently change the scripts that call them.

| User action | Proposed behavior |
|---|---|
| Run a source project | A language adapter produces Go files. Compile the guest, attach it to the host and start it. |
| Open a project containing a compatible prebuilt guest | Validate and run that module directly. Skip compiler initialization. |
| Change an image or sound | Refresh the resource through the application. Recompile only when a compilation input changes. |
| Stop a running script | Release subscriptions, suspended callbacks and references before unloading the guest. |

In `examples/events` the host defines `Stage.WaitNextFrame()` as a call to `event.Wait(1)`. The script pauses there. On the next frame the application calls `guest.Dispatch(ctx, 1, seconds)` and the method returns the elapsed seconds. Other IDs could represent input or timers. See the [architecture guide](architecture.md) for a runnable example.

An SPX integration could use `ispx.wasm` as the host and `game.wasm` as the guest. XGo conversion, project archives, assets and frame monitoring belong in the adapter or editor. Existing host binaries need a compatibility check before they can participate.

## How to choose

Start with **standalone** if values cross the boundary through a small function API. Choose **host + guest** when many trusted scripts need stable shared services or object identity. A product can use both modes for different tasks.

If a workload requires arbitrary Go packages, cgo, a complete Go runtime or a specific system interface, check the relevant milestone before planning adoption.
