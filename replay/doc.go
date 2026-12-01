// Copyright (c) 2026 Neomantra Corp

// Package dbn_replay plays recorded DBN back in time order for a program that
// draws it frame by frame.
//
// The caller keeps the time. Each frame it says what the data time now is, a
// timestamp in nanoseconds since the UNIX epoch, and takes the records that
// are due. How wall time becomes data time, at what speed, and whether it is
// paused, are the caller's.
//
//   - A Player merges several record streams in time order and hands out, on
//     each call, the records that are due, up to a limit. It can go back, and
//     it can loop.
//   - Symbols resolves instrument IDs to symbols for each stream.
//   - A Source reads one DBN stream, plain or zstd, from any io.Reader.
//
// Setting up from DBN held in memory, and then one frame of a program:
//
//	player := dbn_replay.NewPlayer(dbn_replay.Options{})
//	symbols := dbn_replay.NewSymbols()
//	tape, err := player.AddStream(func() (io.Reader, error) {
//	    return bytes.NewReader(tradesFile), nil // plain or zstd DBN
//	}, symbols)
//
//	batch, err := player.Poll(now, 5000, func(rec *dbn_replay.Record) error {
//	    if err := symbols.Observe(rec); err != nil {
//	        return err
//	    }
//	    symbol := symbols.Resolve(rec)
//	    // draw, or update a book
//	    return nil
//	})
//
// InstrumentFromDefinition reads what a definition record says about an
// instrument, or an option contract, with a plain form of it for display.
//
// The package is plain Go. It starts no goroutine and never reads the wall
// clock, so it behaves the same natively and as WebAssembly, and a test of it
// is exact.
package dbn_replay
