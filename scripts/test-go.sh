#!/bin/sh
# Run Go's upstream fixtures with go2wasm. No upstream files go in this repo.
set -eu
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=go1.26.0 CGO_ENABLED=0
# The go command's downloaded toolchain can omit the top-level test directory.
# Use an explicit local copy if supplied, otherwise verify the release first.
if [ -z "${GO2WASM_GO_TEST:-}" ]; then
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    archive=$tmp/go1.26.0.src.tar.gz
    curl -fsSL --retry 3 https://go.dev/dl/go1.26.0.src.tar.gz -o "$archive"
    digest=c9132a8a1f6bd2aa4aad1d74b8231d95274950483a4950657ee6c56e6e817790
    if command -v sha256sum >/dev/null 2>&1; then
        printf '%s  %s\n' "$digest" "$archive" | sha256sum -c -
    else
        printf '%s  %s\n' "$digest" "$archive" | shasum -a 256 -c -
    fi
    tar -xzf "$archive" -C "$tmp" go/VERSION go/test
    export GO2WASM_GO_TEST="$tmp/go/test"
fi

export GO2WASM_EXAMPLES=1
go test -count=1 -v -timeout=30m -run '^TestUpstream(Run|Examples)$' .
