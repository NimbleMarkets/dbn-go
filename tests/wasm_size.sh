#!/usr/bin/env bash
# Copyright (c) 2026 Neomantra Corp
#
# Reports what reading DBN adds to a WebAssembly binary.
#
# It builds three programs for the browser and prints their sizes, raw and
# gzipped:
#   empty   the smallest Go program
#   fmt     a program that reads bytes and prints, with no DBN
#   reader  a program that reads zstd or plain DBN from memory and decodes it
# and then the difference the reader makes over each baseline.
#
# It builds them with the Go compiler, and with TinyGo as well when tinygo is
# on PATH.
#
# Usage: tests/wasm_size.sh [extra go build flags, such as -ldflags="-s -w"]

set -euo pipefail
cd "$(dirname "$0")/.."

out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT

raw() { wc -c < "$1" | tr -d ' '; }
zipped() { gzip -9 -c "$1" | wc -c | tr -d ' '; }

# report TITLE PREFIX prints the sizes of the three binaries named PREFIX-*.wasm.
report() {
    printf '%-35s %12s %12s\n' "$1" "raw bytes" "gzip -9"
    for name in empty fmt reader; do
        printf '%-35s %12d %12d\n' "$name" "$(raw "$out/$2-$name.wasm")" "$(zipped "$out/$2-$name.wasm")"
    done
    for base in empty fmt; do
        printf '%-35s %12d %12d\n' "reader adds over $base" \
            "$(( $(raw "$out/$2-reader.wasm") - $(raw "$out/$2-$base.wasm") ))" \
            "$(( $(zipped "$out/$2-reader.wasm") - $(zipped "$out/$2-$base.wasm") ))"
    done
}

for name in empty fmt reader; do
    GOOS=js GOARCH=wasm go build -trimpath "$@" -o "$out/go-$name.wasm" "./internal/wasmtest/size/$name"
done
report "Go, js/wasm" go

if command -v tinygo > /dev/null; then
    for name in empty fmt reader; do
        tinygo build -target wasm -gc=boehm -opt=2 -no-debug -o "$out/tinygo-$name.wasm" "./internal/wasmtest/size/$name"
    done
    echo
    report "TinyGo, -gc=boehm -opt=2 -no-debug" tinygo
fi
