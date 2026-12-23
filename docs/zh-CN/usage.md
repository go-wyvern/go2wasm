---
---
# 使用 go2wasm

<!-- guide-body -->

本节从一个加法函数开始，演示如何在命令行、Go 程序和浏览器里调用 Wasm 导出函数。命令使用 Go 1.26 或更高版本和 POSIX shell。

## 运行第一个模块 {#quickstart}

安装命令行工具，创建一个工作目录。已设置 `GOBIN` 时，使用该目录作为可执行文件路径。

```sh
go install github.com/go-wyvern/go2wasm/cmd/go2wasm@main
export PATH="$(go env GOPATH)/bin:$PATH"
mkdir -p wasm-demo
cd wasm-demo
cat > add.go <<'GO'
package calc
func Add(a, b int32) int32 { return a + b }
GO
go2wasm run -func Add add.go 2 3  # 5
```

`run` 先编译文件，再实例化模块并调用 `Add`。默认入口是 `main`，这个 `calc` 包没有定义它，因此要用 `-func` 指定导出函数。

## 命令行编译与复用 {#cli}

```sh
go2wasm build -o add.wasm add.go
go2wasm run -func Add add.wasm 2 3  # 5
go2wasm run -func Add add.wasm 4 3  # 7
```

后两次命令使用同一份 Wasm 字节，每次创建新实例。只改参数无需重新编译。整数参数放在文件名之后，命令行按无符号整数输出结果的原始位。需要跨调用保留 Host 状态时，用 SDK 管理它的生命周期。

在仓库根目录可以直接运行独立模块和使用 goroutine 的管道示例。后面的 [Host 与 Guest 教程](host-guest.html#link) 也使用这份源码。

```sh
git clone https://github.com/go-wyvern/go2wasm.git
cd go2wasm
CGO_ENABLED=0 go build -o go2wasm ./cmd/go2wasm
./go2wasm build -o calc.wasm ./examples/standalone
./go2wasm run -func Fib calc.wasm 10            # 55
./go2wasm run -func Pipeline ./examples/channels 4  # 30
```

输入目录时，编译器按 `js/wasm` 目标选择文件并关闭 cgo。用 `-tags` 指定构建标签。默认离线解析导入。构建独立模块或 Host 时，`-mod=readonly` 通过 `go list` 解析，可能下载依赖。已有 vendor 目录可指定 `-mod=vendor`。

## 在 Go 应用中嵌入编译器 {#sdk}

在新目录中初始化模块并引入 SDK。把下面的 Go 程序保存为 `main.go`，再执行 `go run .`。程序写入 `add.wasm`，并依次输出 `5` 和 `7`。

```sh
go mod init example.org/embed
go get github.com/go-wyvern/go2wasm@main
```

```go
package main

import (
    "context"
    "fmt"
    "os"

    "github.com/go-wyvern/go2wasm"
)

func main() {
    e := go2wasm.New()
    src := "package calc\nfunc Add(a,b int32) int32 { return a+b }"
    wasm, err := e.Compile("add.go", []byte(src))
    if err != nil { panic(err) }
    if err := os.WriteFile("add.wasm", wasm, 0644); err != nil { panic(err) }

    for _, a := range []uint64{2, 4} {
        values, err := e.Call(context.Background(), wasm, "Add", a, 3)
        if err != nil { panic(err) }
        fmt.Println(values[0]) // 5, 7
    }
}
```

`Compile` 返回 `[]byte`。下次启动时，用 `os.ReadFile("add.wasm")` 读出字节交给 `Call`，即可跳过编译。入口为 `main` 的程序可以使用 `Run`。要查看程序内部打印的内容，设置 `e.Output = os.Stdout`。

一个包有多个文件时，使用 `e.CompileFiles(files)`，键为文件名，值为 Go 源码字节。调用者负责按构建条件选择文件。额外依赖通过 `e.Packages` 提供，外层键是导入路径，内层键是文件名。需要保留依赖包状态时，可参考[共享包](host-guest.html#packages)。

## 在浏览器 Worker 中运行 {#browser}

打开[在线编辑器](https://go-wyvern.github.io/go2wasm/play/?lang=zh)，在该页面的开发者控制台执行下面的 JavaScript。模块地址相对于编辑器页面解析。

```js
const { run } = await import('./go2wasm.js')
const files = {
  'add.go': 'package calc; func Add(a,b int32) int32 { return a+b }'
}
const first = await run({ files, entry: 'Add', args: [2, 3] })
console.log(first.result) // 5
const wasm = first.wasm
first.stop()

const second = await run({ wasm, entry: 'Add', args: [4, 3] })
console.log(second.result) // 7
second.stop()
```

第一次调用在编译 Worker 中生成模块，再交给独立的执行 Worker。第二次调用直接接收保存的字节，省去编译。会话结束后调用 `stop()` 释放资源。

需要本地运行编辑器时，在仓库根目录执行以下命令，然后访问 [localhost:8080](http://localhost:8080/)。

```sh
sh web/build.sh
python3 -m http.server 8080 --bind 127.0.0.1 --directory web/dist
```
