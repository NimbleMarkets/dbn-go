// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

// FuzzTemporalMerger merges up to four made-up sources, whose timestamps are
// in no particular order, under each MergeOrder. It holds the merger to what
// MergeOrder documents:
//
//   - every record is emitted exactly once;
//   - each source's own order is kept;
//   - each step emits, from the records at the front of the sources, the one
//     with the least key, and on a tie the one whose source was added first;
//   - PeekTs gives the key, and PeekRecord the bytes, of the record that Next
//     then returns.
//
// The input is read 18 bytes at a time: a byte that picks the source, a byte
// that picks the kind of record, and its event and receive times.
func FuzzTemporalMerger(f *testing.F) {
	record := func(source, kind byte, tsEvent, tsRecv uint64) []byte {
		out := make([]byte, 18)
		out[0], out[1] = source, kind
		binary.LittleEndian.PutUint64(out[2:], tsEvent)
		binary.LittleEndian.PutUint64(out[10:], tsRecv)
		return out
	}
	minute := uint64(time.Minute)
	var seed []byte
	for _, rec := range [][]byte{
		record(0, 0, 50, 51), record(0, 0, 20, 52), record(1, 0, 30, 31), record(1, 0, 55, 56),
		record(2, 1, 1000*minute, 0), record(3, 0, 1000*minute+1, 1000*minute+2), record(2, 2, ^uint64(0)-5, 0),
	} {
		seed = append(seed, rec...)
	}
	f.Add(seed)
	f.Add([]byte{})
	f.Add(record(0, 0, 5, 5))

	f.Fuzz(func(t *testing.T, data []byte) {
		const sources = 4
		if len(data) > 18*4096 {
			data = data[:18*4096]
		}
		var streams [sources][][]byte
		for ; len(data) >= 18; data = data[18:] {
			tsEvent, tsRecv := binary.LittleEndian.Uint64(data[2:]), binary.LittleEndian.Uint64(data[10:])
			// The record's sequence number is its place in its source.
			source := int(data[0]) % sources
			sequence := uint32(len(streams[source]))
			var rec []byte
			switch data[1] % 4 {
			case 0:
				rec = orderTrade(tsEvent, tsRecv, sequence)
			case 1:
				rec = orderBar(dbn.RType_Ohlcv1M, tsEvent, sequence)
			case 2:
				rec = orderBar(dbn.RType_Ohlcv1D, tsEvent, sequence)
			default:
				rec = orderBar(dbn.RType_OhlcvDeprecated, tsEvent, sequence)
			}
			streams[source] = append(streams[source], rec)
		}

		for _, order := range []dbn.MergeOrder{
			{},
			{Key: dbn.MergeKey_EventTs},
			{BarsAtClose: true},
			{Key: dbn.MergeKey_EventTs, BarsAtClose: true},
		} {
			merger := dbn.NewTemporalMergerOrdered(order)
			total := 0
			for _, stream := range streams {
				if _, err := merger.Add(newRawSource(stream...)); err != nil {
					t.Fatalf("Add: %v", err)
				}
				total += len(stream)
			}
			var next [sources]int // how many records of each source have been emitted
			for emitted := 0; ; emitted++ {
				peeked, more := merger.PeekTs()
				// PeekRecord's bytes are the source's buffer, which the
				// following Next hands out again: copy them to compare.
				peekedRecord := append([]byte(nil), merger.PeekRecord()...)
				if more != (len(peekedRecord) > 0) {
					t.Fatalf("%+v: PeekTs says %v and PeekRecord gave %d bytes", order, more, len(peekedRecord))
				}
				if !merger.Next() {
					if more {
						t.Fatalf("%+v: PeekTs promised a record and Next gave none", order)
					}
					if emitted != total {
						t.Fatalf("%+v: %d records emitted of %d", order, emitted, total)
					}
					break
				}
				raw := merger.GetLastRecord()
				source := merger.LastSource()
				key := order.KeyOf(raw)
				if string(peekedRecord) != string(raw) {
					t.Fatalf("%+v: PeekRecord gave another record than Next", order)
				}
				if !more || peeked != key {
					t.Fatalf("%+v: PeekTs gave %d (%v) before a record with key %d", order, peeked, more, key)
				}
				if int(orderSequence(raw)) != next[source] {
					t.Fatalf("%+v: source %d gave record %d when its record %d was next", order, source, orderSequence(raw), next[source])
				}
				next[source]++
				// It had the least key among the fronts of the sources, and on
				// a tie it was the first of them added.
				for other, stream := range streams {
					if other == source || next[other] >= len(stream) {
						continue
					}
					front := order.KeyOf(stream[next[other]])
					if front < key || (front == key && other < source) {
						t.Fatalf("%+v: source %d's record with key %d was emitted while source %d's front has key %d", order, source, key, other, front)
					}
				}
			}
			if err := merger.Error(); err != nil {
				t.Fatalf("%+v: Error: %v", order, err)
			}
		}
	})
}
