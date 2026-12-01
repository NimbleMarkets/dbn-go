#!/bin/bash
# Builds the dbn-go-chart web page into OUT_DIR: the page, the command built
# as WebAssembly, Go's loader for it, and the flint compiler the page runs.
# The directory can then be served by any static file server.

set -euo pipefail

if [ $# -ne 1 ]; then
    echo "usage: $0 OUT_DIR" >&2
    exit 2
fi
WEB_DIR="$(cd "$(dirname "$0")" && pwd)"
MODULE_DIR="$(dirname "${WEB_DIR}")"
mkdir -p "$1"
OUT_DIR="$(cd "$1" && pwd)"

GOOS=js GOARCH=wasm go -C "${MODULE_DIR}" build -trimpath -ldflags='-s -w' -o "${OUT_DIR}/chart.wasm" .
# The loader must be the one from the toolchain that built the module.
cp "$(go -C "${MODULE_DIR}" env GOROOT)/lib/wasm/wasm_exec.js" "${OUT_DIR}/wasm_exec.js"
go -C "${MODULE_DIR}" tool ntshim-assets "${OUT_DIR}" --shim=flintchart
cp "${WEB_DIR}/index.html" "${OUT_DIR}/index.html"
