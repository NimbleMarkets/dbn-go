// Copyright (c) 2026 Neomantra Corp

package dbn_replay

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// Opener opens a record stream at its start. A Player calls it when the
// stream is added, and again each time it has to start the stream over: to go
// back, and for each pass of a loop. A compressed stream cannot be read
// backwards, so going back means opening it again and reading forward.
//
// If the stream it returns has a Close method, the Player calls it when it is
// done with the stream. The records must be in DBN version 3 layout, which
// those of a Source are: AddStream is the usual way to add one.
type Opener func() (dbn.RecordSource, error)

// Options configure a Player.
type Options struct {
	// Order is how records of different streams are ordered against each
	// other. The zero value is by index timestamp, the order of a DBN file.
	// See dbn.MergeOrder for what each choice guarantees.
	Order dbn.MergeOrder
	// LoopStart and LoopEnd, when LoopEnd is after LoopStart, make the Player
	// loop: when replay time reaches LoopEnd it starts every stream over and
	// plays the window again, with all timestamps moved on by the window's
	// length, so that time never goes back and a display never stops. A
	// record at or after LoopEnd is not played. Records before LoopStart are
	// played at the start of every pass, marked Preroll: they are the state,
	// such as an order book, that the window starts from. Both zero is no
	// loop.
	//
	// With Order.BarsAtClose a bar is placed by the end of its interval, and
	// belongs to the window its interval lies in: the bar of the window's
	// last interval, which closes at LoopEnd, is the last record of a pass,
	// and the bar that closes at LoopStart is Preroll. Add the stream of
	// bars before streams of other records, so that a bar comes ahead of a
	// record at the instant it closes; a bar that closes at LoopEnd behind
	// such a record is not played.
	//
	// A loop ends, without an error, at pass 2^31-2 or when carrying a
	// timestamp forward would pass the largest one.
	LoopStart, LoopEnd uint64
}

// Record is one record a Player delivers. It is valid only during the call to
// the visitor: copy Raw to keep it.
type Record struct {
	// Source is the index, as Add returned it, of the stream the record is
	// from. Instrument IDs of different datasets can collide, so an
	// instrument is identified by its source and ID together.
	Source int
	// Raw is the record's bytes. When Offset is not zero its timestamps have
	// been moved on by Offset, and the bytes are a copy.
	Raw []byte
	// Ts is the record's replay time: the timestamp the Player's order gives
	// it, plus Offset. Between two changes of Starts, the records of streams
	// that are themselves in order come in non-decreasing Ts, unless a stream
	// is added part way: its Preroll records are from earlier. When Starts
	// changes the streams begin again, so Ts steps back for the Preroll
	// records that follow; records that are not Preroll never step back.
	Ts uint64
	// Offset is how far looping has moved the record's timestamps on: the
	// pass number times the length of the loop window. It is zero on the
	// first pass and without a loop.
	Offset uint64
	// Pass counts the passes of a loop, from zero.
	Pass int
	// Starts counts how many times the Player has started its streams: it is
	// 1 at first, and goes up for each pass of a loop and for each Seek that
	// went back. When it changes, state built from earlier records, such as
	// a book, is stale and must be thrown away: every record is coming again
	// from the start of the streams. It is the one thing to watch for that.
	Starts int
	// Preroll marks a record from before the time being watched from: before
	// the time last given to Seek, before the loop window, or, for a stream
	// added part way, before the time the Player had reached. It is delivered
	// so that state can be brought up to date, and is not news to show. A
	// record that is merely late, because a call's limit held it back, is
	// not marked.
	Preroll bool
}

// DataTs returns the record's time as it was recorded, without what looping
// added. Resolve symbols by it: a file's symbol mappings are by date.
func (r *Record) DataTs() uint64 { return r.Ts - r.Offset }

// RType returns the record's type.
func (r *Record) RType() dbn.RType { return dbn.RType(r.Raw[1]) }

// PublisherID returns the ID of the record's publisher.
func (r *Record) PublisherID() uint16 { return binary.LittleEndian.Uint16(r.Raw[2:]) }

// InstrumentID returns the record's instrument ID.
func (r *Record) InstrumentID() uint32 { return binary.LittleEndian.Uint32(r.Raw[4:]) }

// Batch is the result of one call to Poll.
type Batch struct {
	// Records is the number of records delivered.
	Records int
	// Behind is how far the replay is behind the time asked for, in
	// nanoseconds: the distance from the next record not yet delivered, when
	// it was due, to that time. It is zero when everything due was delivered.
	// It is positive after a call that stopped at its limit, which happens
	// for some frames after a seek or a jump in speed.
	Behind uint64
	// Pass is the pass of the loop the Player is on, from zero.
	Pass int
	// Starts is how many times the Player has started its streams: once when
	// they were added, again for each pass of a loop, and again for each Seek
	// that went back. See Record.Starts.
	Starts int
	// Done reports that every stream has ended. A looping Player is never
	// done.
	Done bool
}

// Player merges record streams in time order and delivers the records that
// are due, a bounded number at a time.
//
// It does no work between calls, starts no goroutine, and does not read the
// wall clock: the caller says what time it is. A Player is not safe for
// concurrent use.
type Player struct {
	opts    Options
	loop    uint64 // length of the loop window, or 0
	openers []Opener
	sources []dbn.RecordSource
	added   []uint64 // for each source, the time the Player had reached when it was added
	merger  *dbn.TemporalMerger

	pass    int
	starts  int // how many times the streams have been started
	offset  uint64
	floor   uint64 // records before this are Preroll
	clock   uint64 // the time the Player has reached: the latest asked of Poll, or given to Seek
	pos     uint64 // replay time of the last record delivered since the streams were started
	hasPos  bool   // a record has been delivered since the streams were started
	scratch []byte
	closed  bool
	err     error
}

var errClosed = errors.New("replay: the player is closed")

// NewPlayer returns a Player with no streams.
func NewPlayer(opts Options) *Player {
	p := &Player{opts: opts, starts: 1, merger: dbn.NewTemporalMergerOrdered(opts.Order)}
	switch {
	case opts.LoopEnd > opts.LoopStart:
		p.loop = opts.LoopEnd - opts.LoopStart
		p.floor = opts.LoopStart
	case opts.LoopStart != 0 || opts.LoopEnd != 0:
		p.err = fmt.Errorf("replay: the loop window ends at %d, which is not after its start, %d", opts.LoopEnd, opts.LoopStart)
	}
	return p
}

// Add opens a stream and adds it to the replay, returning its index. A stream
// added part way through starts at its beginning: its records from before the
// time the Player has reached are delivered first, marked Preroll.
func (p *Player) Add(open Opener) (int, error) {
	if err := p.usable(); err != nil {
		return -1, err
	}
	if open == nil {
		return -1, errors.New("replay: a nil opener")
	}
	source, err := open()
	if err != nil {
		return -1, err
	}
	if source == nil {
		return -1, errors.New("replay: an opener returned no stream")
	}
	if _, err := p.merger.Add(source); err != nil {
		_ = closeSource(source) // its error would hide the one being returned
		return -1, err
	}
	p.openers = append(p.openers, open)
	p.sources = append(p.sources, source)
	p.added = append(p.added, p.clock)
	return len(p.openers) - 1, nil
}

func (p *Player) usable() error {
	if p.closed {
		return errClosed
	}
	return p.err
}

func closeSource(source dbn.RecordSource) error {
	if closer, ok := source.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// restart closes every stream, opens them again, and sets the pass.
func (p *Player) restart(pass int) error {
	for _, source := range p.sources {
		_ = closeSource(source) // a stream being replaced; its records are already read
	}
	p.sources = p.sources[:0]
	p.merger = dbn.NewTemporalMergerOrdered(p.opts.Order)
	for i, open := range p.openers {
		source, err := open()
		if err == nil && source == nil {
			err = errors.New("the opener returned no stream")
		}
		if err == nil {
			p.sources = append(p.sources, source)
			_, err = p.merger.Add(source)
		}
		if err != nil {
			p.err = fmt.Errorf("replay: starting stream %d over: %w", i, err)
			return p.err
		}
		p.added[i] = 0
	}
	p.pass, p.offset, p.pos, p.hasPos = pass, uint64(pass)*p.loop, 0, false
	p.starts++
	return nil
}

// passStart returns the replay time at which a pass begins, and false when
// that is past the end of time.
func (p *Player) passStart(pass int) (uint64, bool) {
	if pass < 0 || pass > maxPass || uint64(pass) > (math.MaxUint64-p.opts.LoopStart)/p.loop {
		return 0, false
	}
	return p.opts.LoopStart + uint64(pass)*p.loop, true
}

// Seek moves the replay to a time, forward or back. It does not deliver
// anything: the next calls to Poll do.
//
// Going forward costs nothing here. Records between the old time and the new
// one are still delivered, marked Preroll, because state such as an order
// book needs them; a caller that keeps no state can ignore them.
//
// Going back starts every stream over, since a compressed stream cannot be
// read backwards, and Poll then reads forward from the start of the streams,
// marking what it delivers Preroll until it reaches the new time. That takes
// as many calls as the records before the new time need at Poll's limit:
// going back is never a stall, and is not instant either.
//
// "Back" means before the time the Player had reached: the latest time asked
// of Poll, or given to Seek. It does not depend on which records happened to
// lie in between. Going to the very time of the last record delivered starts
// over too, so that the record is delivered again as news. Whenever the
// streams start over, Record.Starts and Batch.Starts go up: a caller that
// keeps state watches that, and has no need to work out which way it went.
//
// In a loop, a time in another pass starts the streams over at that pass
// without playing the passes between.
func (p *Player) Seek(to uint64) error {
	if err := p.usable(); err != nil {
		return err
	}
	pass := 0
	if p.loop > 0 && to >= p.opts.LoopStart {
		pass = int(min((to-p.opts.LoopStart)/p.loop, maxPass))
	}
	// Going back starts the streams over, and so does going to a time whose
	// record was already delivered: that record is news again. A caller cannot
	// tell which records lie between two times, so "back" is judged by the time
	// the Player had reached, not by the last record it happened to deliver.
	if pass != p.pass || to < p.clock || (p.hasPos && to <= p.pos) {
		if err := p.restart(pass); err != nil {
			return err
		}
	}
	p.clock = to
	p.floor = to
	if p.loop > 0 {
		// What is before the pass's own start is from before the window.
		if start, ok := p.passStart(pass); ok && start > p.floor {
			p.floor = start
		}
	}
	return nil
}

// maxPass is the last pass of a loop. An int is 32 bits on some hosts that
// run WebAssembly, and the pass after this one would not fit.
const maxPass = math.MaxInt32 - 1

// next returns the replay time of the next record of the pass, whether it is a
// bar ordered by the end of its interval, and false when the pass has no more:
// the streams have ended, the next record is outside the loop window, or its
// time carried forward is past the largest timestamp.
//
// The loop window holds a record whose time is in [LoopStart, LoopEnd). A bar
// ordered by its close belongs to the window its interval is in, so for it
// that is (LoopStart, LoopEnd]: the bar of the window's last interval closes
// at LoopEnd and is the last record of the pass.
func (p *Player) next() (ts uint64, closing bool, ok bool) {
	raw := p.merger.PeekRecord()
	if raw == nil {
		return 0, false, false
	}
	key := p.opts.Order.KeyOf(raw)
	closing = p.opts.Order.BarsAtClose && key != (dbn.MergeOrder{Key: p.opts.Order.Key}).KeyOf(raw)
	if p.loop > 0 && (key > p.opts.LoopEnd || (key == p.opts.LoopEnd && !closing)) {
		return 0, false, false
	}
	if key > math.MaxUint64-p.offset {
		return 0, false, false
	}
	return key + p.offset, closing, true
}

// Poll delivers the records whose replay time is at or before upTo, in order,
// by calling visit for each. It stops after limit records, so that one call
// never takes longer than a frame can spare; a limit of zero or less is no
// limit. Call it once a frame with the data time the caller is at.
//
// The Batch says how many records were delivered and how far behind upTo the
// replay still is. When a call stops at its limit the next call goes on from
// there, so after a seek or a jump in speed the replay catches up over
// several frames.
//
// An error from visit stops the call and is returned as it is; the record it
// was called with counts as delivered. Any other error is a stream's, and
// ends the Player: it delivers nothing more, and Poll and Seek return that
// error from then on. A stream that broke would break again at the same
// place, so starting over is for a new Player with a stream that works.
func (p *Player) Poll(upTo uint64, limit int, visit func(*Record) error) (Batch, error) {
	batch := Batch{Pass: p.pass, Starts: p.starts}
	if err := p.usable(); err != nil {
		return batch, err
	}
	if upTo > p.clock {
		p.clock = upTo
	}
	record := Record{}
	// Starting the streams over counts against the limit too, so a loop
	// whose window holds nothing is as bounded as any other.
	for work := 0; limit <= 0 || work < limit; work++ {
		ts, closing, ok := p.next()
		if !ok {
			if err := p.merger.Error(); err != nil {
				p.err = fmt.Errorf("replay: %w", err)
				return batch, p.err
			}
			if p.loop == 0 {
				batch.Done = true
				return batch, nil
			}
			start, ok := p.passStart(p.pass + 1)
			if !ok || start > upTo {
				return batch, nil
			}
			if err := p.restart(p.pass + 1); err != nil {
				return batch, err
			}
			if start > p.floor {
				p.floor = start
			}
			batch.Pass, batch.Starts = p.pass, p.starts
			continue
		}
		if ts > upTo {
			return batch, nil
		}
		p.merger.Next()
		source := p.merger.LastSource()
		raw := p.merger.GetLastRecord()
		if p.offset != 0 {
			// Carry the record's own timestamps forward, in a copy: the
			// stream's bytes are not this Player's to change.
			p.scratch = append(p.scratch[:0], raw...)
			dbn.ShiftRecordTimestamps(p.scratch, int64(p.offset))
			raw = p.scratch
		}
		// A bar ordered by its close summarizes what came before its key, so
		// one that closes exactly at the time being watched from is from
		// before it.
		before := max(p.floor, p.added[source])
		record = Record{
			Source: source, Raw: raw, Ts: ts, Offset: p.offset, Pass: p.pass, Starts: p.starts,
			Preroll: ts < before || (closing && ts == before),
		}
		p.pos, p.hasPos = ts, true
		batch.Records++
		if err := visit(&record); err != nil {
			return batch, err
		}
	}

	// The limit was reached. Say how far behind that leaves the replay.
	if ts, _, ok := p.next(); ok {
		if ts <= upTo {
			batch.Behind = upTo - ts
		}
	} else if err := p.merger.Error(); err != nil {
		p.err = fmt.Errorf("replay: %w", err)
		return batch, p.err
	} else if p.loop == 0 {
		batch.Done = true
	} else if start, ok := p.passStart(p.pass + 1); ok && start <= upTo {
		batch.Behind = upTo - start
	}
	return batch, nil
}

// Close closes the streams. The Player cannot be used afterwards.
func (p *Player) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	var first error
	for _, source := range p.sources {
		if err := closeSource(source); err != nil && first == nil {
			first = err
		}
	}
	p.sources = nil
	return first
}
