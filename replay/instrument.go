// Copyright (c) 2026 Neomantra Corp

package dbn_replay

import (
	"math"
	"strconv"
	"strings"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// The two sides of an option.
const (
	SideCall = "call"
	SidePut  = "put"
)

// Instrument is what a definition record says about an instrument.
type Instrument struct {
	// RawSymbol is the publisher's symbol, and InstrumentID the ID of the
	// record that defined it.
	RawSymbol    string
	InstrumentID uint32
	// TickSize is the smallest price increment, and Multiplier the size of
	// one contract. Both are exact decimal strings, empty when not known.
	TickSize, Multiplier string
	// Currency is the currency prices are in, such as USD.
	Currency string
	// Option is set for an option contract and nil otherwise.
	Option *Option
}

// Option describes an option contract.
type Option struct {
	Underlying string // the underlying's symbol
	Expiration uint64 // the last time it can trade, in UNIX nanoseconds, or 0 when not known
	Strike     string // the strike price, an exact decimal string, empty when not known
	Side       string // SideCall or SidePut
}

// InstrumentFromDefinition returns what a definition record says about an
// instrument: its raw symbol and ID, its tick size, multiplier and currency,
// and for an option its underlying, expiration, strike and side.
//
// Prices are written as exact decimal strings. One the definition leaves
// undefined, or gives as zero or less, is an empty string: not known, rather
// than zero.
func InstrumentFromDefinition(def *dbn.InstrumentDefMsgV3) Instrument {
	in := Instrument{
		RawSymbol:    cstr(def.RawSymbol[:]),
		InstrumentID: def.Header.InstrumentID,
		TickSize:     FormatFixed(def.MinPriceIncrement),
		Currency:     cstr(def.Currency[:]),
		// The size of one contract: unit_of_measure_qty where the venue gives
		// it, otherwise contract_multiplier.
		Multiplier: FormatFixed(def.UnitOfMeasureQty),
	}
	if in.Multiplier == "" && def.ContractMultiplier > 0 && def.ContractMultiplier != math.MaxInt32 {
		in.Multiplier = strconv.Itoa(int(def.ContractMultiplier))
	}

	var side string
	switch dbn.InstrumentClass(def.InstrumentClass) {
	case dbn.InstrumentClass_Call:
		side = SideCall
	case dbn.InstrumentClass_Put:
		side = SidePut
	default:
		return in
	}
	option := &Option{Side: side, Strike: FormatFixed(def.StrikePrice)}
	if def.Expiration != dbn.UNDEF_TIMESTAMP {
		option.Expiration = def.Expiration
	}
	// The underlying's symbol, or failing that the asset, or the start of the
	// option's own symbol.
	option.Underlying = cstr(def.Underlying[:])
	if option.Underlying == "" {
		option.Underlying = cstr(def.Asset[:])
	}
	if option.Underlying == "" {
		option.Underlying, _, _ = strings.Cut(in.RawSymbol, " ")
	}
	in.Option = option
	return in
}

// Display returns a plain name for the instrument, for a person to read. It is
// the raw symbol, and for an option the underlying, the expiration date in
// UTC, the strike, and "call" or "put": "NDAQ 2026-12-18 92.5 put". A part
// that is not known is left out.
func (in *Instrument) Display() string {
	if in.Option == nil {
		return in.RawSymbol
	}
	parts := []string{in.Option.Underlying}
	if in.Option.Expiration != 0 && in.Option.Expiration <= math.MaxInt64 {
		parts = append(parts, time.Unix(0, int64(in.Option.Expiration)).UTC().Format(time.DateOnly))
	}
	if in.Option.Strike != "" {
		parts = append(parts, in.Option.Strike)
	}
	return strings.Join(append(parts, in.Option.Side), " ")
}

// cstr returns the text of a null-padded field.
func cstr(field []byte) string {
	for i, c := range field {
		if c == 0 {
			field = field[:i]
			break
		}
	}
	return strings.TrimSpace(string(field))
}

// FormatFixed writes a DBN fixed-point price, in units of 1e-9, as an exact
// decimal string with no trailing zeros: 92500000000 is "92.5". It returns ""
// for one that is undefined or not positive.
func FormatFixed(v int64) string {
	if v <= 0 || v == dbn.UNDEF_PRICE {
		return ""
	}
	whole, frac := v/1_000_000_000, v%1_000_000_000
	out := strconv.FormatInt(whole, 10)
	if frac == 0 {
		return out
	}
	digits := strconv.FormatInt(frac, 10)
	return out + "." + strings.TrimRight(strings.Repeat("0", 9-len(digits))+digits, "0")
}
