// Copyright (c) 2026 Neomantra Corp

// Package dbn_levels samples price levels over time from market-by-price
// records: the best bid and offer from MBP-1, and the top ten levels a side
// from MBP-10.
//
// A market-by-price record carries the levels themselves, so nothing is built
// here: a Sampler keeps the latest levels each publisher sent for each
// instrument, and answers what they were. This package does not build an order
// book from individual orders (MBO).
//
// Three things about the data are easy to get wrong, and are handled here:
//
//   - An event can span several records. Only the last, which has the F_LAST
//     flag, shows the book as it stood; the ones before it show a book that
//     never existed. A Sampler shows nothing until an event is complete.
//   - A side with nothing on it is sent as an undefined price, or with a size
//     of zero. That is an empty side, not a price of zero. See Level.Empty.
//   - Each venue quotes for itself. BestAcross takes the best bid and offer
//     over the publishers named, and that is all it is: it is not the national
//     best bid and offer. See Best.
//
// One thing is not handled, because a record cannot show it: give a Sampler
// the mbp-1 or mbp-10 schema, not tbbo. A tbbo record has the same type on the
// wire as mbp-1 and is accepted, but tbbo has a record only for each trade,
// holding the quote from just before it. Sampled, it gives quotes that stand
// still between trades and are a step behind at each one, with no error. A
// stream's schema is in its metadata; check it there.
//
// The package is plain Go with no goroutines, and builds for WebAssembly.
package dbn_levels

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// MaxDepth is the most levels a side has: the ten of MBP-10.
const MaxDepth = 10

// Byte offsets in an MBP-1 or MBP-10 record.
const (
	offsetFlags    = 30
	offsetTsRecv   = 32
	offsetSequence = 44
	offsetLevels   = 48
)

// Level is one price level of one side of a book.
type Level struct {
	// Price is the level's price as a fixed-point number with nine decimal
	// places, or dbn.UNDEF_PRICE for a level with nothing on it.
	Price int64
	// Size is the total size at the price, and Count the number of orders.
	Size  uint32
	Count uint32
}

// Empty reports whether the level has nothing on it: its price is undefined,
// or its size is zero. An empty level's Price is not a price: do not read it.
// A level that is not empty can have a price of zero, or below zero, as a
// spread does.
func (l Level) Empty() bool { return l.Price == dbn.UNDEF_PRICE || l.Size == 0 }

// Levels are the levels one publisher last showed for one instrument, as of
// its last complete event.
type Levels struct {
	PublisherID  uint16
	InstrumentID uint32
	// TsEvent, TsRecv and Sequence are those of the record that completed
	// the event.
	TsEvent, TsRecv uint64
	Sequence        uint32
	// Flags are that record's flags. dbn.RFlag_MAYBE_BAD_BOOK says the
	// publisher's book may be wrong, as after a gap, and
	// dbn.RFlag_BAD_TS_RECV that the receive time is not to be trusted. Such
	// levels are still kept: it is for the caller to decide what to show.
	Flags uint8
	// Depth is how many levels a side the record carries: 1 for MBP-1 and 10
	// for MBP-10.
	Depth int
	// Bids and Asks are the levels, best first. Only the first Depth are
	// meaningful, and any of them can be Empty.
	Bids, Asks [MaxDepth]Level
}

// BestBid returns the highest bid, and false when there is none.
func (l *Levels) BestBid() (Level, bool) {
	if l.Bids[0].Empty() {
		return Level{}, false
	}
	return l.Bids[0], true
}

// BestAsk returns the lowest offer, and false when there is none.
func (l *Levels) BestAsk() (Level, bool) {
	if l.Asks[0].Empty() {
		return Level{}, false
	}
	return l.Asks[0], true
}

// MaybeBad reports whether the publisher flagged its book as possibly wrong.
func (l *Levels) MaybeBad() bool { return l.Flags&dbn.RFlag_MAYBE_BAD_BOOK != 0 }

// Sampler keeps the latest levels of each publisher for each instrument, from
// the MBP-1 and MBP-10 records it is given in order. The zero value is not
// ready to use: call NewSampler. A Sampler is not safe for concurrent use.
type Sampler struct {
	levels map[uint64]*Levels
}

// NewSampler returns a Sampler that has seen nothing.
func NewSampler() *Sampler { return &Sampler{levels: map[uint64]*Levels{}} }

func key(publisher uint16, instrument uint32) uint64 {
	return uint64(publisher)<<32 | uint64(instrument)
}

// Apply takes the next record of a stream. When the record is an MBP-1 or
// MBP-10 record that completes an event, it returns the levels the record's
// publisher now shows for its instrument. It returns nil for a record in the
// middle of an event, which shows a book that never existed, and for a record
// of any other kind, which it ignores.
//
// The Levels returned are the Sampler's own, to be read before the next call
// and not changed. Use Levels for a copy to keep.
//
// The record must be in DBN version 3 layout, which MBP records of every
// version are. A record too short for its type is an error. A tbbo record is
// the same type as mbp-1 and cannot be told from one here: see the package
// documentation for why it should not be given.
func (s *Sampler) Apply(raw []byte) (*Levels, error) {
	levels, _, err := s.apply(raw)
	return levels, err
}

// apply is Apply, and also reports whether the levels differ from before.
func (s *Sampler) apply(raw []byte) (*Levels, bool, error) {
	if len(raw) < dbn.RHeader_Size {
		return nil, false, fmt.Errorf("levels: a record of %d bytes is too short to have a header", len(raw))
	}
	// The record is as long as its length byte says. A scanner's buffer is
	// longer than that and holds what was read before it, which must not be
	// taken for part of this record.
	declared := 4 * int(raw[0])
	if declared < dbn.RHeader_Size {
		return nil, false, fmt.Errorf("levels: a record declares %d bytes, too few to have a header", declared)
	}
	if declared < len(raw) {
		raw = raw[:declared]
	}
	var depth, size int
	switch dbn.RType(raw[1]) {
	case dbn.RType_Mbp1:
		depth, size = 1, dbn.Mbp1Msg_Size
	case dbn.RType_Mbp10:
		depth, size = MaxDepth, dbn.Mbp10Msg_Size
	default:
		return nil, false, nil
	}
	if len(raw) < size {
		return nil, false, fmt.Errorf("levels: a record of type %#x is %d bytes, and needs %d", raw[1], len(raw), size)
	}
	flags := raw[offsetFlags]
	if flags&dbn.RFlag_LAST == 0 {
		// The middle of an event. The record that ends it carries the whole
		// of the levels again, so there is nothing to keep from this one.
		return nil, false, nil
	}

	publisher := binary.LittleEndian.Uint16(raw[2:])
	instrument := binary.LittleEndian.Uint32(raw[4:])
	entry := s.levels[key(publisher, instrument)]
	isNew := entry == nil
	if isNew {
		entry = &Levels{PublisherID: publisher, InstrumentID: instrument}
		s.levels[key(publisher, instrument)] = entry
	}
	bids, asks := entry.Bids, entry.Asks
	for i := 0; i < depth; i++ {
		level := raw[offsetLevels+dbn.BidAskPair_Size*i:]
		entry.Bids[i] = Level{
			Price: int64(binary.LittleEndian.Uint64(level[0:])),
			Size:  binary.LittleEndian.Uint32(level[16:]),
			Count: binary.LittleEndian.Uint32(level[24:]),
		}
		entry.Asks[i] = Level{
			Price: int64(binary.LittleEndian.Uint64(level[8:])),
			Size:  binary.LittleEndian.Uint32(level[20:]),
			Count: binary.LittleEndian.Uint32(level[28:]),
		}
	}
	for i := depth; i < MaxDepth; i++ {
		entry.Bids[i], entry.Asks[i] = Level{Price: dbn.UNDEF_PRICE}, Level{Price: dbn.UNDEF_PRICE}
	}
	changed := isNew || entry.Depth != depth || bids != entry.Bids || asks != entry.Asks
	entry.TsEvent = binary.LittleEndian.Uint64(raw[8:])
	entry.TsRecv = binary.LittleEndian.Uint64(raw[offsetTsRecv:])
	entry.Sequence = binary.LittleEndian.Uint32(raw[offsetSequence:])
	entry.Flags, entry.Depth = flags, depth
	return entry, changed, nil
}

// Levels returns a copy of the levels the publisher last showed for the
// instrument, and false when it has shown none.
func (s *Sampler) Levels(publisher uint16, instrument uint32) (Levels, bool) {
	entry := s.levels[key(publisher, instrument)]
	if entry == nil {
		return Levels{}, false
	}
	return *entry, true
}

// Best is the best bid and the best offer for one instrument across a set of
// publishers.
//
// It is the highest bid and the lowest offer among the latest quotes of the
// publishers that were named, and nothing more. It is not the national best
// bid and offer: it leaves out every venue that was not named or is not in
// the data, it applies none of the rules that decide which quotes are
// protected, and each publisher's quote stands until that publisher replaces
// it, however long ago it was sent.
//
// Venues quote independently, so the best bid can equal the best offer or be
// above it. That is reported as Locked or Crossed, and the prices are given as
// they are.
//
// Four more things it does not do, each easy to assume:
//
//   - It does not add sizes up. Bid and Ask are one publisher's level. When
//     two publishers show the same price, Size and Count are those of the
//     one named first, not the total, and the first named wins whatever its
//     size or the age of its quote. A consolidated feed breaks ties and adds
//     sizes by its own rules.
//   - It does not leave anything out of a publisher's top level. Odd lots are
//     in it if the publisher's feed has them.
//   - It does not know about halts. A Sampler reads only MBP records, so a
//     halted instrument's last quote stands.
//   - It does not set aside a book its publisher flagged as possibly wrong.
//     To do that, look at Levels.MaybeBad for BidPublisher and AskPublisher.
//
// The publishers must number their instruments alike, which they do within
// one dataset that has several publishers, such as OPRA.PILLAR or DBEQ.BASIC.
// Separate datasets, such as XNAS.ITCH and XNYS.PILLAR, each number their own:
// the same ID is a different instrument in each, and asking for the best
// across them compares unrelated instruments without any error.
type Best struct {
	// Bid and Ask are the best levels, and BidPublisher and AskPublisher the
	// publishers showing them. On a tie in price it is the publisher named
	// first. HasBid and HasAsk are false when no named publisher has that
	// side, and the level is then the zero Level.
	Bid, Ask                   Level
	BidPublisher, AskPublisher uint16
	HasBid, HasAsk             bool
	// Locked reports that the best bid equals the best offer, and Crossed
	// that it is above it.
	Locked, Crossed bool
}

// BestAcross returns the best bid and offer for an instrument across the
// publishers named, from the top level each last showed. The publishers must
// be of one dataset, so that the instrument ID means the same instrument for
// each. See Best for what the result is and is not.
func (s *Sampler) BestAcross(instrument uint32, publishers []uint16) Best {
	var best Best
	for _, publisher := range publishers {
		entry := s.levels[key(publisher, instrument)]
		if entry == nil {
			continue
		}
		if bid, ok := entry.BestBid(); ok && (!best.HasBid || bid.Price > best.Bid.Price) {
			best.Bid, best.BidPublisher, best.HasBid = bid, publisher, true
		}
		if ask, ok := entry.BestAsk(); ok && (!best.HasAsk || ask.Price < best.Ask.Price) {
			best.Ask, best.AskPublisher, best.HasAsk = ask, publisher, true
		}
	}
	if best.HasBid && best.HasAsk {
		best.Locked = best.Bid.Price == best.Ask.Price
		best.Crossed = best.Bid.Price > best.Ask.Price
	}
	return best
}

// At reads a stream of MBP-1 or MBP-10 records up to a time and returns a
// Sampler holding the levels as of then: every record whose index time
// (ts_recv) is at or before t has been applied. The stream is left just past
// the first record after t.
func At(src dbn.RecordSource, t uint64) (*Sampler, error) {
	if src == nil {
		return nil, dbn.ErrNilRecordSource
	}
	sampler := NewSampler()
	for src.Next() {
		raw := src.GetLastRecord()
		if dbn.RecordIndexTs(raw) > t {
			return sampler, nil
		}
		if _, err := sampler.Apply(raw); err != nil {
			return nil, err
		}
	}
	if err := src.Error(); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return sampler, nil
}

// Changes iterates over the changes in levels between two times.
//
//	changes := dbn_levels.NewChanges(src, from, to)
//	for changes.Next() {
//	    levels := changes.Levels() // one publisher's new levels for one instrument
//	}
//	if err := changes.Error(); err != nil { ... }
type Changes struct {
	src      dbn.RecordSource
	sampler  *Sampler
	from, to uint64
	current  *Levels
	err      error
	done     bool
}

// NewChanges returns an iterator over the changes in a stream of MBP-1 or
// MBP-10 records after the time from, up to and including the time to, by
// index time (ts_recv). Records at or before from are read to set the levels
// as they stood at from, and are not reported.
//
// A change is a complete event that leaves a publisher's levels for an
// instrument different from what they were: a price, a size or an order count
// at any level the schema carries. A record that leaves them the same, as a
// trade deeper in the book does to MBP-1, is not a change. The first levels a
// publisher shows for an instrument are one.
func NewChanges(src dbn.RecordSource, from, to uint64) *Changes {
	changes := &Changes{src: src, sampler: NewSampler(), from: from, to: to}
	if src == nil {
		changes.err, changes.done = dbn.ErrNilRecordSource, true
	}
	return changes
}

// Next advances to the next change. It returns false when there are no more
// in the span, or on an error; see Error.
func (c *Changes) Next() bool {
	c.current = nil
	for !c.done {
		if !c.src.Next() {
			c.done = true
			if err := c.src.Error(); err != nil && !errors.Is(err, io.EOF) {
				c.err = err
			}
			break
		}
		raw := c.src.GetLastRecord()
		ts := dbn.RecordIndexTs(raw)
		if ts > c.to {
			c.done = true
			break
		}
		levels, changed, err := c.sampler.apply(raw)
		if err != nil {
			c.err, c.done = err, true
			break
		}
		if changed && ts > c.from {
			c.current = levels
			return true
		}
	}
	return false
}

// Levels returns the levels the change left its publisher showing for its
// instrument. They are the iterator's own, to be read before the next call to
// Next and not changed.
func (c *Changes) Levels() *Levels { return c.current }

// Sampler returns the levels of every publisher and instrument as of the last
// change, for looking at the rest of the market when one part of it moves.
func (c *Changes) Sampler() *Sampler { return c.sampler }

// Error returns the error that stopped the iteration, or nil.
func (c *Changes) Error() error { return c.err }
