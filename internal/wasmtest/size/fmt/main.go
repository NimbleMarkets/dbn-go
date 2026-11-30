// Copyright (c) 2026 Neomantra Corp

//go:build js && wasm

// A program that reads bytes and prints, with no DBN: the second baseline for
// tests/wasm_size.sh. Most programs already carry what this one links.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
)

func main() {
	n, err := io.Copy(io.Discard, bytes.NewReader([]byte(os.Getenv("INPUT"))))
	fmt.Println(n, err)
}
