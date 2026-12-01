// Copyright (c) 2026 Neomantra Corp

package dbn_replay_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
	dbn_replay "github.com/NimbleMarkets/dbn-go/replay"
)

// start is a data time to begin at: 2026-11-20 15:30 UTC.
var start = uint64(time.Date(2026, 11, 20, 15, 30, 0, 0, time.UTC).UnixNano())

// trade is a trades record for the instrument, received at start plus the
// offset, with a sequence number to tell it by.
func trade(instrument uint32, offset time.Duration, sequence uint32) []byte {
	rec := make([]byte, dbn.Mbp0Msg_Size)
	rec[0], rec[1] = dbn.Mbp0Msg_Size/4, byte(dbn.RType_Mbp0)
	binary.LittleEndian.PutUint16(rec[2:], 2)
	binary.LittleEndian.PutUint32(rec[4:], instrument)
	when := uint64(int64(start) + int64(offset))
	binary.LittleEndian.PutUint64(rec[8:], when-1000) // ts_event
	binary.LittleEndian.PutUint64(rec[32:], when)     // ts_recv
	binary.LittleEndian.PutUint32(rec[44:], sequence)
	return rec
}

func sequenceOf(raw []byte) uint32 { return binary.LittleEndian.Uint32(raw[44:]) }

// tape is a stream of records held in memory that can be opened any number
// of times, and counts how often it was.
type tape struct {
	records [][]byte
	opens   int
	closes  int
	failAt  int   // when positive, a source fails after this many records
	openErr error // when set, opening fails
}

func newTape(records ...[]byte) *tape { return &tape{records: records} }

func (t *tape) open() (dbn.RecordSource, error) {
	if t.openErr != nil {
		return nil, t.openErr
	}
	t.opens++
	return &tapeSource{tape: t}, nil
}

type tapeSource struct {
	tape *tape
	pos  int
	buf  []byte
	err  error
}

func (s *tapeSource) Next() bool {
	if s.tape.failAt > 0 && s.pos >= s.tape.failAt {
		s.err = errors.New("the stream broke")
		return false
	}
	if s.pos >= len(s.tape.records) {
		return false
	}
	s.buf = append(s.buf[:0], s.tape.records[s.pos]...)
	s.pos++
	return true
}

func (s *tapeSource) GetLastRecord() []byte { return s.buf }

func (s *tapeSource) Error() error {
	if s.err != nil {
		return s.err
	}
	return io.EOF
}

func (s *tapeSource) Close() error {
	s.tape.closes++
	return nil
}

// seen is what a test notes of each record delivered.
type seen struct {
	Sequence uint32
	Source   int
	At       time.Duration // replay time, from start
	Pass     int
	Preroll  bool
}

// poll asks the player for records up to start plus upTo and notes them.
func poll(t testing.TB, player *dbn_replay.Player, upTo time.Duration, limit int) ([]seen, dbn_replay.Batch) {
	t.Helper()
	var got []seen
	batch, err := player.Poll(uint64(int64(start)+int64(upTo)), limit, func(rec *dbn_replay.Record) error {
		got = append(got, seen{sequenceOf(rec.Raw), rec.Source, time.Duration(int64(rec.Ts) - int64(start)), rec.Pass, rec.Preroll})
		return nil
	})
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	return got, batch
}

func sequences(got []seen) []uint32 {
	var out []uint32
	for _, s := range got {
		out = append(out, s.Sequence)
	}
	return out
}

func mustAdd(t testing.TB, player *dbn_replay.Player, tp *tape) int {
	t.Helper()
	index, err := player.Add(tp.open)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	return index
}

const s = time.Second

func TestPollDeliversWhatIsDueInTimeOrder(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	a := mustAdd(t, player, newTape(trade(1, 1*s, 1), trade(1, 4*s, 4), trade(1, 9*s, 9)))
	b := mustAdd(t, player, newTape(trade(2, 2*s, 2), trade(2, 3*s, 3)))
	if a != 0 || b != 1 {
		t.Fatalf("source indexes %d and %d", a, b)
	}

	// Nothing is due before the first record.
	if got, batch := poll(t, player, 0, 100); len(got) != 0 || batch.Records != 0 || batch.Behind != 0 || batch.Done {
		t.Fatalf("at the start: %v, %+v", got, batch)
	}
	// A record at exactly the time asked for is due.
	got, batch := poll(t, player, 3*s, 100)
	want := []seen{{1, 0, 1 * s, 0, false}, {2, 1, 2 * s, 0, false}, {3, 1, 3 * s, 0, false}}
	if !reflect.DeepEqual(got, want) || batch.Records != 3 || batch.Behind != 0 || batch.Done {
		t.Fatalf("up to 3 s:\n got %+v, %+v\nwant %+v", got, batch, want)
	}
	// Asking again for the same time gives nothing twice.
	if got, _ := poll(t, player, 3*s, 100); len(got) != 0 {
		t.Fatalf("a second poll for the same time gave %v", got)
	}
	got, batch = poll(t, player, 60*s, 100)
	if !reflect.DeepEqual(sequences(got), []uint32{4, 9}) || !batch.Done {
		t.Fatalf("to the end: %v, %+v", sequences(got), batch)
	}
	if got, batch := poll(t, player, 600*s, 100); len(got) != 0 || !batch.Done {
		t.Fatalf("after the end: %v, %+v", got, batch)
	}
}

func TestPollStopsAtItsLimitAndSaysHowFarBehindItIs(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	var records [][]byte
	for i := 1; i <= 10; i++ {
		records = append(records, trade(1, time.Duration(i)*s, uint32(i)))
	}
	mustAdd(t, player, newTape(records...))

	// Ten records are due and the frame takes three.
	got, batch := poll(t, player, 10*s, 3)
	if !reflect.DeepEqual(sequences(got), []uint32{1, 2, 3}) || batch.Records != 3 {
		t.Fatalf("first frame: %v, %+v", sequences(got), batch)
	}
	// The next record is at 4 s and the clock is at 10 s.
	if batch.Behind != uint64(6*s) || batch.Done {
		t.Fatalf("behind by %v, want 6 s", time.Duration(batch.Behind))
	}
	got, batch = poll(t, player, 10*s, 3)
	if !reflect.DeepEqual(sequences(got), []uint32{4, 5, 6}) || batch.Behind != uint64(3*s) {
		t.Fatalf("second frame: %v, behind %v", sequences(got), time.Duration(batch.Behind))
	}
	got, batch = poll(t, player, 10*s, 100)
	if !reflect.DeepEqual(sequences(got), []uint32{7, 8, 9, 10}) || batch.Behind != 0 || !batch.Done {
		t.Fatalf("third frame: %v, %+v", sequences(got), batch)
	}
}

func TestSeekForwardMarksWhatIsPassedOver(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	tp := newTape(trade(1, 1*s, 1), trade(1, 2*s, 2), trade(1, 5*s, 5), trade(1, 6*s, 6))
	mustAdd(t, player, tp)
	poll(t, player, 1*s, 100)

	if err := player.Seek(start + uint64(5*s)); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	// Records before the new time still come, marked, so that a book can
	// be brought up to date. The one at the new time is not marked.
	got, _ := poll(t, player, 6*s, 100)
	want := []seen{{2, 0, 2 * s, 0, true}, {5, 0, 5 * s, 0, false}, {6, 0, 6 * s, 0, false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after a seek forward:\n got %+v\nwant %+v", got, want)
	}
	if tp.opens != 1 {
		t.Errorf("a seek forward opened the stream %d times", tp.opens)
	}
}

func TestSeekBackStartsTheStreamsOver(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	tp := newTape(trade(1, 1*s, 1), trade(1, 2*s, 2), trade(1, 5*s, 5), trade(1, 6*s, 6))
	mustAdd(t, player, tp)
	if got, batch := poll(t, player, 60*s, 100); len(got) != 4 || !batch.Done {
		t.Fatalf("to the end: %v", sequences(got))
	}

	if err := player.Seek(start + uint64(4*s)); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if tp.opens != 2 || tp.closes != 1 {
		t.Errorf("after a seek back the stream was opened %d times and closed %d", tp.opens, tp.closes)
	}
	// Going back is not instant: the frame's limit applies to catching up.
	got, batch := poll(t, player, 4*s, 1)
	if !reflect.DeepEqual(got, []seen{{1, 0, 1 * s, 0, true}}) || batch.Behind != uint64(2*s) || batch.Done {
		t.Fatalf("first frame after a seek back: %+v, %+v", got, batch)
	}
	got, batch = poll(t, player, 5*s, 100)
	want := []seen{{2, 0, 2 * s, 0, true}, {5, 0, 5 * s, 0, false}}
	if !reflect.DeepEqual(got, want) || batch.Done {
		t.Fatalf("second frame after a seek back:\n got %+v\nwant %+v", got, want)
	}
}

func TestLoopStartsAgainWithTimeCarriedForward(t *testing.T) {
	// A ten-second window. One record is before it and one after.
	tp := newTape(
		trade(1, -3600*s, 100), // long before: the state a book starts from
		trade(1, 2*s, 2),
		trade(1, 7*s, 7),
		trade(1, 10*s, 10), // the window's end, which is outside it
	)
	original := bytes.Clone(tp.records[1])
	player := dbn_replay.NewPlayer(dbn_replay.Options{LoopStart: start, LoopEnd: start + uint64(10*s)})
	mustAdd(t, player, tp)

	got, batch := poll(t, player, 9*s, 100)
	want := []seen{{100, 0, -3600 * s, 0, true}, {2, 0, 2 * s, 0, false}, {7, 0, 7 * s, 0, false}}
	if !reflect.DeepEqual(got, want) || batch.Done || batch.Pass != 0 {
		t.Fatalf("the first pass:\n got %+v, %+v\nwant %+v", got, batch, want)
	}

	// Past the end of the window the streams start again, ten seconds on.
	// The record from before the window comes again, marked, and the one at
	// the window's end never comes.
	var raws [][]byte
	var offsets, dataTimes []uint64
	batch, err := player.Poll(start+uint64(18*s), 100, func(rec *dbn_replay.Record) error {
		got = append(got, seen{sequenceOf(rec.Raw), rec.Source, time.Duration(int64(rec.Ts) - int64(start)), rec.Pass, rec.Preroll})
		raws = append(raws, bytes.Clone(rec.Raw))
		offsets = append(offsets, rec.Offset)
		dataTimes = append(dataTimes, rec.DataTs())
		return nil
	})
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	want = append(want, seen{100, 0, -3590 * s, 1, true}, seen{2, 0, 12 * s, 1, false}, seen{7, 0, 17 * s, 1, false})
	if !reflect.DeepEqual(got, want) || batch.Pass != 1 || batch.Done {
		t.Fatalf("the second pass:\n got %+v, %+v\nwant %+v", got, batch, want)
	}
	// The record's own timestamps are carried forward with it.
	if ts := dbn.RecordIndexTs(raws[1]); ts != start+uint64(12*s) {
		t.Errorf("the replayed record's ts_recv is %v from the start, want 12 s", time.Duration(int64(ts)-int64(start)))
	}
	if ts := binary.LittleEndian.Uint64(raws[1][8:]); ts != start+uint64(12*s)-1000 {
		t.Errorf("the replayed record's ts_event was not carried forward")
	}
	// And the time it was recorded at can be had back, to resolve a symbol.
	if offsets[1] != uint64(10*s) || dataTimes[1] != start+uint64(2*s) {
		t.Errorf("offset %v and data time %v from the start", time.Duration(offsets[1]), time.Duration(int64(dataTimes[1])-int64(start)))
	}
	// The stream's own bytes are not written to.
	if !bytes.Equal(tp.records[1], original) {
		t.Error("looping changed the stream's records")
	}
	if tp.opens != 2 {
		t.Errorf("two passes opened the stream %d times", tp.opens)
	}
}

func TestLoopDoesNotRunAheadOfTheClock(t *testing.T) {
	tp := newTape(trade(1, 2*s, 2))
	player := dbn_replay.NewPlayer(dbn_replay.Options{LoopStart: start, LoopEnd: start + uint64(10*s)})
	mustAdd(t, player, tp)
	// At 9.9 s the first pass is spent, and the second has not begun.
	got, batch := poll(t, player, 9900*time.Millisecond, 100)
	if len(got) != 1 || batch.Pass != 0 || tp.opens != 1 {
		t.Fatalf("before the window's end: %v, %+v, %d opens", got, batch, tp.opens)
	}
	got, batch = poll(t, player, 10*s, 100)
	if len(got) != 0 || batch.Pass != 1 || tp.opens != 2 {
		t.Fatalf("at the window's end: %v, %+v, %d opens", got, batch, tp.opens)
	}
}

func TestLoopIsBoundedHoweverFarTheClockJumps(t *testing.T) {
	// A stream with nothing in the window, and a clock a day ahead: 8,640
	// passes are due. One call does a bounded amount of work.
	tp := newTape(trade(1, -5*s, 1))
	player := dbn_replay.NewPlayer(dbn_replay.Options{LoopStart: start, LoopEnd: start + uint64(10*s)})
	mustAdd(t, player, tp)
	got, batch := poll(t, player, 24*time.Hour, 50)
	if len(got) > 50 || tp.opens > 51 {
		t.Fatalf("one call delivered %d records and opened the stream %d times with a limit of 50", len(got), tp.opens)
	}
	if batch.Behind == 0 || batch.Done {
		t.Fatalf("a call that stopped early says it is caught up: %+v", batch)
	}
	// Seek goes straight to the pass that holds the time.
	if err := player.Seek(start + uint64(24*time.Hour)); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	opens := tp.opens
	got, batch = poll(t, player, 24*time.Hour, 50)
	if batch.Pass != 8640 || tp.opens != opens || batch.Behind != 0 {
		t.Fatalf("after Seek: pass %d, %d more opens, behind %v", batch.Pass, tp.opens-opens, time.Duration(batch.Behind))
	}
	if len(got) != 1 || !got[0].Preroll || got[0].Pass != 8640 {
		t.Fatalf("after Seek: %+v", got)
	}
}

func TestSeekWithinALoopedPass(t *testing.T) {
	tp := newTape(trade(1, 2*s, 2), trade(1, 7*s, 7))
	player := dbn_replay.NewPlayer(dbn_replay.Options{LoopStart: start, LoopEnd: start + uint64(10*s)})
	mustAdd(t, player, tp)
	poll(t, player, 13*s, 100) // into the second pass, past its first record

	// Back within the same pass: the streams start over, at this pass.
	if err := player.Seek(start + uint64(11*s)); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	got, _ := poll(t, player, 19*s, 100)
	want := []seen{{2, 0, 12 * s, 1, false}, {7, 0, 17 * s, 1, false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after a seek back within a pass:\n got %+v\nwant %+v", got, want)
	}
	// Before the window altogether is the first pass.
	if err := player.Seek(start - uint64(time.Hour)); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if got, batch := poll(t, player, 2*s, 100); batch.Pass != 0 || !reflect.DeepEqual(got, []seen{{2, 0, 2 * s, 0, false}}) {
		t.Fatalf("after a seek to before the window: %+v, %+v", got, batch)
	}
}

func TestPlayerOrdersAsAsked(t *testing.T) {
	// A one-minute bar that starts at the window's start, and a trade
	// inside its minute.
	bar := make([]byte, dbn.OhlcvMsg_Size)
	bar[0], bar[1] = dbn.OhlcvMsg_Size/4, byte(dbn.RType_Ohlcv1M)
	binary.LittleEndian.PutUint64(bar[8:], start)
	binary.LittleEndian.PutUint32(bar[44:], 99)

	player := dbn_replay.NewPlayer(dbn_replay.Options{Order: dbn.MergeOrder{BarsAtClose: true}})
	mustAdd(t, player, newTape(bar))
	mustAdd(t, player, newTape(trade(1, 30*s, 1)))
	if got, _ := poll(t, player, 59*s, 100); !reflect.DeepEqual(sequences(got), []uint32{1}) {
		t.Fatalf("before the bar closes: %v", sequences(got))
	}
	got, _ := poll(t, player, 60*s, 100)
	if !reflect.DeepEqual(got, []seen{{99, 0, 60 * s, 0, false}}) {
		t.Fatalf("when the bar closes: %+v", got)
	}
}

func TestPlayerReportsFailures(t *testing.T) {
	// A stream that cannot be opened is refused when it is added.
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	broken := &tape{openErr: errors.New("no such file")}
	if _, err := player.Add(broken.open); err == nil {
		t.Error("a stream that cannot be opened was added")
	}
	if _, err := player.Add(nil); err == nil {
		t.Error("a nil opener was added")
	}

	// One that breaks part way stops the replay with its error.
	tp := newTape(trade(1, 1*s, 1), trade(1, 2*s, 2), trade(1, 3*s, 3))
	tp.failAt = 2
	mustAdd(t, player, tp)
	var got []uint32
	_, err := player.Poll(start+uint64(60*s), 100, func(rec *dbn_replay.Record) error {
		got = append(got, sequenceOf(rec.Raw))
		return nil
	})
	if err == nil || len(got) > 2 {
		t.Fatalf("a stream broke and Poll returned %v after %v", err, got)
	}
	// That is the end of the Player: a stream that broke would break again
	// at the same place, so neither Seek nor Poll goes on from it.
	opens := tp.opens
	if seekErr := player.Seek(start); seekErr == nil || seekErr.Error() != err.Error() {
		t.Errorf("Seek after a stream broke: %v, want %v", seekErr, err)
	}
	if _, pollErr := player.Poll(start+uint64(60*s), 100, func(*dbn_replay.Record) error { return nil }); pollErr == nil || pollErr.Error() != err.Error() {
		t.Errorf("Poll after a stream broke: %v, want %v", pollErr, err)
	}
	if tp.opens != opens {
		t.Errorf("the broken stream was opened again")
	}

	// The caller's own error stops the call and is returned as it is.
	player = dbn_replay.NewPlayer(dbn_replay.Options{})
	mustAdd(t, player, newTape(trade(1, 1*s, 1), trade(1, 2*s, 2)))
	stop := errors.New("stop")
	calls := 0
	batch, err := player.Poll(start+uint64(60*s), 100, func(*dbn_replay.Record) error { calls++; return stop })
	if !errors.Is(err, stop) || calls != 1 || batch.Records != 1 {
		t.Fatalf("the visitor's error: %v after %d calls, %+v", err, calls, batch)
	}
	// The record it stopped on was delivered; the next call goes on from there.
	if got, _ := poll(t, player, 60*s, 100); !reflect.DeepEqual(sequences(got), []uint32{2}) {
		t.Fatalf("after the visitor's error: %v", sequences(got))
	}

	// A stream that cannot be reopened fails the seek back.
	tp = newTape(trade(1, 1*s, 1))
	player = dbn_replay.NewPlayer(dbn_replay.Options{})
	mustAdd(t, player, tp)
	poll(t, player, 60*s, 100)
	tp.openErr = errors.New("the file went away")
	if err := player.Seek(start); err == nil {
		t.Error("a seek back that could not reopen its stream succeeded")
	}

	// A window that ends before it starts is not a loop.
	if _, err := dbn_replay.NewPlayer(dbn_replay.Options{LoopStart: 10, LoopEnd: 5}).Add(newTape().open); err == nil {
		t.Error("a player with a backwards loop window took a stream")
	}
}

func TestCloseClosesTheStreams(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	a, b := newTape(trade(1, 1*s, 1)), newTape(trade(2, 2*s, 2))
	mustAdd(t, player, a)
	mustAdd(t, player, b)
	if err := player.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if a.closes != 1 || b.closes != 1 {
		t.Errorf("streams closed %d and %d times", a.closes, b.closes)
	}
	if err := player.Close(); err != nil || a.closes != 1 {
		t.Errorf("a second Close: %v, %d closes", err, a.closes)
	}
	if _, err := player.Poll(start, 10, func(*dbn_replay.Record) error { return nil }); err == nil {
		t.Error("Poll on a closed player succeeded")
	}
}

func TestAStreamCanBeAddedPartWay(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	mustAdd(t, player, newTape(trade(1, 1*s, 1), trade(1, 5*s, 5)))
	poll(t, player, 2*s, 100)
	// A chart is opened for another instrument. Its stream is at its start:
	// what is behind the clock comes at once, marked.
	mustAdd(t, player, newTape(trade(2, 1*s, 11), trade(2, 4*s, 14)))
	got, _ := poll(t, player, 5*s, 100)
	want := []seen{{11, 1, 1 * s, 0, true}, {14, 1, 4 * s, 0, false}, {5, 0, 5 * s, 0, false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after adding a stream part way:\n got %+v\nwant %+v", got, want)
	}
}

func TestAStreamAddedAfterASeekBackIsMarkedFromWhereThePlayerIs(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	mustAdd(t, player, newTape(trade(1, 1*s, 1), trade(1, 50*s, 50)))
	poll(t, player, 60*s, 100)
	if err := player.Seek(start); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	poll(t, player, 5*s, 100)
	// The player is at 5 s now, not at the 60 s it once reached. Of a stream
	// added here, only what is before 5 s is from before.
	mustAdd(t, player, newTape(trade(2, 2*s, 12), trade(2, 20*s, 30)))
	got, _ := poll(t, player, 30*s, 100)
	want := []seen{{12, 1, 2 * s, 0, true}, {30, 1, 20 * s, 0, false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("a stream added after a seek back:\n got %+v\nwant %+v", got, want)
	}
}

func TestSeekBackAlwaysStartsTheStreamsOver(t *testing.T) {
	// Whatever a caller built from the records has to be thrown away when it
	// goes back, so going back always gives it everything again.
	for name, tc := range map[string]struct {
		pollTo, seekTo time.Duration
		want           []seen
	}{
		// Back into a gap with no records in it.
		"into a quiet gap": {8 * s, 5 * s, []seen{{1, 0, 1 * s, 0, true}}},
		// Back to exactly the last record delivered: it is news again.
		"onto the last record": {1500 * time.Millisecond, 1 * s, []seen{{1, 0, 1 * s, 0, false}}},
		// To the time the player is at, with that record delivered.
		"onto the present": {1 * s, 1 * s, []seen{{1, 0, 1 * s, 0, false}}},
	} {
		tp := newTape(trade(1, 1*s, 1), trade(1, 10*s, 10))
		player := dbn_replay.NewPlayer(dbn_replay.Options{})
		mustAdd(t, player, tp)
		_, before := poll(t, player, tc.pollTo, 100)
		if err := player.Seek(start + uint64(tc.seekTo)); err != nil {
			t.Fatalf("%s: Seek: %v", name, err)
		}
		if tp.opens != 2 {
			t.Errorf("%s: the stream was opened %d times", name, tp.opens)
		}
		got, after := poll(t, player, tc.seekTo, 100)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, tc.want)
		}
		// The caller is told the streams started over.
		if before.Starts != 1 || after.Starts != 2 {
			t.Errorf("%s: starts %d before and %d after", name, before.Starts, after.Starts)
		}
	}

	// Going forward does not start them over, and says so.
	tp := newTape(trade(1, 1*s, 1), trade(1, 10*s, 10))
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	mustAdd(t, player, tp)
	poll(t, player, 2*s, 100)
	if err := player.Seek(start + uint64(20*s)); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	var starts []int
	batch, err := player.Poll(start+uint64(20*s), 100, func(rec *dbn_replay.Record) error {
		starts = append(starts, rec.Starts)
		return nil
	})
	if err != nil || tp.opens != 1 || batch.Starts != 1 || !reflect.DeepEqual(starts, []int{1}) {
		t.Errorf("a seek forward: %d opens, starts %d, records' starts %v, error %v", tp.opens, batch.Starts, starts, err)
	}
}

func TestStartsCountsEveryLoopPassToo(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{LoopStart: start, LoopEnd: start + uint64(10*s)})
	mustAdd(t, player, newTape(trade(1, 2*s, 2)))
	var starts []int
	batch, err := player.Poll(start+uint64(25*s), 100, func(rec *dbn_replay.Record) error {
		starts = append(starts, rec.Starts)
		return nil
	})
	if err != nil || !reflect.DeepEqual(starts, []int{1, 2, 3}) || batch.Starts != 3 || batch.Pass != 2 {
		t.Fatalf("starts %v, batch %+v, error %v", starts, batch, err)
	}
}

func TestTheLastBarOfALoopWindowIsPlayed(t *testing.T) {
	// One-second bars, ordered by their close, in a ten-second loop. The bar
	// of the last second closes at the window's end and belongs to it. The
	// bar of the second before the window closes at its start and does not.
	bar := func(offset time.Duration, sequence uint32) []byte {
		rec := make([]byte, dbn.OhlcvMsg_Size)
		rec[0], rec[1] = dbn.OhlcvMsg_Size/4, byte(dbn.RType_Ohlcv1S)
		binary.LittleEndian.PutUint64(rec[8:], uint64(int64(start)+int64(offset)))
		binary.LittleEndian.PutUint32(rec[44:], sequence)
		return rec
	}
	player := dbn_replay.NewPlayer(dbn_replay.Options{
		Order:     dbn.MergeOrder{BarsAtClose: true},
		LoopStart: start, LoopEnd: start + uint64(10*s),
	})
	mustAdd(t, player, newTape(bar(-1*s, 100), bar(0, 1), bar(9*s, 9), bar(10*s, 10)))
	mustAdd(t, player, newTape(trade(1, 9500*time.Millisecond, 50)))

	got, _ := poll(t, player, 20*s, 100)
	want := []seen{
		{100, 0, 0, 0, true}, // closes at the window's start: from before it
		{1, 0, 1 * s, 0, false},
		{50, 1, 9500 * time.Millisecond, 0, false},
		{9, 0, 10 * s, 0, false}, // closes at the window's end: the last of it
		{100, 0, 10 * s, 1, true},
		{1, 0, 11 * s, 1, false},
		{50, 1, 19500 * time.Millisecond, 1, false},
		{9, 0, 20 * s, 1, false},
		{100, 0, 20 * s, 2, true}, // and the third pass begins at once
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bars at their close in a loop:\n got %+v\nwant %+v", got, want)
	}
}

func TestSeekMarksABarThatClosesAtTheNewTimeAsFromBefore(t *testing.T) {
	bar := make([]byte, dbn.OhlcvMsg_Size)
	bar[0], bar[1] = dbn.OhlcvMsg_Size/4, byte(dbn.RType_Ohlcv1S)
	binary.LittleEndian.PutUint64(bar[8:], start+uint64(4*s)) // the second from 4 s to 5 s
	binary.LittleEndian.PutUint32(bar[44:], 4)
	player := dbn_replay.NewPlayer(dbn_replay.Options{Order: dbn.MergeOrder{BarsAtClose: true}})
	mustAdd(t, player, newTape(bar))
	mustAdd(t, player, newTape(trade(1, 5*s, 5)))
	if err := player.Seek(start + uint64(5*s)); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	// The bar summarizes what came before 5 s. The trade at 5 s is news.
	got, _ := poll(t, player, 5*s, 100)
	want := []seen{{4, 0, 5 * s, 0, true}, {5, 1, 5 * s, 0, false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after a seek to a bar's close:\n got %+v\nwant %+v", got, want)
	}
}

func TestRecordReadsItsHeader(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	mustAdd(t, player, newTape(trade(7290, 1*s, 1)))
	_, err := player.Poll(start+uint64(s), 10, func(rec *dbn_replay.Record) error {
		if rec.InstrumentID() != 7290 || rec.PublisherID() != 2 || rec.RType() != dbn.RType_Mbp0 {
			t.Errorf("header: instrument %d, publisher %d, type %#x", rec.InstrumentID(), rec.PublisherID(), rec.RType())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
