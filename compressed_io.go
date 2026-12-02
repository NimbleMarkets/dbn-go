// Copyright (c) 2025 Neomantra Corp
// Reader/Writer Compression helpers
//
// Adapted from Neomantra's Gist, but simplified to only support zstd.:
//
// https://gist.github.com/neomantra/691a6028cdf2ac3fc6ec97d00e8ea802
//

package dbn

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strings"

	"github.com/klauspost/compress/zstd"
)

///////////////////////////////////////////////////////////////////////////////

// Returns an io.Writer for the given filename, or os.Stdout if filename is "-".  Also returns a closing function to defer and any error.
// If the filename ends in ".zst" or ".zstd", or if useZstd is true, the writer will zstd-compress the output.
func MakeCompressedWriter(filename string, useZstd bool) (io.Writer, func(), error) {
	var writer io.Writer
	var closer io.Closer
	fileCloser := func() {
		if closer != nil {
			closer.Close()
		}
	}
	if filename != "-" {
		if file, err := os.Create(filename); err == nil {
			writer, closer = file, file
		} else {
			return nil, nil, err
		}
	} else {
		writer, closer = os.Stdout, nil
	}

	if useZstd || strings.HasSuffix(filename, ".zst") || strings.HasSuffix(filename, ".zstd") {
		zstdWriter, err := zstd.NewWriter(writer)
		if err != nil {
			fileCloser()
			return nil, nil, err
		}
		zstdCloser := func() {
			zstdWriter.Close()
			fileCloser()
		}
		return zstdWriter, zstdCloser, nil
	} else {
		return writer, fileCloser, nil
	}
}

///////////////////////////////////////////////////////////////////////////////

// Returns a io.Reader for the given filename, or os.Stdin if filename is "-". Also returns a closing function to defer.
// For os.Stdin the closer leaves standard input open.
// If the filename ends in ".zst" or ".zstd", or if useZstd is true, the reader will zstd-decompress the input.
//
// A zstd reader decodes ahead of the caller in goroutines of its own. The closer ends them,
// so close the reader also when you stop reading before the end.
func MakeCompressedReader(filename string, useZstd bool) (io.Reader, io.Closer, error) {
	source, closer := os.Stdin, io.NopCloser(os.Stdin)
	if filename != "-" {
		file, err := os.Open(filename)
		if err != nil {
			return nil, nil, err
		}
		source, closer = file, file
	}
	if !useZstd && !strings.HasSuffix(filename, ".zst") && !strings.HasSuffix(filename, ".zstd") {
		return source, closer, nil
	}

	decoder, err := zstd.NewReader(source)
	if err != nil {
		closer.Close() // clean up file
		return nil, nil, err
	}
	info, err := source.Stat()
	return decoder, &zstdSourceCloser{
		decoder: decoder,
		source:  closer,
		waits:   err != nil || !info.Mode().IsRegular(),
	}, nil
}

// zstdSourceCloser closes a zstd decoder and what it reads.
type zstdSourceCloser struct {
	decoder *zstd.Decoder
	source  io.Closer
	waits   bool // a read of the source can wait for input: it is not a regular file
}

// Close ends the decoder and closes its source. It does not wait for input.
//
// The decoder reads ahead, and closing it waits for the read it is in. A
// regular file answers that read at once. A pipe, a named pipe or a terminal
// can have nothing to give for as long as the program runs, and closing a file
// does not always end a read of it. So there the decoder is left to end when
// its read does: when the source next gives something, or ends.
func (c *zstdSourceCloser) Close() error {
	if !c.waits {
		c.decoder.Close()
		return c.source.Close()
	}
	err := c.source.Close() // where it can, this ends the read
	go c.decoder.Close()
	return err
}

///////////////////////////////////////////////////////////////////////////////

// zstdMagic is the first four bytes of a zstd frame.
var zstdMagic = [4]byte{0x28, 0xB5, 0x2F, 0xFD}

// isZstdMagic reports whether b begins a zstd stream: a zstd frame, or one of
// the sixteen skippable frames (magic 0x184D2A50 to 0x184D2A5F, little-endian)
// that may precede it.
func isZstdMagic(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	if [4]byte(b[:4]) == zstdMagic {
		return true
	}
	return b[0]&0xF0 == 0x50 && b[1] == 0x2A && b[2] == 0x4D && b[3] == 0x18
}

// MakeCompressedReaderFrom returns a reader of the bytes of r, decompressed
// when r holds a zstd stream. It tells by the stream's first four bytes, on
// the first Read, so it needs no file name and no file system: r can be bytes
// in memory, an embedded file, or a network body.
//
// Decompression runs inside the caller's Read and starts no goroutines, so it
// behaves the same on a single-threaded host such as WebAssembly.
//
// A zstd stream may declare a window of up to DefaultZstdMaxWindow bytes; see
// WithZstdMaxWindow.
//
// Close releases the decompressor. It does not close r, which the caller owns.
func MakeCompressedReaderFrom(r io.Reader, opts ...CompressedReaderOption) io.ReadCloser {
	d := &detectingReader{src: bufio.NewReader(r), maxWindow: DefaultZstdMaxWindow}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

// DefaultZstdMaxWindow is the largest zstd window MakeCompressedReaderFrom
// accepts unless told otherwise: 128 MB, the most the zstd tool itself decodes
// without being asked. Every compression level and plain --long fit in it.
const DefaultZstdMaxWindow = 1 << 27

// CompressedReaderOption changes how MakeCompressedReaderFrom reads.
type CompressedReaderOption func(*detectingReader)

// WithZstdMaxWindow sets the largest zstd window, in bytes, the reader will
// decode. A stream that declares a larger one fails with
// zstd.ErrWindowSizeExceeded on Read.
//
// A decoder allocates the window a stream declares before it decodes anything,
// so a few bytes of hostile or damaged input can ask for all of it. A host
// short of memory, such as a browser tab, should set this to the window its
// own files were compressed with. The limit must be at least 1 KB.
func WithZstdMaxWindow(bytes uint64) CompressedReaderOption {
	return func(d *detectingReader) { d.maxWindow = bytes }
}

// detectingReader is the reader MakeCompressedReaderFrom returns.
type detectingReader struct {
	maxWindow uint64
	src       *bufio.Reader
	dec       *zstd.Decoder // set when the stream is zstd
	r         io.Reader     // what Read reads from; nil until the stream is identified
	closed    bool
}

func (d *detectingReader) Read(p []byte) (int, error) {
	if d.closed {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if d.r == nil {
		if err := d.identify(); err != nil {
			return 0, err
		}
	}
	return d.r.Read(p)
}

// identify looks at the start of the stream and chooses what Read reads from.
func (d *detectingReader) identify() error {
	magic, err := d.src.Peek(len(zstdMagic))
	switch {
	case err == nil && isZstdMagic(magic):
		// A concurrency of one makes the decoder decode in the calling
		// goroutine. Its default starts goroutines that decode ahead.
		dec, err := zstd.NewReader(d.src, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(d.maxWindow))
		if err != nil {
			return err
		}
		d.dec, d.r = dec, dec
	case err == nil || err == io.EOF:
		// Not zstd, or too short to be: hand the bytes through as they are.
		d.r = d.src
	default:
		// The source failed inside the first four bytes. Peek has taken the
		// error, so give back what was read and then the error.
		d.r = io.MultiReader(bytes.NewReader(bytes.Clone(magic)), failingReader{err})
	}
	return nil
}

func (d *detectingReader) Close() error {
	if d.closed {
		return nil
	}
	d.closed = true
	if d.dec != nil {
		d.dec.Close()
	}
	return nil
}

// failingReader always returns its error.
type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }
