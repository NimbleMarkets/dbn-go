// Copyright (c) 2026 Neomantra Corp

package dbn_replay

import (
	"fmt"
	"io"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// Source is a DBN stream open for reading from its start: a file, embedded
// bytes, or anything else that is an io.Reader, plain or zstd-compressed. It
// is a dbn.RecordSource, so it can be given to a Player or a
// dbn.TemporalMerger.
//
// Its records are in DBN version 3 layout whatever version the stream is, so
// one decoder serves every stream. It starts no goroutine: a compressed
// stream is decompressed inside Next.
type Source struct {
	scanner  *dbn.DbnScanner
	meta     *dbn.Metadata
	reader   io.Closer
	stored   io.Reader
	record   []byte // the record Next found
	upgraded []byte // scratch for bringing an older record to version 3
	err      error
}

// NewSource opens a DBN stream and reads its metadata. zstd is detected by its
// magic number, as dbn.MakeCompressedReaderFrom does, and opts are passed to
// it: dbn.WithZstdMaxWindow bounds the memory a stream can ask for.
//
// It fails when r does not start with DBN metadata, and r is then still the
// caller's to close. Close the source when done with it; that also closes r
// when r has a Close method.
func NewSource(r io.Reader, opts ...dbn.CompressedReaderOption) (*Source, error) {
	if r == nil {
		return nil, fmt.Errorf("replay: no reader")
	}
	reader := dbn.MakeCompressedReaderFrom(r, opts...)
	source := &Source{scanner: dbn.NewDbnScanner(reader), reader: reader, stored: r}
	meta, err := source.scanner.Metadata()
	if err != nil {
		// r stays the caller's to close: it was not taken.
		_ = reader.Close()
		return nil, fmt.Errorf("replay: reading the stream's metadata: %w", err)
	}
	source.meta = meta
	return source, nil
}

// Metadata returns the stream's DBN metadata, which holds its symbol mappings.
func (s *Source) Metadata() *dbn.Metadata { return s.meta }

// Scanner returns the scanner reading the stream, for decoding the record
// that Next found: dbn.DbnScannerDecode, or its DecodeInstrumentDefMsg and
// DecodeStatMsg methods, which upgrade an older DBN version's record.
func (s *Source) Scanner() *dbn.DbnScanner { return s.scanner }

// Next advances to the next record. It returns false at the end of the stream
// or on an error; see Error.
func (s *Source) Next() bool {
	if s.err != nil || !s.scanner.Next() {
		return false
	}
	if s.meta.VersionNum >= dbn.HeaderVersion3 && s.meta.TsOut == 0 {
		s.record = s.scanner.GetLastRecord()[:s.scanner.GetLastSize()]
		return true
	}
	// An older stream's record is brought to version 3 layout, in a buffer
	// kept between records.
	upgraded, err := s.scanner.LastRecordV3(s.upgraded[:0])
	if err != nil {
		s.err = err
		return false
	}
	s.upgraded, s.record = upgraded, upgraded
	return true
}

// GetLastRecord returns exactly the bytes of the record Next found, in DBN
// version 3 layout. They are valid until the next call to Next.
//
// Trades, quotes, book updates and bars are laid out the same in every DBN
// version; statistics, definitions and symbol mappings from an older stream
// are re-encoded here. A version 1 definition cannot be, and stops the source
// with dbn.ErrUnsupportedV1Definition.
func (s *Source) GetLastRecord() []byte { return s.record }

// Error returns io.EOF at a clean end of the stream, the error that stopped
// Next, or nil.
func (s *Source) Error() error {
	if s.err != nil {
		return s.err
	}
	return s.scanner.Error()
}

// Close releases the stream, and closes the reader it was opened on when that
// has a Close method. It is safe to call more than once.
func (s *Source) Close() error {
	if s.reader == nil {
		return nil
	}
	_ = s.reader.Close() // the decompressor holds nothing to flush
	s.reader = nil
	if closer, ok := s.stored.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// AddStream adds a DBN stream to the replay and returns its index. open is
// called now, and again each time the Player starts the stream over, and must
// return a reader at the start of the stream each time: open the file again,
// or wrap the same bytes in a new bytes.Reader. When symbols is not nil it is
// given the stream's symbol mappings under the index returned.
//
// A stream that cannot be opened, or whose symbol mappings cannot be used, is
// not added: AddStream returns -1 and an error, and leaves nothing open.
func (p *Player) AddStream(open func() (io.Reader, error), symbols *Symbols, opts ...dbn.CompressedReaderOption) (int, error) {
	if open == nil {
		return -1, fmt.Errorf("replay: a nil opener")
	}
	if err := p.usable(); err != nil {
		return -1, err
	}
	openSource := func() (*Source, error) {
		reader, err := open()
		if err != nil {
			return nil, err
		}
		source, err := NewSource(reader, opts...)
		if err != nil {
			if closer, ok := reader.(io.Closer); ok {
				_ = closer.Close()
			}
			return nil, err
		}
		return source, nil
	}

	// Everything that can fail is done before the Player takes the stream,
	// so a stream that is refused is not left open and playing.
	first, err := openSource()
	if err != nil {
		return -1, err
	}
	var mappings *dbn.TsSymbolMap
	if symbols != nil {
		mappings = dbn.NewTsSymbolMap()
		if err := mappings.FillFromMetadata(first.Metadata()); err != nil {
			_ = first.Close()
			return -1, fmt.Errorf("replay: the stream's symbol mappings: %w", err)
		}
	}
	index, err := p.Add(func() (dbn.RecordSource, error) {
		// The stream opened above is the first; after it, open again.
		if source := first; source != nil {
			first = nil
			return source, nil
		}
		source, err := openSource()
		if err != nil {
			return nil, err
		}
		return source, nil
	})
	if err != nil {
		if first != nil {
			_ = first.Close()
		}
		return -1, err
	}
	if symbols != nil {
		symbols.setMetadata(index, mappings)
	}
	return index, nil
}
