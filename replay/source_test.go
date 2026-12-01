// Copyright (c) 2026 Neomantra Corp

package dbn_replay_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"reflect"
	"testing"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
	dbn_replay "github.com/NimbleMarkets/dbn-go/replay"
	"github.com/klauspost/compress/zstd"
)

// dbnStream returns a DBN stream of the schema that maps the symbols, each to
// an instrument ID, on 2026-11-20, and holds the records.
func dbnStream(t testing.TB, schema dbn.Schema, symbols map[string]string, records ...[]byte) []byte {
	t.Helper()
	meta := mappedMetadata("XNAS.ITCH", symbols)
	meta.Schema = schema
	meta.Start, meta.End = start, start+uint64(10*time.Second)
	var out bytes.Buffer
	if err := meta.Write(&out); err != nil {
		t.Fatal(err)
	}
	for _, rec := range records {
		out.Write(rec)
	}
	return out.Bytes()
}

func zstdOf(t testing.TB, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	return enc.EncodeAll(data, nil)
}

// closeCounter is a reader that counts how often it is closed.
type closeCounter struct {
	io.Reader
	closes *int
}

func (c closeCounter) Close() error { *c.closes++; return nil }

func TestSourceReadsPlainAndCompressedStreams(t *testing.T) {
	plain := dbnStream(t, dbn.Schema_Trades, map[string]string{"NDAQ": "7290"}, trade(7290, 1*s, 1), trade(7290, 2*s, 2))
	for name, data := range map[string][]byte{"plain": plain, "zstd": zstdOf(t, plain)} {
		closes := 0
		source, err := dbn_replay.NewSource(closeCounter{bytes.NewReader(data), &closes}, dbn.WithZstdMaxWindow(8<<20))
		if err != nil {
			t.Fatalf("%s: NewSource: %v", name, err)
		}
		if source.Metadata().Schema != dbn.Schema_Trades || source.Metadata().Dataset != "XNAS.ITCH" {
			t.Errorf("%s: metadata %+v", name, source.Metadata())
		}
		var got []uint32
		for source.Next() {
			// Exactly the record, not the scanner's larger buffer.
			if len(source.GetLastRecord()) != dbn.Mbp0Msg_Size {
				t.Fatalf("%s: a record of %d bytes", name, len(source.GetLastRecord()))
			}
			got = append(got, sequenceOf(source.GetLastRecord()))
		}
		if !reflect.DeepEqual(got, []uint32{1, 2}) || source.Error() != io.EOF {
			t.Errorf("%s: records %v, error %v", name, got, source.Error())
		}
		source.Close()
		source.Close()
		if closes != 1 {
			t.Errorf("%s: the reader was closed %d times", name, closes)
		}
	}
}

func TestSourceRefusesWhatIsNotDBN(t *testing.T) {
	closes := 0
	if _, err := dbn_replay.NewSource(closeCounter{bytes.NewReader([]byte("not a DBN stream")), &closes}); err == nil {
		t.Error("text was opened as a DBN stream")
	}
	// A reader that was not taken is still the caller's.
	if closes != 0 {
		t.Errorf("a refused reader was closed %d times", closes)
	}
	if _, err := dbn_replay.NewSource(nil); err == nil {
		t.Error("a nil reader was opened")
	}
}

func TestSourceGivesVersion3RecordsFromAnOlderStream(t *testing.T) {
	stat := dbn.StatMsgV2{TsRecv: start + 1, Price: 91_000_000_000, Quantity: 1500, StatType: 7}
	stat.Header = dbn.RHeader{Length: dbn.StatMsgV2_Size / 4, RType: dbn.RType_Statistics, PublisherID: 2, InstrumentID: 7290, TsEvent: start}
	rec, err := binary.Append(nil, binary.LittleEndian, &stat)
	if err != nil {
		t.Fatal(err)
	}
	meta := mappedMetadata("XNAS.ITCH", map[string]string{"NDAQ": "7290"})
	meta.Schema, meta.VersionNum = dbn.Schema_Statistics, dbn.HeaderVersion2
	var data bytes.Buffer
	if err := meta.Write(&data); err != nil {
		t.Fatal(err)
	}
	data.Write(rec)

	source, err := dbn_replay.NewSource(&data)
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	defer source.Close()
	if !source.Next() {
		t.Fatalf("Next: %v", source.Error())
	}
	raw := source.GetLastRecord()
	if len(raw) != dbn.StatMsgV3_Size || int(raw[0])*4 != dbn.StatMsgV3_Size {
		t.Fatalf("the record is %d bytes with a length byte of %d, want version 3's %d", len(raw), raw[0], dbn.StatMsgV3_Size)
	}
	var upgraded dbn.StatMsgV3
	if err := upgraded.Fill_Raw(raw); err != nil {
		t.Fatalf("decoding as version 3: %v", err)
	}
	if upgraded.Quantity != 1500 || upgraded.Price != 91_000_000_000 || upgraded.TsRecv != stat.TsRecv {
		t.Errorf("upgraded record: %+v", upgraded)
	}
}

func TestStreamsReplayFrameByFrame(t *testing.T) {
	bar := func(offset time.Duration) []byte {
		rec := make([]byte, dbn.OhlcvMsg_Size)
		rec[0], rec[1] = dbn.OhlcvMsg_Size/4, byte(dbn.RType_Ohlcv1S)
		binary.LittleEndian.PutUint16(rec[2:], 2)
		binary.LittleEndian.PutUint32(rec[4:], 7290)
		binary.LittleEndian.PutUint64(rec[8:], start+uint64(offset))
		return rec
	}
	bars := zstdOf(t, dbnStream(t, dbn.Schema_Ohlcv1S, map[string]string{"NDAQ": "7290"}, bar(0), bar(1*s), bar(2*s)))
	tape := dbnStream(t, dbn.Schema_Trades, map[string]string{"NDAQ": "7290", "MSFT": "8100"},
		trade(7290, 500*time.Millisecond, 1), trade(8100, 1500*time.Millisecond, 2), trade(7290, 2500*time.Millisecond, 3))
	open := func(data []byte) func() (io.Reader, error) {
		return func() (io.Reader, error) { return bytes.NewReader(data), nil }
	}

	// Bars are ordered by their close, and added first, so each bar comes
	// after the trades of its second.
	player := dbn_replay.NewPlayer(dbn_replay.Options{Order: dbn.MergeOrder{BarsAtClose: true}})
	defer player.Close()
	symbols := dbn_replay.NewSymbols()
	if index, err := player.AddStream(open(bars), symbols); err != nil || index != 0 {
		t.Fatalf("AddStream(bars): %d, %v", index, err)
	}
	if index, err := player.AddStream(open(tape), symbols); err != nil || index != 1 {
		t.Fatalf("AddStream(tape): %d, %v", index, err)
	}

	// Fifty frames a second at normal speed, for three seconds. The caller
	// keeps the time: here it moves on 20 ms a frame.
	type event struct {
		Frame  int
		What   string
		Symbol string
	}
	var got []event
	for frame := 1; frame <= 150; frame++ {
		now := start + uint64(frame)*uint64(20*time.Millisecond)
		_, err := player.Poll(now, 100, func(rec *dbn_replay.Record) error {
			if err := symbols.Observe(rec); err != nil {
				return err
			}
			what := "trade"
			if rec.RType() == dbn.RType_Ohlcv1S {
				what = "bar"
			}
			got = append(got, event{frame, what, symbols.Resolve(rec)})
			return nil
		})
		if err != nil {
			t.Fatalf("frame %d: %v", frame, err)
		}
	}
	// A frame is 20 ms: the trade at 0.5 s is due in frame 25, and the bar of
	// the first second when that second ends, in frame 50.
	want := []event{
		{25, "trade", "NDAQ"}, {50, "bar", "NDAQ"},
		{75, "trade", "MSFT"}, {100, "bar", "NDAQ"},
		{125, "trade", "NDAQ"}, {150, "bar", "NDAQ"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the replay:\n got %+v\nwant %+v", got, want)
	}

	// Going back opens the streams again, from their starts.
	if err := player.Seek(start); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	count := 0
	if _, err := player.Poll(start+uint64(3*s), 100, func(*dbn_replay.Record) error { count++; return nil }); err != nil || count != 6 {
		t.Fatalf("after a seek back: %d records, %v", count, err)
	}
}

func TestAddStreamThatFailsLeavesNothingBehind(t *testing.T) {
	// A stream whose symbol mappings cannot be used: its interval ends
	// before it starts. AddStream fails, and the stream must not be left
	// open and playing in the Player.
	meta := mappedMetadata("XNAS.ITCH", map[string]string{"NDAQ": "7290"})
	meta.Mappings[0].Intervals[0].StartDate, meta.Mappings[0].Intervals[0].EndDate = 20261121, 20261120
	var data bytes.Buffer
	if err := meta.Write(&data); err != nil {
		t.Fatal(err)
	}
	data.Write(trade(7290, 1*s, 1))

	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	defer player.Close()
	closes, opens := 0, 0
	index, err := player.AddStream(func() (io.Reader, error) {
		opens++
		return closeCounter{bytes.NewReader(data.Bytes()), &closes}, nil
	}, dbn_replay.NewSymbols())
	if err == nil {
		t.Fatal("a stream with unusable symbol mappings was added")
	}
	if index != -1 || opens != closes {
		t.Errorf("index %d, opened %d times and closed %d", index, opens, closes)
	}
	// Nothing of it plays, and the next stream takes the first index.
	if got, batch := poll(t, player, 60*s, 100); len(got) != 0 || !batch.Done {
		t.Errorf("the refused stream played: %v, %+v", got, batch)
	}
	good := dbnStream(t, dbn.Schema_Trades, map[string]string{"NDAQ": "7290"}, trade(7290, 2*s, 2))
	if index, err := player.AddStream(func() (io.Reader, error) { return bytes.NewReader(good), nil }, dbn_replay.NewSymbols()); err != nil || index != 0 {
		t.Errorf("the next stream: index %d, %v", index, err)
	}
}

func TestAddStreamRefusesWhatItCannotOpen(t *testing.T) {
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	defer player.Close()
	if _, err := player.AddStream(nil, nil); err == nil {
		t.Error("a nil opener was added")
	}
	closes := 0
	if _, err := player.AddStream(func() (io.Reader, error) {
		return closeCounter{bytes.NewReader([]byte("not DBN")), &closes}, nil
	}, nil); err == nil || closes != 1 {
		t.Errorf("a stream that is not DBN: error %v, closed %d times", err, closes)
	}
}
