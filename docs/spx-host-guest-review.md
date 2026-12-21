# SPX host and guest architecture review

Reviewed on 2026-12-21 against compiler revision `2ddf298f1eafb31ce1a68c0e801a61879a63ea5a` and the working changes described below. The desired architecture and acceptance criteria are recorded in [AGENTS.md](../AGENTS.md).

The proposed sequence is documented in [the implementation plan](spx-implementation-plan.md).

## Generality and current architecture

The compiler and runtime Go sources contain no SPX, scratchcompat, or ixgo-specific branches. The memory allocator, collector, function table, interfaces, scheduler, and host contract are reusable facilities. The changes in this review extend these facilities through ordinary Go package semantics.

The checked-out benchmark integration still uses an SPX adaptation layer. Its native builder imports `games/adapter`, installs `adapter.HostSources()` as `go2wasm.local/scene`, and exposes that package through `CompileHostPackage`. Its guest frontend substitutes SPX and scratchcompat packages. The runner forwards input and scene state through methods such as `Configure`, `BeginFrame`, and `NextRound`, then dispatches guest events. Its dependency loader also modifies SPX source copies for monitors and archive registration.

Relevant files in the sibling bench repository are `games/native/main.go`, `games/native/deps.go`, `games/adapter/build.go`, `games/adapter/compat.go.txt`, `games/webcompiler/frontend.go`, and `games/runner/bridge.go`. These paths describe the checkout reviewed here. Removing application-specific code from the compiler does not establish that the benchmark uses the original SPX package graph.

The current linker exposes exactly one Go package to a guest. Other imported dependencies are compiled into that guest and have their own package initialization and global storage. This remains a structural gap for the requested original SPX and scratchcompat architecture.

## Implemented repairs

Exported host constants now appear in the saved declarations. Their exact values, named types, untyped kinds, rune behavior, and complex components survive guest type checking. Their values participate in the existing contract fingerprint.

Exported host variables now appear in the declarations and refer to the host's initialized storage. Guest code imports an address accessor for each referenced variable. Loads, stores, address-taking, slices, maps, channels, function values, and interface values use the existing shared memory and Go representations. Host accessors are emitted before function and indirect-call type indices are assigned. They preserve the public callback table order.

The global-variable regression tests cover two concurrent guests, initialization running once, guest allocations retained through host globals, collection after guest unloading, and an application that exposes an imported package containing only variables. Constants and globals are general package features and require no SPX-specific lowering.

`go:linkname runtime.memmove` now resolves to an ordinary Go implementation using the existing overlap-safe `copy` lowering. Regressions cover overlapping copies in both directions, zero-length nil pointers, function values, standalone and guest execution, and incompatible signatures. The actual Go 1.26 `fixedbugs/issue30061.go` fixture compiles successfully.

Existing contracts containing only functions and types retain their ABI. An independent check with a clean compiler snapshot verified old host with new guest and new host with old guest. Exported constants and variables newly included in a contract change its fingerprint, so affected hosts and guests need rebuilding together.

## Remaining package-linking gaps

A small reproduction imports `example.org/shared` into both modules. That package initializes `N` to 1 and exports `Bump` and `Read`. After the guest calls `shared.Bump`, the expression `host.Read()*10 + shared.Read()` produces 12. A shared package instance would produce 22. The new variable accessors repair access to the selected public host package. They do not make other dependencies shared.

An API such as `func Now() time.Time` is rejected because the declaration exporter requires named types to belong to the selected host package. SPX APIs refer to types from other packages, so this restriction prevents direct exposure of the original APIs. Generic host declarations also require a specialization design because the current contract supplies declarations without function bodies.

The next linker extension needs a manifest of shared packages keyed by original import path, declarations that preserve cross-package type identity, and package-qualified function, method, and variable symbols. Guest compilation must reuse every package in that manifest, including its initialized storage. Callback ordering must be deterministic across the complete manifest. The existing one-package contract provides the compatibility case.

Useful regression cases include identical symbol names in two host packages, a shared transitive initializer and counter, APIs returning another package's types, interface methods across those packages, one seeded random stream, and goroutines or channels used across module boundaries. Their lifetimes must remain correct when a guest unloads.

## Go compatibility measurements

The supported bench scripts were run against a clean compiler snapshot and again against the modified compiler. The original corpus and expected outputs were retained.

| Suite | Before | After |
| --- | --- | --- |
| Single-file runs | 946 / 946 | 946 / 946 |
| Compile only | 474 / 476 | 475 / 476 |
| Library examples | 610 / 610 | 610 / 610 |
| Library imports and init | 160 / 176 | 160 / 176 |

`fixedbugs/issue6036.go` remains unsupported. It contains array lengths above signed 32-bit `int` and structures extending beyond the current linear memory limit. go2wasm uses a 32-bit Go data model, while the upstream Go js/wasm fixture selection includes programs targeting Go's 64-bit `int`. Reaching 100% on the current corpus requires resolving that ABI and memory-model difference.

The 16 unavailable library packages have no bundled source directory. They are `crypto/ecdh`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/elliptic`, `crypto/fips140`, `crypto/hpke`, `crypto/mlkem`, `crypto/mlkem/mlkemtest`, `crypto/tls`, `net/http/cgi`, `net/http/fcgi`, `net/http/pprof`, `net/smtp`, `testing/cryptotest`, `testing/synctest`, and `weak`. They remain part of the 176-package target. The script's successful exit allows existing unsupported cases, so its exit status alone does not establish the requested 100% result.

The verification used the following commands from the bench repository, with `GOCACHE=/private/tmp/go2wasm-task-gocache` and `GO2WASM_GO_TEST=/private/tmp/go2wasm-math64.1K7IoZkA/go/test` selecting the existing Go 1.26 fixtures. Both complete surveys and both import audits exited successfully. The complete surveys took approximately 194 and 195 seconds. There were no new regressions, timeouts, traps, or output mismatches.

```sh
GO2WASM_REPORT_DIR=/private/tmp/go2wasm-baseline-2ddf298-20261221 sh scripts/test-go.sh ../go2wasm
GO2WASM_REPORT_DIR=/private/tmp/go2wasm-baseline-2ddf298-20261221 sh scripts/test-go.sh ../go2wasm audit
GO2WASM_REPORT_DIR=/private/tmp/go2wasm-after-host-api-20261221 sh scripts/test-go.sh ../go2wasm
GO2WASM_REPORT_DIR=/private/tmp/go2wasm-after-host-api-20261221 sh scripts/test-go.sh ../go2wasm audit
```

Each report directory contains suite CSV files and logs. The modified-run directory also contains compiler source hashes and a patch distinguishing the working changes from the base revision. No bench source files or archived reports were changed.

The repository's `CGO_ENABLED=0 go test ./...` suite passed under Go 1.27.1. The constants, globals, application-host globals, and memmove regressions also passed as Go js/wasm tests in Node.js. The Node wrapper required a reduced process environment to fit the Go js/wasm argument buffer. The new regressions exercise Wasm execution and do not establish browser gameplay or replay equivalence.

## Favorite game baseline

The following counts were recalculated from the existing `data/runner-games/2ddf298f1eafb31ce1a68c0e801a61879a63ea5a.json` archive. They describe the previous integration. They are not measurements of the modified compiler.

| Criterion | Games meeting it |
| --- | --- |
| Guest Wasm at most 5 times generated Go bytes | 14 / 54 |
| Prepared Go-to-Wasm compile time below ixgo | 21 / 54 |
| Total reported compile time below ixgo | 8 / 54 |
| Gameplay FPS at least 55 | 26 / 54 |
| Gameplay FPS at least ixgo | 37 / 54 |
| Both FPS conditions | 23 / 54 |

The archive records `maxFPS=90`, a 60 Hz replay timestep, Chrome `158.0.8127.88`, Linux, a headless software renderer, and three repetitions. The generated Wasm-to-Go ratios range from approximately 1.74 to 13.30. Prepared compilation time and the reported total compilation time have different setup scopes. Both need comparison with the upstream ixgo timing interval before asserting the compilation-time target.

Existing replay checks cover input consumption, tick continuity, activity, and selected screenshots. The bench documentation explicitly acknowledges random state differences between engines. It does not establish frame-by-frame equivalence or identical random consumption. These properties and the existing ispx loading, startup, input, rendering, stop, and reload protocol still require direct validation after the original package integration is available.
