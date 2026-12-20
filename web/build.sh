#!/bin/sh
# Produce a self-contained static directory, with glue matching this Go SDK.
set -eu
cd "$(dirname "$0")/.."
out=web/dist
mkdir -p "$out"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export CGO_ENABLED=0
go run ./cmd/go2wasm build -o "$out/calc.wasm" ./examples/standalone
case "${1-}" in
    --self-host)
        # Resolve the module graph once. The direct compiler can then read
        # the vendored Go packages as a private source tree.
        go mod vendor -o "$tmp/src"
        go build -o "$tmp/go2wasm" ./cmd/go2wasm
        GOPATH="$tmp" "$tmp/go2wasm" build -o "$tmp/compiler.wasm" ./web/compiler
        ;;
    "")
        GOOS=js GOARCH=wasm go build -buildvcs=false -trimpath -ldflags='-s -w' -o "$tmp/compiler.wasm" ./web/compiler
        ;;
    *) echo 'usage: web/build.sh [--self-host]' >&2; exit 2 ;;
esac
gzip -9n -c "$tmp/compiler.wasm" > "$out/compiler.wasm.gz"
goroot=$(go env GOROOT)
# Downloaded Go toolchains can mark wasm_exec.js read-only. Allow rebuilds.
install -m 644 "$goroot/lib/wasm/wasm_exec.js" "$out/wasm_exec.js"
cp examples/language/main.go "$out/walk.go.txt"
cp examples/unwind/main.go "$out/unwind.go.txt"
cp examples/stdlib/main.go "$out/stdlib.go.txt"
cp examples/channels/main.go "$out/channels.go.txt"
cp web/index.html web/play.css web/play.js docs/assets/mark.svg "$out/"
cp web/go2wasm.js web/compiler.worker.js web/runtime.worker.js web/javascript.js "$out/"
# Include the notices with the downloadable compiler and Go runtime.
{
    echo "Go"
    cat "$goroot/LICENSE"
    printf '\nGo 1.26.0 portable library and math sources\n'
    cat internal/stdlib/LICENSE.go.txt internal/stdlib/LICENSE.math.txt
    for name in golang.org/x/mod golang.org/x/tools github.com/tetratelabs/wazero; do
        dir=$(go list -m -f '{{.Dir}}' "$name")
        printf '\n%s\n' "$name"
        cat "$dir/LICENSE"
        if [ -f "$dir/NOTICE" ]; then cat "$dir/NOTICE"; fi
    done
} > "$out/NOTICE.txt"
chmod 644 "$out/calc.wasm"
wc -c "$tmp/compiler.wasm" "$out/compiler.wasm.gz"
