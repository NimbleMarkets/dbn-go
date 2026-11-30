// Copyright (c) 2026 Neomantra Corp

package wasmtest

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// SyntheticMbo returns an uncompressed DBN v3 stream of n made-up MBO records
// for measuring decode speed. The same n always gives the same bytes.
//
// The records are shaped like an order feed: timestamps that only move
// forward, a price that walks by ticks, order IDs that mostly rise and
// sometimes repeat. They compress roughly as real order data does, which a
// run of identical records would not. They describe no real market.
func SyntheticMbo(n int) ([]byte, error) {
	meta := dbn.Metadata{
		VersionNum: dbn.HeaderVersion3,
		Schema:     dbn.Schema_Mbo,
		Start:      1_700_000_000_000_000_000,
		End:        dbn.UNDEF_TIMESTAMP,
		StypeIn:    dbn.SType_RawSymbol,
		StypeOut:   dbn.SType_InstrumentId,
		Dataset:    "SYNTHETIC",
		Symbols:    []string{"SYNTH"},
	}
	var out bytes.Buffer
	out.Grow(512 + n*dbn.MboMsg_Size)
	if err := meta.Write(&out); err != nil {
		return nil, err
	}

	rng := rand.New(rand.NewPCG(1, 2))
	actions := []byte{'A', 'A', 'A', 'C', 'C', 'M', 'T', 'F'}
	sides := []byte{'A', 'B'}
	var (
		rec      [dbn.MboMsg_Size]byte
		ts       = meta.Start
		price    = int64(100 * dbn.FIXED_PRICE_SCALE)
		orderID  = uint64(1_000_000)
		sequence uint32
	)
	const tick = int64(dbn.FIXED_PRICE_SCALE / 100)
	for range n {
		ts += 1 + rng.Uint64N(2_000_000)
		price += (rng.Int64N(7) - 3) * tick
		id := orderID
		if rng.IntN(3) == 0 {
			id -= rng.Uint64N(500) // act on a recent order
		} else {
			orderID++
		}
		sequence++

		rec[0] = dbn.MboMsg_Size / 4
		rec[1] = byte(dbn.RType_Mbo)
		binary.LittleEndian.PutUint16(rec[2:], 1)                           // publisher_id
		binary.LittleEndian.PutUint32(rec[4:], 1)                           // instrument_id
		binary.LittleEndian.PutUint64(rec[8:], ts)                          // ts_event
		binary.LittleEndian.PutUint64(rec[16:], id)                         // order_id
		binary.LittleEndian.PutUint64(rec[24:], uint64(price))              // price
		binary.LittleEndian.PutUint32(rec[32:], 100*(1+rng.Uint32N(10)))    // size
		rec[36] = dbn.RFlag_LAST                                            // flags
		rec[37] = 0                                                         // channel_id
		rec[38] = actions[rng.IntN(len(actions))]                           // action
		rec[39] = sides[rng.IntN(len(sides))]                               // side
		binary.LittleEndian.PutUint64(rec[40:], ts+20_000+rng.Uint64N(900)) // ts_recv
		binary.LittleEndian.PutUint32(rec[48:], 15_000+rng.Uint32N(900))    // ts_in_delta
		binary.LittleEndian.PutUint32(rec[52:], sequence)                   // sequence
		out.Write(rec[:])
	}
	return out.Bytes(), nil
}
