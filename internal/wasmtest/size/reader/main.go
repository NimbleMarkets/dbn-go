// Copyright (c) 2026 Neomantra Corp

//go:build js && wasm

// A program that reads DBN the way a browser page would: zstd or plain bytes
// from memory, scanned and decoded into the common record types, with symbols
// resolved. tests/wasm_size.sh compares its size with the baselines.
package main

import (
	"bytes"
	"fmt"
	"os"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// counter is a Visitor that counts records by kind.
type counter struct {
	dbn.NullVisitor
	trades, quotes, books, orders, bars, defs int
}

func (c *counter) OnMbp0(*dbn.Mbp0Msg) error                      { c.trades++; return nil }
func (c *counter) OnMbp1(*dbn.Mbp1Msg) error                      { c.quotes++; return nil }
func (c *counter) OnMbp10(*dbn.Mbp10Msg) error                    { c.books++; return nil }
func (c *counter) OnMbo(*dbn.MboMsg) error                        { c.orders++; return nil }
func (c *counter) OnOhlcv(*dbn.OhlcvMsg) error                    { c.bars++; return nil }
func (c *counter) OnInstrumentDefMsg(*dbn.InstrumentDefMsg) error { c.defs++; return nil }

func main() {
	reader := dbn.MakeCompressedReaderFrom(bytes.NewReader([]byte(os.Getenv("INPUT"))))
	defer reader.Close()
	scanner := dbn.NewDbnScanner(reader)
	meta, err := scanner.Metadata()
	if err != nil {
		fmt.Println(err)
		return
	}
	symbols := dbn.NewTsSymbolMap()
	if err := symbols.FillFromMetadata(meta); err != nil {
		fmt.Println(err)
	}
	counts := &counter{}
	for scanner.Next() {
		if err := scanner.Visit(counts); err != nil {
			fmt.Println(err)
		}
	}
	fmt.Println(*counts, symbols.Len(), scanner.Error())
}
