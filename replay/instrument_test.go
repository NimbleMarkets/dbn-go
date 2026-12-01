// Copyright (c) 2026 Neomantra Corp

package dbn_replay_test

import (
	"math"
	"testing"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
	dbn_replay "github.com/NimbleMarkets/dbn-go/replay"
)

// stockDef is a definition as an equities venue sends it: a tick size, a
// currency, and nothing that applies only to derivatives.
func stockDef() *dbn.InstrumentDefMsgV3 {
	def := &dbn.InstrumentDefMsgV3{
		MinPriceIncrement: 10_000_000, UnitOfMeasureQty: dbn.UNDEF_PRICE, StrikePrice: dbn.UNDEF_PRICE,
		Expiration: dbn.UNDEF_TIMESTAMP, ContractMultiplier: math.MaxInt32, InstrumentClass: 'K',
	}
	def.Header.InstrumentID = 7290
	copy(def.RawSymbol[:], "NDAQ")
	copy(def.Currency[:], "USD")
	return def
}

func optionDef() *dbn.InstrumentDefMsgV3 {
	def := stockDef()
	def.Header.InstrumentID = 1234567
	def.InstrumentClass = 'P'
	def.StrikePrice = 92_500_000_000
	def.Expiration = uint64(time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC).UnixNano())
	def.UnitOfMeasureQty = 100_000_000_000
	copy(def.RawSymbol[:], "NDAQ  261218P00092500")
	copy(def.Underlying[:], "NDAQ")
	return def
}

func TestInstrumentFromAStockDefinition(t *testing.T) {
	got := dbn_replay.InstrumentFromDefinition(stockDef())
	want := dbn_replay.Instrument{RawSymbol: "NDAQ", InstrumentID: 7290, TickSize: "0.01", Currency: "USD"}
	if got.RawSymbol != want.RawSymbol || got.InstrumentID != want.InstrumentID || got.TickSize != want.TickSize ||
		got.Multiplier != "" || got.Currency != want.Currency || got.Option != nil {
		t.Errorf("got %+v", got)
	}
	if got.Display() != "NDAQ" {
		t.Errorf("Display() = %q", got.Display())
	}
}

func TestInstrumentFromAnOptionDefinition(t *testing.T) {
	got := dbn_replay.InstrumentFromDefinition(optionDef())
	if got.RawSymbol != "NDAQ  261218P00092500" || got.InstrumentID != 1234567 || got.Multiplier != "100" || got.Option == nil {
		t.Fatalf("got %+v", got)
	}
	want := dbn_replay.Option{
		Underlying: "NDAQ", Strike: "92.5", Side: dbn_replay.SidePut,
		Expiration: uint64(time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC).UnixNano()),
	}
	if *got.Option != want {
		t.Errorf("option %+v, want %+v", *got.Option, want)
	}
	// A plain form a person can read, without the symbol's padding.
	if got.Display() != "NDAQ 2026-12-18 92.5 put" {
		t.Errorf("Display() = %q", got.Display())
	}
}

func TestInstrumentDetailsThatADefinitionDoesNotGive(t *testing.T) {
	// Where a venue gives the contract size as a multiplier.
	def := stockDef()
	def.ContractMultiplier = 50
	if got := dbn_replay.InstrumentFromDefinition(def); got.Multiplier != "50" {
		t.Errorf("multiplier %q, want 50", got.Multiplier)
	}

	// Undefined, zero and negative values are not known, rather than zero.
	def = stockDef()
	def.MinPriceIncrement = dbn.UNDEF_PRICE
	def.ContractMultiplier = 0
	if got := dbn_replay.InstrumentFromDefinition(def); got.TickSize != "" || got.Multiplier != "" {
		t.Errorf("tick size %q and multiplier %q for a definition that gives neither", got.TickSize, got.Multiplier)
	}
	def.MinPriceIncrement = -5
	if got := dbn_replay.InstrumentFromDefinition(def); got.TickSize != "" {
		t.Errorf("tick size %q for a negative increment", got.TickSize)
	}

	// An option whose definition names no underlying takes the asset, and
	// failing that the start of its own symbol.
	def = optionDef()
	def.Underlying = [21]byte{}
	copy(def.Asset[:], "NDAQ1")
	if got := dbn_replay.InstrumentFromDefinition(def); got.Option.Underlying != "NDAQ1" {
		t.Errorf("underlying %q, want the asset", got.Option.Underlying)
	}
	def.Asset = [dbn.MetadataV3_AssetCStrLen]byte{}
	if got := dbn_replay.InstrumentFromDefinition(def); got.Option.Underlying != "NDAQ" {
		t.Errorf("underlying %q, want the start of the symbol", got.Option.Underlying)
	}

	// An option with no expiration or strike still displays.
	def = optionDef()
	def.Expiration, def.StrikePrice = dbn.UNDEF_TIMESTAMP, dbn.UNDEF_PRICE
	got := dbn_replay.InstrumentFromDefinition(def)
	if got.Option.Expiration != 0 || got.Option.Strike != "" || got.Display() != "NDAQ put" {
		t.Errorf("option %+v, Display() = %q", *got.Option, got.Display())
	}
}

func TestFixedPricesAreExactDecimals(t *testing.T) {
	for value, want := range map[int64]string{
		1:                     "0.000000001",
		10_000_000:            "0.01",
		92_500_000_000:        "92.5",
		100_000_000_000:       "100",
		123_456_789_012_345:   "123456.789012345",
		9_223_372_036_854_775: "9223372.036854775",
		0:                     "",
		-1:                    "",
		dbn.UNDEF_PRICE:       "",
	} {
		def := stockDef()
		def.MinPriceIncrement = value
		if got := dbn_replay.InstrumentFromDefinition(def).TickSize; got != want {
			t.Errorf("%d: tick size %q, want %q", value, got, want)
		}
	}
}
