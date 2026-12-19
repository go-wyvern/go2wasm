# go2wasm

A proposed pure Go compiler and SDK for building WebAssembly modules from Go source.

[Project website](https://go-wyvern.github.io/go2wasm/) · [中文站点](https://go-wyvern.github.io/go2wasm/zh-CN/)

**Design stage.** This repository currently contains the design and roadmap. The commands and APIs below describe the intended experience. There is no compiler release to install yet.

**中文** · 本项目处于设计阶段，计划用纯 Go 将 Go SSA 直接编译为 WebAssembly。可以先读[应用场景](docs/zh-CN/use-cases.md)、[技术设计](docs/zh-CN/design.md)、[架构设计](docs/zh-CN/architecture.md)和[开发路线](docs/zh-CN/roadmap.md)。

## What would you build with it?

- **An in-browser Go playground.** Compile a small program locally in a Web Worker, then run it in the browser.
- **A portable calculation module.** Build a function once and call the same Wasm file from a Go service and a web application.
- **A scriptable application.** Keep stable APIs and a runtime in a host module. Compile each trusted extension separately as a guest.

The same application could compile source during editing and load a saved `.wasm` file in production. The production path would need only an execution engine and any imports required by that module.

## Two ways to run

| | Standalone | Host + guest |
|---|---|---|
| You distribute | One Wasm module | A compatible host and guest |
| Runtime services | Included as needed | Provided by the host |
| A script changes | Rebuild the module | Rebuild the guest if the contract still matches |
| First example | An exported numeric function | A plugin calling a host API |

The first milestone targets small, import-free standalone modules. The proposed compiler goes directly from Go SSA to Wasm using Go libraries, without LLVM, a native linker, or a separate Wasm assembler.

## Explore the proposal

| Guide | English | 简体中文 |
|---|---|---|
| Choose a deployment model | [Use cases](docs/use-cases.md) | [应用场景](docs/zh-CN/use-cases.md) |
| Follow source through compilation and execution | [Design](docs/design.md) | [技术设计](docs/zh-CN/design.md) |
| Navigate packages and their responsibilities | [Architecture](docs/architecture.md) | [架构设计](docs/zh-CN/architecture.md) |
| See the scope and acceptance criteria | [Roadmap](docs/roadmap.md) | [开发路线](docs/zh-CN/roadmap.md) |

Feedback is especially useful if it includes a small Go program, the target environment, and the APIs the program needs from its host.
