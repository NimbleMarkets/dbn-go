// Copyright (c) 2026 Neomantra Corp

package wasmtest_test

import (
	"bytes"
	"embed"
	"errors"
	"io"
	"runtime"
	"testing"
	"testing/iotest"

	dbn "github.com/NimbleMarkets/dbn-go"
	"github.com/klauspost/compress/zstd"
)

//go:embed testdata
var samples embed.FS

// sample reads one of the public sample files into memory.
//
// The files are copies of a few in tests/data, embedded here so the tests need
// no file system: a browser has none, and TinyGo's WebAssembly target cannot
// open a file.
func sample(t testing.TB, name string) []byte {
	t.Helper()
	data, err := samples.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("reading sample: %v", err)
	}
	return data
}

// compress returns data as one zstd frame.
func compress(t testing.TB, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd writer: %v", err)
	}
	defer enc.Close()
	return enc.EncodeAll(data, nil)
}

// readAll reads everything the reader under test yields from src.
func readAll(t testing.TB, src io.Reader) []byte {
	t.Helper()
	r := dbn.MakeCompressedReaderFrom(src)
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading: %v", err)
	}
	return got
}

func TestPlainDbnPassesThroughUnchanged(t *testing.T) {
	plain := sample(t, "test_data.mbo.v3.dbn")
	if got := readAll(t, bytes.NewReader(plain)); !bytes.Equal(got, plain) {
		t.Fatalf("got %d bytes, want the %d plain bytes unchanged", len(got), len(plain))
	}
}

func TestZstdIsDetectedAndDecompressed(t *testing.T) {
	plain := sample(t, "test_data.mbo.v3.dbn")
	if got := readAll(t, bytes.NewReader(compress(t, plain))); !bytes.Equal(got, plain) {
		t.Fatalf("got %d bytes, want the %d decompressed bytes", len(got), len(plain))
	}
}

func TestZstdIsDetectedBehindASkippableFrame(t *testing.T) {
	plain := sample(t, "test_data.mbo.v3.dbn")
	// A skippable frame: magic 0x184D2A5? little-endian, a length, that many bytes.
	skippable := []byte{0x53, 0x2A, 0x4D, 0x18, 3, 0, 0, 0, 'a', 'b', 'c'}
	src := append(skippable, compress(t, plain)...)
	if got := readAll(t, bytes.NewReader(src)); !bytes.Equal(got, plain) {
		t.Fatalf("got %d bytes, want the %d decompressed bytes", len(got), len(plain))
	}
}

func TestDetectionDoesNotNeedTheMagicInOneRead(t *testing.T) {
	plain := sample(t, "test_data.mbo.v3.dbn")
	src := iotest.OneByteReader(bytes.NewReader(compress(t, plain)))
	if got := readAll(t, src); !bytes.Equal(got, plain) {
		t.Fatalf("got %d bytes, want the %d decompressed bytes", len(got), len(plain))
	}
}

func TestInputShorterThanTheMagicPassesThrough(t *testing.T) {
	for _, in := range []string{"", "D", "DBN"} {
		if got := readAll(t, bytes.NewReader([]byte(in))); string(got) != in {
			t.Errorf("input %q: got %q", in, got)
		}
	}
}

func TestTruncatedZstdIsAnError(t *testing.T) {
	compressed := compress(t, sample(t, "test_data.mbo.v3.dbn"))
	r := dbn.MakeCompressedReaderFrom(bytes.NewReader(compressed[:len(compressed)-5]))
	defer r.Close()
	if _, err := io.ReadAll(r); err == nil {
		t.Fatal("reading a truncated zstd stream returned no error")
	}
}

func TestSourceErrorIsReturned(t *testing.T) {
	want := errors.New("source failed")
	r := dbn.MakeCompressedReaderFrom(iotest.ErrReader(want))
	defer r.Close()
	if _, err := io.ReadAll(r); !errors.Is(err, want) {
		t.Fatalf("got error %v, want %v", err, want)
	}
}

func TestDecompressionStartsNoGoroutines(t *testing.T) {
	// A WebAssembly host has one thread. The decoder must do its work in
	// the caller's Read, with nothing left running behind it.
	compressed := compress(t, bytes.Repeat(sample(t, "test_data.mbo.v3.dbn"), 4096))
	before := runtime.NumGoroutine()
	r := dbn.MakeCompressedReaderFrom(bytes.NewReader(compressed))
	defer r.Close()
	if _, err := io.ReadFull(r, make([]byte, 1024)); err != nil {
		t.Fatalf("reading: %v", err)
	}
	if after := runtime.NumGoroutine(); after != before {
		t.Fatalf("goroutines went from %d to %d while decompressing", before, after)
	}
}

// closeCounter counts calls to Close on the source.
type closeCounter struct {
	io.Reader
	closed int
}

func (c *closeCounter) Close() error {
	c.closed++
	return nil
}

func TestCloseLeavesTheSourceOpenAndCanRepeat(t *testing.T) {
	for name, data := range map[string][]byte{
		"plain": sample(t, "test_data.mbo.v3.dbn"),
		"zstd":  sample(t, "test_data.mbo.v3.dbn.zst"),
		"empty": nil,
	} {
		src := &closeCounter{Reader: bytes.NewReader(data)}
		r := dbn.MakeCompressedReaderFrom(src)
		if _, err := io.ReadAll(r); err != nil {
			t.Fatalf("%s: reading: %v", name, err)
		}
		for i := range 2 {
			if err := r.Close(); err != nil {
				t.Errorf("%s: close %d: %v", name, i+1, err)
			}
		}
		if src.closed != 0 {
			t.Errorf("%s: the source was closed %d times; the caller owns it", name, src.closed)
		}
	}
}

func TestReadAfterCloseIsAnError(t *testing.T) {
	for name, data := range map[string][]byte{
		"plain": sample(t, "test_data.mbo.v3.dbn"),
		"zstd":  sample(t, "test_data.mbo.v3.dbn.zst"),
	} {
		r := dbn.MakeCompressedReaderFrom(bytes.NewReader(data))
		if err := r.Close(); err != nil {
			t.Fatalf("%s: close: %v", name, err)
		}
		if n, err := r.Read(make([]byte, 16)); n != 0 || err == nil {
			t.Errorf("%s: read after close returned %d bytes, error %v", name, n, err)
		}
	}
}

func TestScannerReadsSampleFilesFromMemory(t *testing.T) {
	for _, tc := range []struct {
		file    string
		dataset string
		schema  dbn.Schema
		records int
	}{
		{"test_data.mbo.v3.dbn", "GLBX.MDP3", dbn.Schema_Mbo, 2},
		{"test_data.mbo.v3.dbn.zst", "GLBX.MDP3", dbn.Schema_Mbo, 2},
		{"test_data.mbp-1.v3.dbn.zst", "GLBX.MDP3", dbn.Schema_Mbp1, 2},
		{"test_data.mbp-10.v3.dbn.zst", "GLBX.MDP3", dbn.Schema_Mbp10, 2},
		{"test_data.mbp-1.v1.dbn.zst", "GLBX.MDP3", dbn.Schema_Mbp1, 2},
	} {
		r := dbn.MakeCompressedReaderFrom(bytes.NewReader(sample(t, tc.file)))
		scanner := dbn.NewDbnScanner(r)
		meta, err := scanner.Metadata()
		if err != nil {
			t.Fatalf("%s: metadata: %v", tc.file, err)
		}
		if meta.Dataset != tc.dataset || meta.Schema != tc.schema {
			t.Errorf("%s: got dataset %q schema %v", tc.file, meta.Dataset, meta.Schema)
		}
		records := 0
		for scanner.Next() {
			records++
		}
		if err := scanner.Error(); err != nil && err != io.EOF {
			t.Errorf("%s: scanning: %v", tc.file, err)
		}
		if records != tc.records {
			t.Errorf("%s: got %d records, want %d", tc.file, records, tc.records)
		}
		r.Close()
	}
}

// zstdFrameDeclaring returns a tiny valid zstd frame, one raw block holding
// "A", whose header declares a window of 2^windowLog bytes.
func zstdFrameDeclaring(windowLog uint) []byte {
	return []byte{0x28, 0xB5, 0x2F, 0xFD, 0x00, byte((windowLog - 10) << 3), 0x09, 0x00, 0x00, 'A'}
}

// allocatedBy runs fn and returns the bytes it allocated.
func allocatedBy(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func TestAHugeDeclaredWindowIsRefusedWithoutAllocatingIt(t *testing.T) {
	// Ten bytes that declare a 512 MB window. A decoder that believes them
	// allocates all of it, which is enough to end a browser tab.
	var err error
	allocated := allocatedBy(func() {
		r := dbn.MakeCompressedReaderFrom(bytes.NewReader(zstdFrameDeclaring(29)))
		defer r.Close()
		_, err = io.ReadAll(r)
	})
	if !errors.Is(err, zstd.ErrWindowSizeExceeded) {
		t.Errorf("got error %v, want %v", err, zstd.ErrWindowSizeExceeded)
	}
	if allocated > 16<<20 {
		t.Errorf("allocated %d MB reading ten bytes", allocated>>20)
	}
}

func TestTheDefaultWindowLimitIsWhatZstdItselfAccepts(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates 128 MB")
	}
	// The zstd tool decodes windows up to 2^27 bytes without being asked,
	// which covers every level and plain --long.
	r := dbn.MakeCompressedReaderFrom(bytes.NewReader(zstdFrameDeclaring(27)))
	defer r.Close()
	if got, err := io.ReadAll(r); err != nil || string(got) != "A" {
		t.Fatalf("got %q, error %v", got, err)
	}
}

func TestTheWindowLimitCanBeLowered(t *testing.T) {
	frame := zstdFrameDeclaring(23) // 8 MB
	r := dbn.MakeCompressedReaderFrom(bytes.NewReader(frame), dbn.WithZstdMaxWindow(1<<20))
	defer r.Close()
	if _, err := io.ReadAll(r); !errors.Is(err, zstd.ErrWindowSizeExceeded) {
		t.Errorf("with a 1 MB limit: got error %v, want %v", err, zstd.ErrWindowSizeExceeded)
	}

	atLimit := dbn.MakeCompressedReaderFrom(bytes.NewReader(frame), dbn.WithZstdMaxWindow(8<<20))
	defer atLimit.Close()
	if got, err := io.ReadAll(atLimit); err != nil || string(got) != "A" {
		t.Errorf("with an 8 MB limit: got %q, error %v", got, err)
	}
}

func TestTheWindowLimitCanBeRaised(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates 256 MB")
	}
	r := dbn.MakeCompressedReaderFrom(bytes.NewReader(zstdFrameDeclaring(28)), dbn.WithZstdMaxWindow(1<<28))
	defer r.Close()
	if got, err := io.ReadAll(r); err != nil || string(got) != "A" {
		t.Fatalf("got %q, error %v", got, err)
	}
}

func TestAnUnusableWindowLimitIsAnErrorOnRead(t *testing.T) {
	r := dbn.MakeCompressedReaderFrom(bytes.NewReader(zstdFrameDeclaring(23)), dbn.WithZstdMaxWindow(1))
	defer r.Close()
	if _, err := io.ReadAll(r); err == nil {
		t.Fatal("a one-byte window limit was accepted")
	}
	// The limit is about zstd. Plain input never meets it.
	plain := dbn.MakeCompressedReaderFrom(bytes.NewReader([]byte("plain bytes")), dbn.WithZstdMaxWindow(1))
	defer plain.Close()
	if got, err := io.ReadAll(plain); err != nil || string(got) != "plain bytes" {
		t.Fatalf("plain input: got %q, error %v", got, err)
	}
}
