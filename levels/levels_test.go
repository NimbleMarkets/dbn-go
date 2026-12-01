// Copyright (c) 2026 Neomantra Corp

package dbn_levels_test

import (
	"bytes"
	"embed"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"testing"

	dbn "github.com/NimbleMarkets/dbn-go"
	dbn_levels "github.com/NimbleMarkets/dbn-go/levels"
)

// Databento's public sample files: two records each for ESH1, instrument
// 5482, from publisher 1.
//
//go:embed testdata
var testdata embed.FS

func sample(t testing.TB, name string) *dbn.DbnScanner {
	t.Helper()
	data, err := testdata.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return dbn.NewDbnScanner(dbn.MakeCompressedReaderFrom(bytes.NewReader(data)))
}

// px is a price in dollars and hundredths as a fixed-point price.
func px(dollars, hundredths int64) int64 { return dollars*1_000_000_000 + hundredths*10_000_000 }

// side is one side's levels for a made-up record, best first.
type side []dbn_levels.Level

// quote makes an MBP-1 record, or an MBP-10 record when either side has more
// than one level. Levels a side does not give are sent as undefined, the way a
// venue sends a side with nothing on it.
func quote(publisher uint16, instrument uint32, tsRecv uint64, flags uint8, bids, asks side) []byte {
	depth, size, rtype := 1, dbn.Mbp1Msg_Size, dbn.RType_Mbp1
	if len(bids) > 1 || len(asks) > 1 {
		depth, size, rtype = 10, dbn.Mbp10Msg_Size, dbn.RType_Mbp10
	}
	rec := make([]byte, size)
	rec[0], rec[1] = byte(size/4), byte(rtype)
	binary.LittleEndian.PutUint16(rec[2:], publisher)
	binary.LittleEndian.PutUint32(rec[4:], instrument)
	binary.LittleEndian.PutUint64(rec[8:], tsRecv-500)
	rec[28], rec[30] = 'A', flags
	binary.LittleEndian.PutUint64(rec[32:], tsRecv)
	binary.LittleEndian.PutUint32(rec[44:], uint32(tsRecv))
	for i := 0; i < depth; i++ {
		level := rec[48+32*i:]
		bid, ask := dbn_levels.Level{Price: dbn.UNDEF_PRICE}, dbn_levels.Level{Price: dbn.UNDEF_PRICE}
		if i < len(bids) {
			bid = bids[i]
		}
		if i < len(asks) {
			ask = asks[i]
		}
		binary.LittleEndian.PutUint64(level[0:], uint64(bid.Price))
		binary.LittleEndian.PutUint64(level[8:], uint64(ask.Price))
		binary.LittleEndian.PutUint32(level[16:], bid.Size)
		binary.LittleEndian.PutUint32(level[20:], ask.Size)
		binary.LittleEndian.PutUint32(level[24:], bid.Count)
		binary.LittleEndian.PutUint32(level[28:], ask.Count)
	}
	return rec
}

const last = dbn.RFlag_LAST

// records is a record stream held in memory.
type records struct {
	recs [][]byte
	pos  int
	err  error
}

func (r *records) Next() bool {
	if r.pos >= len(r.recs) {
		return false
	}
	r.pos++
	return true
}
func (r *records) GetLastRecord() []byte { return r.recs[r.pos-1] }
func (r *records) Error() error {
	if r.err != nil && r.pos >= len(r.recs) {
		return r.err
	}
	return io.EOF
}

func apply(t testing.TB, sampler *dbn_levels.Sampler, raw []byte) *dbn_levels.Levels {
	t.Helper()
	levels, err := sampler.Apply(raw)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return levels
}

func TestSamplerReadsTheSampleMBP1File(t *testing.T) {
	scanner := sample(t, "test_data.mbp-1.v3.dbn.zst")
	sampler := dbn_levels.NewSampler()
	var asks []uint32
	for scanner.Next() {
		levels := apply(t, sampler, scanner.GetLastRecord()[:scanner.GetLastSize()])
		if levels == nil {
			t.Fatal("a complete MBP-1 record gave no levels")
		}
		asks = append(asks, levels.Asks[0].Size)
	}
	// The offer at 3720.50 grows from 11 to 12.
	if !reflect.DeepEqual(asks, []uint32{11, 12}) {
		t.Fatalf("offer sizes %v", asks)
	}
	levels, ok := sampler.Levels(1, 5482)
	if !ok {
		t.Fatal("no levels for publisher 1, instrument 5482")
	}
	if levels.Depth != 1 || levels.PublisherID != 1 || levels.InstrumentID != 5482 ||
		levels.TsRecv != 1609160400006246513 || levels.TsEvent != 1609160400006146661 || levels.Sequence != 1170364 {
		t.Errorf("levels: %+v", levels)
	}
	bid, hasBid := levels.BestBid()
	ask, hasAsk := levels.BestAsk()
	if !hasBid || !hasAsk || bid != (dbn_levels.Level{Price: 3720250000000, Size: 24, Count: 15}) || ask != (dbn_levels.Level{Price: 3720500000000, Size: 12, Count: 10}) {
		t.Errorf("best bid %+v (%v), best offer %+v (%v)", bid, hasBid, ask, hasAsk)
	}
	if _, ok := sampler.Levels(2, 5482); ok {
		t.Error("levels for a publisher that sent nothing")
	}
}

func TestSamplerReadsTheSampleMBP10File(t *testing.T) {
	scanner := sample(t, "test_data.mbp-10.v3.dbn.zst")
	sampler := dbn_levels.NewSampler()
	for scanner.Next() {
		apply(t, sampler, scanner.GetLastRecord()[:scanner.GetLastSize()])
	}
	levels, ok := sampler.Levels(1, 5482)
	if !ok || levels.Depth != 10 {
		t.Fatalf("levels: %+v, %v", levels, ok)
	}
	// Ten levels a side, a quarter point apart, best first. The second
	// record took one contract off the second bid.
	if levels.Bids[0] != (dbn_levels.Level{Price: 3720250000000, Size: 24, Count: 15}) ||
		levels.Bids[1] != (dbn_levels.Level{Price: 3720000000000, Size: 30, Count: 17}) ||
		levels.Asks[0] != (dbn_levels.Level{Price: 3720500000000, Size: 10, Count: 8}) {
		t.Errorf("top of book: bids %+v %+v, offer %+v", levels.Bids[0], levels.Bids[1], levels.Asks[0])
	}
	for i := 1; i < 10; i++ {
		if levels.Bids[i].Empty() || levels.Asks[i].Empty() ||
			levels.Bids[i].Price != levels.Bids[i-1].Price-250000000 || levels.Asks[i].Price != levels.Asks[i-1].Price+250000000 {
			t.Errorf("level %d: bid %+v, offer %+v", i, levels.Bids[i], levels.Asks[i])
		}
	}
}

func TestARecordInTheMiddleOfAnEventIsNotShown(t *testing.T) {
	sampler := dbn_levels.NewSampler()
	whole := apply(t, sampler, quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 2), 5, 1}}))
	if whole == nil {
		t.Fatal("a complete record gave no levels")
	}
	// An event of two records: the first leaves the book as it never was.
	if got := apply(t, sampler, quote(2, 7, 200, 0, side{{px(90, 1), 5, 1}}, side{{px(90, 1), 5, 1}})); got != nil {
		t.Fatalf("a record without F_LAST gave levels: %+v", got)
	}
	shown, _ := sampler.Levels(2, 7)
	if shown.Bids[0].Price != px(90, 0) || shown.TsRecv != 100 {
		t.Fatalf("the levels shown changed in the middle of an event: %+v", shown)
	}
	done := apply(t, sampler, quote(2, 7, 200, last, side{{px(90, 1), 5, 1}}, side{{px(90, 3), 5, 1}}))
	if done == nil || done.Bids[0].Price != px(90, 1) || done.Asks[0].Price != px(90, 3) || done.TsRecv != 200 {
		t.Fatalf("the end of the event: %+v", done)
	}
}

func TestAnEmptySideIsEmptyAndNotAPriceOfZero(t *testing.T) {
	sampler := dbn_levels.NewSampler()
	// No bids at all: the venue sends an undefined price.
	levels := apply(t, sampler, quote(2, 7, 100, last, nil, side{{px(90, 2), 5, 1}}))
	if bid, ok := levels.BestBid(); ok || !levels.Bids[0].Empty() {
		t.Errorf("an undefined bid is a bid: %+v", bid)
	}
	if ask, ok := levels.BestAsk(); !ok || ask.Price != px(90, 2) {
		t.Errorf("the offer beside an empty bid: %+v, %v", ask, ok)
	}
	// A price with no size behind it is not a quote either.
	levels = apply(t, sampler, quote(2, 7, 200, last, side{{px(90, 0), 0, 0}}, side{{0, 0, 0}}))
	if _, ok := levels.BestBid(); ok {
		t.Error("a bid of size zero is a bid")
	}
	if _, ok := levels.BestAsk(); ok {
		t.Error("an offer of price zero and size zero is an offer")
	}
	if !(dbn_levels.Level{}).Empty() || !(dbn_levels.Level{Price: dbn.UNDEF_PRICE, Size: 9}).Empty() || (dbn_levels.Level{Price: px(1, 0), Size: 1}).Empty() {
		t.Error("Level.Empty is wrong")
	}
}

func TestLevelsAreKeptPerPublisherAndInstrument(t *testing.T) {
	sampler := dbn_levels.NewSampler()
	apply(t, sampler, quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 2), 5, 1}}))
	apply(t, sampler, quote(3, 7, 110, last, side{{px(90, 1), 3, 1}}, side{{px(90, 3), 3, 1}}))
	apply(t, sampler, quote(2, 8, 120, last, side{{px(10, 0), 1, 1}}, side{{px(10, 5), 1, 1}}))
	for _, tc := range []struct {
		publisher  uint16
		instrument uint32
		bid        int64
	}{{2, 7, px(90, 0)}, {3, 7, px(90, 1)}, {2, 8, px(10, 0)}} {
		levels, ok := sampler.Levels(tc.publisher, tc.instrument)
		if !ok || levels.Bids[0].Price != tc.bid {
			t.Errorf("publisher %d, instrument %d: %+v, %v", tc.publisher, tc.instrument, levels, ok)
		}
	}
	// What Levels returns is a copy: changing it changes nothing.
	levels, _ := sampler.Levels(2, 7)
	levels.Bids[0].Price = 1
	if again, _ := sampler.Levels(2, 7); again.Bids[0].Price != px(90, 0) {
		t.Error("changing the returned levels changed the sampler's")
	}
}

func TestSamplerIgnoresOtherRecordsAndRefusesBrokenOnes(t *testing.T) {
	sampler := dbn_levels.NewSampler()
	trade := make([]byte, dbn.Mbp0Msg_Size)
	trade[0], trade[1] = dbn.Mbp0Msg_Size/4, byte(dbn.RType_Mbp0)
	if levels, err := sampler.Apply(trade); levels != nil || err != nil {
		t.Errorf("a trade: %+v, %v", levels, err)
	}
	// A record that says it is MBP-10 and is cut short.
	short := quote(2, 7, 100, last, side{{px(90, 0), 5, 1}, {px(89, 0), 5, 1}}, nil)[:100]
	if _, err := sampler.Apply(short); err == nil {
		t.Error("a cut-off MBP-10 record was accepted")
	}
	for _, raw := range [][]byte{nil, {}, {1, 2, 3}} {
		if _, err := sampler.Apply(raw); err == nil {
			t.Errorf("%v was accepted", raw)
		}
	}
	if _, ok := sampler.Levels(2, 7); ok {
		t.Error("a broken record left levels behind")
	}
}

func TestBestAcrossPublishers(t *testing.T) {
	sampler := dbn_levels.NewSampler()
	apply(t, sampler, quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}))
	apply(t, sampler, quote(3, 7, 110, last, side{{px(90, 1), 3, 1}}, side{{px(90, 5), 3, 1}}))
	apply(t, sampler, quote(4, 7, 120, last, side{{px(89, 0), 9, 1}}, side{{px(90, 3), 9, 1}}))
	apply(t, sampler, quote(5, 7, 130, last, side{{px(95, 0), 1, 1}}, side{{px(85, 0), 1, 1}})) // not asked for

	best := sampler.BestAcross(7, []uint16{2, 3, 4})
	if !best.HasBid || best.Bid.Price != px(90, 1) || best.BidPublisher != 3 || !best.HasAsk || best.Ask.Price != px(90, 3) || best.AskPublisher != 4 {
		t.Fatalf("best across 2, 3 and 4: %+v", best)
	}
	if best.Locked || best.Crossed {
		t.Errorf("an ordinary market is locked %v, crossed %v", best.Locked, best.Crossed)
	}
	// It is only over the publishers named.
	if best := sampler.BestAcross(7, []uint16{2}); best.Bid.Price != px(90, 0) || best.Ask.Price != px(90, 4) || best.BidPublisher != 2 {
		t.Errorf("best across 2 alone: %+v", best)
	}
	// A publisher named that has sent nothing takes no part.
	if best := sampler.BestAcross(7, []uint16{2, 99}); best.Bid.Price != px(90, 0) || !best.HasAsk {
		t.Errorf("best across 2 and a silent publisher: %+v", best)
	}
	// Nothing at all.
	if best := sampler.BestAcross(8, []uint16{2, 3}); best.HasBid || best.HasAsk || best.Locked || best.Crossed {
		t.Errorf("best for an instrument nobody quotes: %+v", best)
	}
	// On a tie in price, the publisher named first.
	apply(t, sampler, quote(2, 7, 140, last, side{{px(90, 1), 5, 1}}, side{{px(90, 4), 5, 1}}))
	if best := sampler.BestAcross(7, []uint16{3, 2}); best.BidPublisher != 3 {
		t.Errorf("a tie went to publisher %d, want the first named", best.BidPublisher)
	}
	if best := sampler.BestAcross(7, []uint16{2, 3}); best.BidPublisher != 2 {
		t.Errorf("a tie went to publisher %d, want the first named", best.BidPublisher)
	}
}

func TestAPublishersQuoteStandsUntilItIsReplaced(t *testing.T) {
	sampler := dbn_levels.NewSampler()
	apply(t, sampler, quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}))
	apply(t, sampler, quote(3, 7, 110, last, side{{px(90, 1), 3, 1}}, side{{px(90, 5), 3, 1}}))
	// Publisher 2 is not heard from for a long time. Its quote still stands.
	for ts := uint64(1000); ts < 1010; ts++ {
		apply(t, sampler, quote(3, 7, ts, last, side{{px(90, 1), 3, 1}}, side{{px(90, 5), 3, 1}}))
	}
	if best := sampler.BestAcross(7, []uint16{2, 3}); best.AskPublisher != 2 || best.Ask.Price != px(90, 4) {
		t.Fatalf("an old quote was dropped: %+v", best)
	}

	// Publisher 3 goes empty: its bid is gone, not standing at its old price.
	apply(t, sampler, quote(3, 7, 2000, last, nil, nil))
	best := sampler.BestAcross(7, []uint16{2, 3})
	if !best.HasBid || best.BidPublisher != 2 || best.Bid.Price != px(90, 0) || best.AskPublisher != 2 {
		t.Fatalf("after publisher 3 went empty: %+v", best)
	}
	// And when the only quoting publisher goes empty too, there is no best.
	apply(t, sampler, quote(2, 7, 2100, last, nil, side{{px(90, 4), 5, 1}}))
	best = sampler.BestAcross(7, []uint16{2, 3})
	if best.HasBid || !best.HasAsk || best.Locked || best.Crossed {
		t.Fatalf("with no bid anywhere: %+v", best)
	}
}

func TestLockedAndCrossedMarketsAreReported(t *testing.T) {
	sampler := dbn_levels.NewSampler()
	// Two venues: one bids what the other offers.
	apply(t, sampler, quote(2, 7, 100, last, side{{px(90, 2), 5, 1}}, side{{px(90, 4), 5, 1}}))
	apply(t, sampler, quote(3, 7, 110, last, side{{px(90, 0), 3, 1}}, side{{px(90, 2), 3, 1}}))
	best := sampler.BestAcross(7, []uint16{2, 3})
	if !best.Locked || best.Crossed || best.BidPublisher != 2 || best.AskPublisher != 3 {
		t.Fatalf("a locked market: %+v", best)
	}
	// And then one bids more than the other offers.
	apply(t, sampler, quote(2, 7, 120, last, side{{px(90, 3), 5, 1}}, side{{px(90, 4), 5, 1}}))
	best = sampler.BestAcross(7, []uint16{2, 3})
	if best.Locked || !best.Crossed || best.Bid.Price != px(90, 3) || best.Ask.Price != px(90, 2) {
		t.Fatalf("a crossed market: %+v", best)
	}
	// The cross is shown as it is: the bid is above the offer.
	if best.Bid.Price <= best.Ask.Price {
		t.Fatalf("a crossed market was tidied up: %+v", best)
	}
}

func TestAtGivesTheLevelsAsOfATime(t *testing.T) {
	stream := func() *records {
		return &records{recs: [][]byte{
			quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}),
			quote(3, 7, 200, last, side{{px(90, 1), 3, 1}}, side{{px(90, 5), 3, 1}}),
			quote(2, 7, 300, last, side{{px(90, 2), 5, 1}}, side{{px(90, 4), 5, 1}}),
		}}
	}
	for _, tc := range []struct {
		at         uint64
		publishers int
		bid        int64 // publisher 2's
	}{
		{99, 0, 0},
		{100, 1, px(90, 0)}, // a record at exactly the time is counted
		{299, 2, px(90, 0)},
		{300, 2, px(90, 2)},
		{9999, 2, px(90, 2)},
	} {
		src := stream()
		sampler, err := dbn_levels.At(src, tc.at)
		if err != nil {
			t.Fatalf("At(%d): %v", tc.at, err)
		}
		levels, ok := sampler.Levels(2, 7)
		if tc.publishers == 0 {
			if ok {
				t.Errorf("At(%d): levels before any record", tc.at)
			}
			continue
		}
		if !ok || levels.Bids[0].Price != tc.bid {
			t.Errorf("At(%d): publisher 2 bids %d, want %d", tc.at, levels.Bids[0].Price, tc.bid)
		}
		if _, has3 := sampler.Levels(3, 7); has3 != (tc.publishers == 2) {
			t.Errorf("At(%d): publisher 3 present %v", tc.at, has3)
		}
	}

	// A stream that fails before the time is an error, not a partial answer.
	broken := stream()
	broken.err = errors.New("the stream broke")
	if _, err := dbn_levels.At(broken, 9999); err == nil {
		t.Error("At read a broken stream to its end and returned no error")
	}
	if _, err := dbn_levels.At(nil, 100); err == nil {
		t.Error("At(nil) returned no error")
	}
}

func TestChangesIteratesWhatChangedBetweenTwoTimes(t *testing.T) {
	src := &records{recs: [][]byte{
		quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}),
		quote(3, 7, 150, last, side{{px(90, 1), 3, 1}}, side{{px(90, 5), 3, 1}}),
		quote(2, 7, 200, last, side{{px(90, 0), 6, 2}}, side{{px(90, 4), 5, 1}}), // size
		quote(2, 7, 250, last, side{{px(90, 0), 6, 2}}, side{{px(90, 4), 5, 1}}), // nothing: a trade elsewhere in the book
		quote(2, 7, 300, 0, side{{px(91, 0), 1, 1}}, side{{px(90, 4), 5, 1}}),    // the middle of an event
		quote(2, 7, 300, last, side{{px(90, 1), 6, 2}}, side{{px(90, 4), 5, 1}}), // price
		quote(3, 7, 400, last, nil, side{{px(90, 5), 3, 1}}),                     // a side goes empty
		quote(2, 7, 500, last, side{{px(90, 2), 6, 2}}, side{{px(90, 4), 5, 1}}), // after the end
	}}
	changes := dbn_levels.NewChanges(src, 150, 400)
	type change struct {
		Publisher uint16
		At        uint64
		Bid       int64
		HasBid    bool
	}
	var got []change
	for changes.Next() {
		levels := changes.Levels()
		bid, ok := levels.BestBid()
		got = append(got, change{levels.PublisherID, levels.TsRecv, bid.Price, ok})
		// The state of everything as of this change is there to be asked.
		if _, ok := changes.Sampler().Levels(levels.PublisherID, levels.InstrumentID); !ok {
			t.Errorf("the sampler does not have the levels that just changed")
		}
	}
	if err := changes.Error(); err != nil {
		t.Fatalf("Error: %v", err)
	}
	// Records up to 150 set the scene and are not changes. After that: the
	// size at 200, the price at 300, and publisher 3's bid going at 400. The
	// record at 250 changed nothing, and the one at 500 is past the end.
	want := []change{{2, 200, px(90, 0), true}, {2, 300, px(90, 1), true}, {3, 400, 0, false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes:\n got %+v\nwant %+v", got, want)
	}
	// The scene before the first change was set: publisher 3's quote of 150.
	if changes.Next() {
		t.Error("Next after the end returned true")
	}
}

func TestChangesFromTheStartAndOnABrokenStream(t *testing.T) {
	// From zero, the first sight of each publisher is a change.
	src := &records{recs: [][]byte{
		quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}),
		quote(3, 7, 150, last, side{{px(90, 1), 3, 1}}, side{{px(90, 5), 3, 1}}),
	}}
	changes := dbn_levels.NewChanges(src, 0, ^uint64(0))
	count := 0
	for changes.Next() {
		count++
	}
	if count != 2 || changes.Error() != nil {
		t.Fatalf("%d changes, error %v", count, changes.Error())
	}

	broken := &records{recs: [][]byte{quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, nil)}, err: errors.New("the stream broke")}
	changes = dbn_levels.NewChanges(broken, 0, ^uint64(0))
	for changes.Next() {
	}
	if changes.Error() == nil {
		t.Error("a broken stream ended without an error")
	}
	// A record that is not what it says stops the iteration with an error.
	bad := &records{recs: [][]byte{quote(2, 7, 100, last, side{{px(90, 0), 5, 1}, {px(89, 0), 5, 1}}, nil)[:100]}}
	changes = dbn_levels.NewChanges(bad, 0, ^uint64(0))
	if changes.Next() || changes.Error() == nil {
		t.Error("a cut-off record was iterated over")
	}
}

func TestARecordShorterThanItsTypeIsRefusedInALargerBuffer(t *testing.T) {
	// A scanner hands out its whole buffer, which is longer than the record
	// and holds whatever was read before. A record that says it is MBP-10
	// and declares the length of MBP-1 must not be read as ten levels out
	// of those leftover bytes.
	stale := quote(2, 7, 100, last, side{{px(90, 0), 5, 1}, {px(89, 0), 5, 1}}, side{{px(91, 0), 5, 1}, {px(92, 0), 5, 1}})
	buffer := bytes.Clone(stale)
	buffer[0] = dbn.Mbp1Msg_Size / 4 // the length byte now says 80 bytes
	sampler := dbn_levels.NewSampler()
	if levels, err := sampler.Apply(buffer); err == nil {
		t.Fatalf("a record declaring %d bytes was read as MBP-10: %+v", dbn.Mbp1Msg_Size, levels)
	}
	// A record whose declared length is right is read from a longer buffer.
	padded := append(quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}), bytes.Repeat([]byte{0xEE}, 64)...)
	levels, err := sampler.Apply(padded)
	if err != nil || levels == nil || levels.Depth != 1 || levels.Bids[0].Price != px(90, 0) {
		t.Fatalf("a record in a longer buffer: %+v, %v", levels, err)
	}
	// A length byte too small to hold a header.
	buffer[0] = 2
	if _, err := sampler.Apply(buffer); err == nil {
		t.Fatal("a record declaring 8 bytes was accepted")
	}
}

// mbpStream returns a DBN stream of market-by-price records.
func mbpStream(t testing.TB, schema dbn.Schema, recs ...[]byte) []byte {
	t.Helper()
	meta := &dbn.Metadata{
		VersionNum: dbn.HeaderVersion3, Schema: schema, Dataset: "XNAS.ITCH",
		StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId, SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
	}
	var out bytes.Buffer
	if err := meta.Write(&out); err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		out.Write(rec)
	}
	return out.Bytes()
}

func TestAtAndChangesReadAScannerDirectly(t *testing.T) {
	// A DbnScanner is a record source whose buffer is larger than its
	// records. Both readers take it as it is.
	data := mbpStream(t, dbn.Schema_Mbp1,
		quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}),
		quote(2, 7, 200, last, side{{px(90, 1), 5, 1}}, side{{px(90, 4), 5, 1}}),
	)
	sampler, err := dbn_levels.At(dbn.NewDbnScanner(bytes.NewReader(data)), 150)
	if err != nil {
		t.Fatalf("At: %v", err)
	}
	if levels, ok := sampler.Levels(2, 7); !ok || levels.Bids[0].Price != px(90, 0) {
		t.Fatalf("At(150): %+v, %v", levels, ok)
	}
	changes := dbn_levels.NewChanges(dbn.NewDbnScanner(bytes.NewReader(data)), 0, 1000)
	count := 0
	for changes.Next() {
		count++
	}
	if count != 2 || changes.Error() != nil {
		t.Fatalf("%d changes, error %v", count, changes.Error())
	}
}

// FuzzChanges reads arbitrary bytes as a DBN stream of market-by-price
// records, the way a file that was handed over is read. Neither reader may
// panic, and what the iterator reports it must be able to answer for.
func FuzzChanges(f *testing.F) {
	f.Add(mbpStream(f, dbn.Schema_Mbp1,
		quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}),
		quote(3, 7, 150, 0, side{{px(90, 1), 3, 1}}, nil),
		quote(3, 7, 150, last, nil, side{{px(90, 5), 3, 1}}),
	), uint64(0), uint64(1000))
	f.Add(mbpStream(f, dbn.Schema_Mbp10,
		quote(2, 7, 100, last, side{{px(90, 0), 5, 1}, {px(89, 0), 1, 1}}, side{{px(91, 0), 5, 1}}),
	), uint64(50), uint64(100))
	for _, name := range []string{"test_data.mbp-1.v3.dbn.zst", "test_data.mbp-10.v3.dbn.zst"} {
		data, err := testdata.ReadFile("testdata/" + name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data, uint64(0), ^uint64(0))
	}
	f.Fuzz(func(t *testing.T, data []byte, from, to uint64) {
		open := func() dbn.RecordSource {
			// A small window: a stream must not be able to ask for much memory.
			return dbn.NewDbnScanner(dbn.MakeCompressedReaderFrom(bytes.NewReader(data), dbn.WithZstdMaxWindow(1<<20)))
		}
		changes := dbn_levels.NewChanges(open(), from, to)
		for n := 0; changes.Next() && n < 10_000; n++ {
			levels := changes.Levels()
			if levels == nil {
				t.Fatal("Next returned true with no levels")
			}
			if levels.TsRecv <= from || levels.TsRecv > to {
				t.Fatalf("a change at %d is outside (%d, %d]", levels.TsRecv, from, to)
			}
			if levels.Depth != 1 && levels.Depth != dbn_levels.MaxDepth {
				t.Fatalf("a depth of %d", levels.Depth)
			}
			if _, ok := changes.Sampler().Levels(levels.PublisherID, levels.InstrumentID); !ok {
				t.Fatal("the sampler does not have the levels that just changed")
			}
		}
		if sampler, err := dbn_levels.At(open(), to); err == nil && sampler == nil {
			t.Fatal("At returned neither a sampler nor an error")
		}
	})
}

func FuzzSamplerApply(f *testing.F) {
	f.Add(quote(2, 7, 100, last, side{{px(90, 0), 5, 1}}, side{{px(90, 4), 5, 1}}))
	f.Add(quote(2, 7, 100, 0, side{{px(90, 0), 5, 1}, {px(89, 0), 1, 1}}, nil))
	f.Add([]byte{92, 10, 0, 0})
	f.Fuzz(func(t *testing.T, raw []byte) {
		sampler := dbn_levels.NewSampler()
		levels, err := sampler.Apply(raw)
		if err != nil || levels == nil {
			return
		}
		// Whatever it accepts it can answer for.
		if _, ok := sampler.Levels(levels.PublisherID, levels.InstrumentID); !ok {
			t.Fatal("Apply returned levels the sampler does not have")
		}
		sampler.BestAcross(levels.InstrumentID, []uint16{levels.PublisherID})
	})
}
