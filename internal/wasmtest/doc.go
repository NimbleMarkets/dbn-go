// Copyright (c) 2026 Neomantra Corp

// Package wasmtest holds the tests that also run under WebAssembly.
//
// The root package's tests use Ginkgo, which does not compile for js/wasm,
// so the tests here use only the standard testing package. They run natively
// with the rest of the suite, and under Node with:
//
//	GOOS=js GOARCH=wasm go test -exec "$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./internal/wasmtest
package wasmtest
