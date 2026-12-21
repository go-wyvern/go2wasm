# Implementation plan for the original SPX host and guest architecture

This plan implements the goals in [AGENTS.md](../AGENTS.md) from the baseline documented in [the architecture review](spx-host-guest-review.md). It proposes implementation work. The milestones below are not yet complete.

## Starting point

The compiler now exposes constants and shared variables from one host package. Cross-package named types and shared package dependencies remain unsupported. The current bench game integration uses `go2wasm.local/scene` and replacement SPX and scratchcompat sources.

| Acceptance area | Verified baseline |
| --- | --- |
| Single-file runs | 946 / 946 |
| Compile only | 475 / 476 |
| Library examples | 610 / 610 |
| Library imports and init | 160 / 176 |
| Favorite corpus in the checkout | 54 games |

The archived game measurements belong to the previous integration. They provide a comparison baseline for the migration. The original-package path needs its own measurements.

## Sequence and parallel work

The main dependency sequence is baseline and feasibility work, a generic package ABI, cross-module execution semantics, original SPX integration, deterministic replay, and performance convergence. Standard-library coverage proceeds alongside that sequence. Measurements start with the first executable original-package build and guide optimization throughout the implementation.

### 1. Establish the baseline and resolve ABI design risks

Record the compiler, SPX, XGo, ixgo, browser, engine, game corpus, and replay revisions. The checkout currently uses SPX v4.0.4, while the target reference is the SPX dev branch. Select a concrete SPX commit for paired runs and record any behavior differences introduced by that version choice. Discover games from the corpus so its size can change.

Inventory the actual package graph and generic uses in the generated game sources. Attempt the smallest original SPX host build with original scratchcompat imports and record the real compiler failures. This establishes the required package surface before the manifest format is finalized.

Prototype two architectural issues early.

- Separate Go integer and uintptr widths, type layout sizes, address arithmetic, and actual allocation limits. `issue6036` is compile-only and accesses huge types through pointer parameters. Investigate representable layouts and checked address lowering before deciding whether a larger-address memory model is necessary. Also check the generated games against ixgo's integer semantics. Keep the original fixture in the acceptance corpus.
- Verify a metadata format that represents cross-package private named types, method ownership, aliases, embedded fields, recursive types, constants, variables, and generic declarations. Evaluate existing Go export data and an explicit type graph against the native and self-hosted compiler requirements. Source declaration strings currently cannot express the full required API.

Record the external ispx protocol from the reference runner. Include build and error returns, resource publication, start, stop, replay preparation and status, recording completion, repeated builds, and reloads after failure. Preserve its observable ordering and return behavior through the migration.

Verify replay determinism on the reference implementation itself. Original SPX coroutine yielding includes elapsed-time budgets and watchdog timing. Inventory the clocks and scheduling inputs controlled by replay, then repeat the same ixgo replay to determine whether it has stable engine-frame boundaries. Different execution speeds can affect those boundaries even with the same seed and timestep. Investigate any required replay support against the original scheduling policy, record reference changes explicitly, and retain the frame-by-frame acceptance target.

Align compilation measurements with the referenced ixgo build scope. Record XGo generation, reusable host preparation, Go-to-Wasm compilation, Wasm compilation and instantiation separately. Report cold and prepared operation, including any per-game setup required by the production path. Use identical generated Go bytes for the paired compiler measurements.

**Completion evidence** consists of a versioned baseline, a protocol checklist, the original-source failure inventory, and executable proofs for the chosen data model and metadata representation. These decisions precede finalizing the new internal ABI.

### 2. Implement generic sharing of multiple packages

Extend the host contract with a manifest keyed by original Go import path. Record the package identities, type metadata, exported callable symbols, shared variable storage, initialization ownership, and ABI requirements. Define the shared package roots and their dependency ownership explicitly. The manifest must distinguish declared types from executable symbols actually provided by the host.

Use package-qualified names for functions, methods, generated method wrappers, and variable accessors. Resolve each shared import to one `types.Package` in the guest frontend. The code generator imports shared code and storage, and the host performs shared package initialization once. Detect incompatible source overrides and unavailable host symbols with package-specific diagnostics.

Keep the host's public package contract independent of optional application components such as an embedded compiler. This allows a full host and a runtime-only host to provide the same game interface. Host build reachability must retain every symbol promised to future guests.

Define generic instantiation behavior before declaring the ABI complete. Reuse compatible instances already supplied by the host. Prototype how new guest-specific instances obtain generic bodies and private helper references while accessing host-owned package state. Account for that code in guest size measurements.

Use a versioned internal ABI when representations or calling conventions change. Rebuild the host and guest together for that ABI. Preserve the existing single-package API and its compatibility tests wherever their contract remains applicable. External ispx protocol compatibility is verified separately.

Implement the data-model changes established in stage 1 as part of this ABI work. If widths or layouts change, update frontend sizes, storage and field offsets, integer and pointer conversions, runtime helper signatures, and SDK and JavaScript boundaries consistently. Validate standalone modules, hosts, and guests. The feasibility experiment alone does not resolve `issue6036`.

**Completion evidence** uses ordinary Go examples with two packages exporting the same symbol names, cross-package public and private types, aliases, methods, interfaces, reflection, callbacks, and multiple guests. The shared-counter reproduction must change from 12 to 22. Shared package initialization and global storage must have one owner.

### 3. Verify scheduling, garbage collection, and lifecycle behavior

Exercise guest-to-host-to-guest calls, suspension and recovery through those calls, channel operations, timers, package initialization goroutines, lazy shared services, and shared allocations across collection and unload.

Resolve task lifetime ownership explicitly. The current scheduler can place a host-created task on the calling guest's queue. A shared service started through `sync.Once` could therefore lose its worker when that guest unloads while keeping its initialized state. Use minimal reproductions to establish the intended host, game session, and guest lifetime rules. Check both persistent shared services and callbacks that belong to an unloaded game.

Preserve consistent Go type identity, interface dispatch, function-table handles, panic propagation, and object reachability across modules. Define how live frames and retained callbacks interact with guest unload. Verify repeated start, stop, and replacement without leaked roots, stale work, or canceled shared services.

**Completion evidence** comes from generic runtime and linking regressions in native and browser Wasm engines. These tests exercise shared packages independently of SPX. The original SPX scheduler remains responsible for its own application-level coroutine and event behavior.

### 4. Connect original SPX and scratchcompat to the runner

Build `ispx.wasm` with the original package implementations and the generic host manifest. Compile the original XGo-generated `xgo_autogen.go` into `game.wasm` using those shared packages. Required compiler fixes should also apply to ordinary Go programs.

Replace the runner's scene state synchronization and replacement package generation with direct package calls. Keep resource loading, module loading, existing JavaScript protocol handling, and game lifecycle integration in the runner. Resolve the SPX source patches currently used for monitors and archive registration through supported Go functionality and the application's actual resource environment.

Cover both precompiled guests and the source-build path required by `ispx_build`. Include the browser compiler in ABI and metadata checks to exercise self-hosted compilation as well as native builds.

Start with a minimal original SPX project and a representative set covering random numbers and lists, events and waits, broadcasts, clones, monitors, collision sensing, audio, and restart. Compile all Favorite game sources early to expose package and generic coverage gaps. Expand actual gameplay checks as each feature works.

**Completion evidence** consists of original-package host and guest artifacts, successful protocol checks, and playable representative games. For projects using the corresponding symbols, module inspection must show guest imports of shared SPX and scratchcompat functions. Linked instances use one shared memory and function table. Unused imports can be eliminated normally.

### 5. Establish frame-by-frame replay equivalence

Use the same SPX revision, assets, generated Go, replay input, seed, and simulation timestep on both implementations. Preserve the original SPX random-source initialization and Scratch list random-source registration.

The current original SPX replay implementation uses per-coroutine random streams. Stream selection depends on coroutine IDs and their initial baseline. Compare coroutine creation and event order, stream identity, and random consumption as well as seeds. A matching seed alone does not establish matching game state.

Add diagnostic replay output that identifies the first divergent logical tick. Compare the relevant game state, sprites and clones, visible properties, event ordering, random-stream use, and rendered output. Keep diagnostic recording in the runner or bench. Use existing state capture where possible and add observability for fields that current probes omit.

Compare frames at the same simulation point, including time and rendering inputs, and preserve the observed engine-frame sequence. Investigate rendering differences against identical assets and engine configuration. Document the observed scope of equality. A completed replay and selected screenshots remain separate evidence from comparison of every frame.

Progress from the representative games to every Favorite game and retain replay traces that reproduce each repaired difference. Run the frame capture and state diagnostics separately from FPS measurement so readbacks and logging do not distort performance.

**Completion evidence** includes a per-game result for every discovered Favorite entry, complete input consumption, gameplay activity, and frame-by-frame state and image comparison. Every mismatch has an actionable first-divergence report until repaired.

### 6. Converge on guest size, compilation time, and runtime speed

Profile the original-package builds as soon as they run. Judge optimization results on builds that preserve replay equivalence. Apply reusable changes to package preparation, reachability, metadata, code generation, calling conventions, allocation, and collection.

| Goal | First investigation | Final per-game condition |
| --- | --- | --- |
| Guest size | Duplicate host package bodies, runtime helpers, initialization, type records, wrappers, and generic instances | Raw guest Wasm bytes at most 5 times raw generated Go bytes |
| Compilation time | Repeated parsing and type checking, SSA construction, generic specialization, lowering, metadata processing, and encoding | Go-to-Wasm time below the matching ixgo Go-to-interpreter interval |
| Runtime speed | SPX update time, guest execution, cross-module calls, scheduling, allocations, GC pauses, and rendering | FPS at least 55 and at least ixgo under matched conditions |

For size, report the shared host separately and keep the generated Go denominator unchanged. For compilation, make cached inputs and preparation costs visible and validate reuse after source or dependency changes. For runtime, set `maxfps` to 90 and preserve the replay timestep selected for the comparison. Record frame-time distributions and GC measurements alongside the required FPS result.

Use comparable browser, renderer, hardware, inputs, seeds, and measurement windows. The existing software-rendered archived run is one recorded environment. Repeated measurements help distinguish a code change from measurement noise. Retain each game's pass or failure so aggregate statistics cannot hide unmet thresholds.

The proposed FPS statistic follows the current bench convention, using the median of the average FPS from three complete replay trials for each implementation and game. Preserve each trial and its raw frame intervals, and report variability alongside that statistic. Judge both required FPS thresholds against this per-game statistic. Frame-time percentiles remain additional diagnostics. This statistical choice is a proposal because the requested target does not specify how repeated trials are aggregated.

**Completion evidence** is one paired report covering all games and all three performance conditions, tied to the same source and artifact revisions that passed replay validation.

### 7. Complete compatibility coverage and integration acceptance

Advance the four Go suites alongside the main sequence. Preserve the passing 946 single-file runs and 610 library examples. Finish the remaining compile-only case through the data-model investigation in stage 1 and its implementation in stage 2.

For the 16 unavailable library packages, identify missing portable upstream sources, dependencies, and runtime services. Integrate established library implementations and verify functional behavior. `weak` and `testing/synctest` need GC and scheduling semantics. Importable declarations alone do not provide their behavior. Keep the 176-package target visible throughout this work.

Add the resulting package, runtime, original SPX, and replay regressions to their appropriate repositories. Wire the acceptance report to expose each goal independently. Existing scripts can exit successfully while recording unsupported cases, so final acceptance checks the individual results and the unchanged corpus coverage.

Migrate the runner integration into SPX once the original-package integration is stable and the repository migration is scheduled. Standard-library and performance work can continue in parallel with that migration. Verify the integration in its destination repository. Remove superseded scene and replacement-package build paths as the original-package path takes over. Keep archived comparison data reproducible.

**Completion evidence** requires all four Go suites at 100%, every Favorite game playable and replay-equivalent, every guest within its size limit, every compilation below the ixgo reference interval, and every measured game meeting both FPS requirements.

## First implementation batch

The next concrete batch covers stage 1 and the smallest stage 2 prototype. Its deliverables are an original-SPX package and failure inventory, a data-model experiment for `issue6036`, a cross-package type-metadata prototype, and a two-package host and guest example that shares initialization and state. These results determine the ABI implementation details and provide the first measurable replacement for the current single-package limitation.
