// Copyright (c) 2026 Neomantra Corp

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

///////////////////////////////////////////////////////////////////////////////

// A sample is a small DBN stream of made-up prices, for trying the web page
// without a file. The prices are a seeded random walk: the same every time,
// and no market's.
type sampleFile struct {
	ID    string // names the sample to openSample
	Label string // what the page calls it
	Name  string // the file name it is shown under
	build func() ([]byte, error)
}

var sampleFiles = []sampleFile{
	{"bars", "one-minute bars", "sample.ohlcv-1m.dbn", sampleBars},
	{"quotes", "quotes", "sample.mbp-1.dbn", sampleQuotes},
}

const (
	sampleSymbol     = "DEMO"
	sampleInstrument = 1
	sampleDataset    = "DEMO.DATA"
)

// sampleOpen is 09:30 New York time on a winter day, in UTC.
var sampleOpen = time.Date(2026, 1, 5, 14, 30, 0, 0, time.UTC)

// sampleDay is the day of t as symbol mappings give it, such as 20260105.
func sampleDay(t time.Time) uint32 {
	return uint32(t.Year()*10000 + int(t.Month())*100 + t.Day())
}

// sampleStream starts a DBN version 3 stream of the symbols given, which are
// instruments 1, 2 and so on.
func sampleStream(schema dbn.Schema, start, end time.Time, symbols ...string) (*bytes.Buffer, error) {
	var mappings []dbn.SymbolMapping
	for i, symbol := range symbols {
		mappings = append(mappings, dbn.SymbolMapping{
			RawSymbol: symbol,
			Intervals: []dbn.MappingInterval{{
				StartDate: sampleDay(start),
				EndDate:   sampleDay(start.AddDate(0, 0, 1)),
				Symbol:    fmt.Sprint(i + 1),
			}},
		})
	}
	return sampleStreamMapped(schema, start, end, mappings)
}

// sampleStreamMapped starts a DBN version 3 stream whose symbols go by the
// instrument IDs the mappings give them, day by day.
func sampleStreamMapped(schema dbn.Schema, start, end time.Time, mappings []dbn.SymbolMapping) (*bytes.Buffer, error) {
	symbols := make([]string, len(mappings))
	for i, mapping := range mappings {
		symbols[i] = mapping.RawSymbol
	}
	metadata := dbn.Metadata{
		VersionNum:    dbn.HeaderVersion3,
		Schema:        schema,
		Start:         uint64(start.UnixNano()),
		End:           uint64(end.UnixNano()),
		StypeIn:       dbn.SType_RawSymbol,
		StypeOut:      dbn.SType_InstrumentId,
		SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
		Dataset:       sampleDataset,
		Symbols:       symbols,
		Mappings:      mappings,
	}
	var buf bytes.Buffer
	if err := metadata.Write(&buf); err != nil {
		return nil, err
	}
	return &buf, nil
}

// sampleHeader writes a record header.
func sampleHeader(rec []byte, rtype dbn.RType, instrument uint32, tsEvent time.Time) {
	rec[0] = uint8(len(rec) / 4)
	rec[1] = uint8(rtype)
	binary.LittleEndian.PutUint16(rec[2:], 1) // publisher
	binary.LittleEndian.PutUint32(rec[4:], instrument)
	binary.LittleEndian.PutUint64(rec[8:], uint64(tsEvent.UnixNano()))
}

// appendSampleBar writes a one-minute OHLCV bar.
func appendSampleBar(buf *bytes.Buffer, instrument uint32, ts time.Time, open, high, low, close, volume float64) {
	var rec [dbn.OhlcvMsg_Size]byte
	sampleHeader(rec[:], dbn.RType_Ohlcv1M, instrument, ts)
	binary.LittleEndian.PutUint64(rec[16:], samplePrice(open))
	binary.LittleEndian.PutUint64(rec[24:], samplePrice(high))
	binary.LittleEndian.PutUint64(rec[32:], samplePrice(low))
	binary.LittleEndian.PutUint64(rec[40:], samplePrice(close))
	binary.LittleEndian.PutUint64(rec[48:], uint64(volume))
	buf.Write(rec[:])
}

// samplePrice rounds a price to a cent, in DBN's fixed-point units.
func samplePrice(px float64) uint64 {
	return uint64(math.Round(px*100)) * 10_000_000 // a cent is 1e7 of DBN's 1e-9 units
}

// sampleBars is a trading day of one-minute OHLCV bars.
func sampleBars() ([]byte, error) {
	const bars = 390
	buf, err := sampleStream(dbn.Schema_Ohlcv1M, sampleOpen, sampleOpen.Add(bars*time.Minute), sampleSymbol)
	if err != nil {
		return nil, err
	}
	rng := rand.New(rand.NewPCG(1, 2))
	px := 100.0
	for i := range bars {
		open := px
		high, low := open, open
		for range 12 {
			px += rng.NormFloat64() * 0.04
			high, low = max(high, px), min(low, px)
		}
		// Volume is heaviest at the open and the close.
		session := float64(i) / (bars - 1)
		volume := 2000 + 9000*math.Pow(2*session-1, 2) + 1500*rng.Float64()

		appendSampleBar(buf, sampleInstrument, sampleOpen.Add(time.Duration(i)*time.Minute), open, high, low, px, volume)
	}
	return buf.Bytes(), nil
}

// sampleQuotes is ten minutes of top-of-book quotes, a few each second.
func sampleQuotes() ([]byte, error) {
	const quotes = 3000
	const step = 200 * time.Millisecond
	buf, err := sampleStream(dbn.Schema_Mbp1, sampleOpen, sampleOpen.Add(quotes*step), sampleSymbol)
	if err != nil {
		return nil, err
	}
	rng := rand.New(rand.NewPCG(3, 4))
	mid := 100.0
	for i := range quotes {
		mid += rng.NormFloat64() * 0.01
		half := 0.01 * float64(1+rng.IntN(3))
		bid, ask := mid-half, mid+half
		ts := sampleOpen.Add(time.Duration(i) * step)

		var rec [dbn.Mbp1Msg_Size]byte
		sampleHeader(rec[:], dbn.RType_Mbp1, sampleInstrument, ts)
		binary.LittleEndian.PutUint64(rec[16:], samplePrice(bid))             // price
		binary.LittleEndian.PutUint32(rec[24:], uint32(1+rng.IntN(9))*100)    // size
		rec[28] = byte(dbn.Action_Add)                                        // action
		rec[29] = byte(dbn.Side_Bid)                                          // side
		rec[30] = 0x80                                                        // flags: last in its event
		binary.LittleEndian.PutUint64(rec[32:], uint64(ts.UnixNano())+50_000) // ts_recv
		binary.LittleEndian.PutUint32(rec[40:], 50_000)                       // ts_in_delta
		binary.LittleEndian.PutUint32(rec[44:], uint32(i+1))                  // sequence
		binary.LittleEndian.PutUint64(rec[48:], samplePrice(bid))             // bid_px
		binary.LittleEndian.PutUint64(rec[56:], samplePrice(ask))             // ask_px
		binary.LittleEndian.PutUint32(rec[64:], uint32(1+rng.IntN(9))*100)    // bid_sz
		binary.LittleEndian.PutUint32(rec[68:], uint32(1+rng.IntN(9))*100)    // ask_sz
		binary.LittleEndian.PutUint32(rec[72:], uint32(1+rng.IntN(5)))        // bid_ct
		binary.LittleEndian.PutUint32(rec[76:], uint32(1+rng.IntN(5)))        // ask_ct
		buf.Write(rec[:])
	}
	return buf.Bytes(), nil
}
