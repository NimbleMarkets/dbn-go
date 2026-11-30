#!/usr/bin/env bash
# Copyright (c) 2026 Neomantra Corp
#
# Reports what reading DBN adds to a Go WebAssembly binary.
#
# It builds three programs for js/wasm and prints their sizes, raw and gzipped:
#   empty   the smallest Go program
#   fmt     a program that reads bytes and prints, with no DBN
#   reader  a program that reads zstd or plain DBN from memory and decodes it
# and then the difference the reader makes over each baseline.
#
# Usage: tests/wasm_size.sh [extra go build flags, such as -ldflags="-s -w"]

set -euo pipefail
cd "$(dirname "$0")/.."

out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT

raw() { wc -c < "$1" | tr -d ' '; }
zipped() { gzip -9 -c "$1" | wc -c | tr -d ' '; }

for name in empty fmt reader; do
    GOOS=js GOARCH=wasm go build -trimpath "$@" -o "$out/$name.wasm" "./internal/wasmtest/size/$name"
done

printf '%-28s %12s %12s\n' "js/wasm binary" "raw bytes" "gzip -9"
for name in empty fmt reader; do
    printf '%-28s %12d %12d\n' "$name" "$(raw "$out/$name.wasm")" "$(zipped "$out/$name.wasm")"
done
for base in empty fmt; do
    printf '%-28s %12d %12d\n' "reader adds over $base" \
        "$(( $(raw "$out/reader.wasm") - $(raw "$out/$base.wasm") ))" \
        "$(( $(zipped "$out/reader.wasm") - $(zipped "$out/$base.wasm") ))"
done
