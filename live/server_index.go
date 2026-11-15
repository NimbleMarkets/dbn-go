// Copyright (c) 2026 Neomantra Corp

package dbn_live

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

// allSymbols is the wildcard symbol that selects every mapping in a dataset.
const allSymbols = "ALL_SYMBOLS"

// indexedFile is a DBN file known to the index, with its parsed metadata.
type indexedFile struct {
	Path string
	Meta *dbn.Metadata
}

// resolvedSymbol is one symbol-mapping interval selected by a subscription.
type resolvedSymbol struct {
	Requested    string // the symbol as requested (for ALL_SYMBOLS, the raw symbol)
	RawSymbol    string // the publisher's raw symbol for the instrument
	InstrumentID uint32
	StartDate    uint32 // UTC start date of the interval (inclusive), YYYYMMDD
	EndDate      uint32 // UTC end date of the interval (exclusive), YYYYMMDD
}

// fileTimeline is the span of a file's data in UNIX epoch nanoseconds.
type fileTimeline struct {
	firstTs, lastTs uint64
}

// fileIndex is an immutable index of the DBN files a server replays.
// Files whose schema is dbn.Schema_Mixed are indexed under dbn.Schema_Mixed
// only, so they are not yet routable by a concrete schema.
type fileIndex struct {
	byDataset map[string][]indexedFile // each slice is sorted by path
	timelines map[string]fileTimeline  // keyed by path
}

// newFileIndex expands the glob patterns and indexes every matching file.
// Paths are de-duplicated (by absolute, cleaned path, keeping the first
// spelling seen) and sorted so the index is deterministic.
// It is an error for a pattern to match nothing, or for a file to be
// unreadable; such errors wrap the offending pattern or path.
// Version 1 instrument definition files are rejected with dbn.ErrUnsupportedV1Definition.
func newFileIndex(patterns []string) (*fileIndex, error) {
	seen := map[string]struct{}{}
	var paths []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil, fmt.Errorf("bad file pattern %q: %w", pattern, err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("no files match %q", pattern)
		}
		for _, m := range matches {
			key, err := filepath.Abs(m)
			if err != nil {
				key = filepath.Clean(m)
			}
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
				paths = append(paths, m)
			}
		}
	}
	sort.Strings(paths)

	idx := &fileIndex{
		byDataset: map[string][]indexedFile{},
		timelines: map[string]fileTimeline{},
	}
	for _, path := range paths {
		meta, tl, err := indexFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		idx.byDataset[meta.Dataset] = append(idx.byDataset[meta.Dataset], indexedFile{Path: path, Meta: meta})
		idx.timelines[path] = tl
	}
	return idx, nil
}

// indexFile reads a file's metadata and determines its timeline.
// The last record is only scanned for when the metadata has no usable End.
func indexFile(path string) (*dbn.Metadata, fileTimeline, error) {
	var tl fileTimeline
	reader, closer, err := dbn.MakeCompressedReader(path, false)
	if err != nil {
		return nil, tl, err
	}
	if closer != nil {
		defer closer.Close()
	}
	if zr, ok := reader.(interface{ Close() }); ok { // zstd decoder
		defer zr.Close()
	}

	scanner := dbn.NewDbnScanner(reader)
	meta, err := scanner.Metadata()
	if err != nil {
		return nil, tl, err
	}
	if meta.Schema == dbn.Schema_Definition && meta.VersionNum == dbn.HeaderVersion1 {
		return nil, tl, dbn.ErrUnsupportedV1Definition
	}

	endUsable := meta.End != dbn.UNDEF_TIMESTAMP && meta.End != 0
	haveRecord := false
	var firstTs, lastTs uint64
	for scanner.Next() {
		raw := scanner.GetLastRecord()[:scanner.GetLastSize()]
		if len(raw) < dbn.RHeader_Size {
			continue
		}
		switch dbn.RType(raw[1]) {
		case dbn.RType_System, dbn.RType_Error:
			continue
		}
		if !haveRecord {
			haveRecord, firstTs = true, recordCutoffTs(meta.Schema, raw)
			if endUsable {
				break // no need to scan the rest of the file
			}
		}
		lastTs = dbn.RecordIndexTs(raw)
	}
	if err := scanner.Error(); err != nil && !errors.Is(err, io.EOF) {
		return nil, tl, err
	}

	switch {
	case !haveRecord:
		firstTs = meta.Start
	case firstTs < meta.Start:
		firstTs = meta.Start
	}
	if endUsable {
		lastTs = meta.End
	} else if !haveRecord {
		lastTs = firstTs
	}
	if lastTs < firstTs {
		lastTs = firstTs
	}
	return meta, fileTimeline{firstTs: firstTs, lastTs: lastTs}, nil
}

// datasets returns the indexed dataset names, sorted.
func (x *fileIndex) datasets() []string {
	names := make([]string, 0, len(x.byDataset))
	for name := range x.byDataset {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// timeline returns the earliest first-record and latest last-record timestamps
// across the dataset's files, or (0, 0) for an unknown dataset.
func (x *fileIndex) timeline(dataset string) (firstTs, lastTs uint64) {
	for i, f := range x.byDataset[dataset] {
		tl := x.timelines[f.Path]
		if i == 0 || tl.firstTs < firstTs {
			firstTs = tl.firstTs
		}
		if tl.lastTs > lastTs {
			lastTs = tl.lastTs
		}
	}
	return firstTs, lastTs
}

// summary returns a one-line description of the indexed data: for each dataset,
// its schemas, file count and timeline.
func (x *fileIndex) summary() string {
	var parts []string
	for _, dataset := range x.datasets() {
		schemas := map[string]struct{}{}
		for _, f := range x.byDataset[dataset] {
			schemas[f.Meta.Schema.String()] = struct{}{}
		}
		names := make([]string, 0, len(schemas))
		for name := range schemas {
			names = append(names, name)
		}
		sort.Strings(names)

		firstTs, lastTs := x.timeline(dataset)
		parts = append(parts, fmt.Sprintf("%s [%s] %d file(s) %s..%s", dataset, strings.Join(names, ","), len(x.byDataset[dataset]),
			time.Unix(0, int64(firstTs)).UTC().Format(time.RFC3339), time.Unix(0, int64(lastTs)).UTC().Format(time.RFC3339)))
	}
	return strings.Join(parts, "; ")
}

// files returns the dataset's files with the given schema, sorted by path.
func (x *fileIndex) files(dataset string, schema dbn.Schema) []indexedFile {
	var out []indexedFile
	for _, f := range x.byDataset[dataset] {
		if f.Meta.Schema == schema {
			out = append(out, f)
		}
	}
	return out
}

// resolve maps requested symbols to instrument IDs using the mappings of the
// dataset's files for the schema.  There is one resolvedSymbol per matching
// mapping interval (identical results from several files are reported once).
// Symbols that match nothing are returned in notFound, in request order.
//
//   - "ALL_SYMBOLS" selects every mapping.
//   - With stypeIn == SType_InstrumentId the symbols are numeric IDs.
//   - Otherwise stypeIn must be the file's own StypeIn (or, for an inverse
//     file, its StypeOut), else the file cannot resolve the symbol.
func (x *fileIndex) resolve(dataset string, schema dbn.Schema, stypeIn dbn.SType, symbols []string) (resolved []resolvedSymbol, notFound []string) {
	files := x.files(dataset, schema)
	// Whether some file has no mappings at all.
	unmapped := slices.ContainsFunc(files, func(f indexedFile) bool { return len(f.Meta.Mappings) == 0 })
	seen := map[resolvedSymbol]struct{}{}
	add := func(r resolvedSymbol) {
		if _, dup := seen[r]; !dup {
			seen[r] = struct{}{}
			resolved = append(resolved, r)
		}
	}

	for _, symbol := range symbols {
		found := false
		for _, f := range files {
			inverse, err := f.Meta.IsInverseMapping()
			if err != nil {
				inverse = false
			}
			for _, m := range f.Meta.Mappings {
				for _, iv := range m.Intervals {
					// "in" is the symbol stored on the request side of the mapping, "out" the resolved side.
					inSym, outSym := m.RawSymbol, iv.Symbol
					if inSym == "" || outSym == "" {
						continue // an interval during which the symbol did not resolve
					}
					var r resolvedSymbol
					switch {
					case symbol == allSymbols:
						r = newResolvedSymbol(inSym, outSym, inverse, iv)
					case stypeIn == dbn.SType_InstrumentId:
						// Match against whichever side holds instrument IDs.
						if (inverse && inSym == symbol) || (!inverse && outSym == symbol) {
							r = newResolvedSymbol(inSym, outSym, inverse, iv)
							r.Requested = symbol
						} else {
							continue
						}
					case stypeIn == f.Meta.StypeIn && inSym == symbol:
						r = newResolvedSymbol(inSym, outSym, inverse, iv)
						r.Requested = symbol
					case inverse && stypeIn == f.Meta.StypeOut && outSym == symbol:
						r = newResolvedSymbol(inSym, outSym, inverse, iv)
						r.Requested = symbol
					default:
						continue
					}
					if _, ok := parseInstrumentID(inverse, inSym, outSym); !ok {
						continue
					}
					found = true
					add(r)
				}
			}
		}
		if !found && symbol != allSymbols {
			// A file need not carry symbol mappings, and then cannot say
			// which instruments it holds. A numeric instrument ID names its
			// records directly, as it does in stream mode. It has no mapping
			// dates, so the zero dates mark it as open-ended. Where every
			// file has mappings, they decide, and the ID is not found.
			if id, err := strconv.ParseUint(symbol, 10, 32); stypeIn == dbn.SType_InstrumentId && err == nil && unmapped {
				add(resolvedSymbol{Requested: symbol, RawSymbol: symbol, InstrumentID: uint32(id)})
				continue
			}
			notFound = append(notFound, symbol)
		}
	}
	return resolved, notFound
}

// newResolvedSymbol builds a resolvedSymbol from a mapping interval.  Requested
// defaults to the raw symbol (as for ALL_SYMBOLS); callers override it.
// The InstrumentID is left zero if the mapping's ID side is not numeric.
func newResolvedSymbol(inSym, outSym string, inverse bool, iv dbn.MappingInterval) resolvedSymbol {
	id, _ := parseInstrumentID(inverse, inSym, outSym)
	raw := inSym
	if inverse {
		raw = outSym
	}
	return resolvedSymbol{
		Requested:    raw,
		RawSymbol:    raw,
		InstrumentID: id,
		StartDate:    iv.StartDate,
		EndDate:      iv.EndDate,
	}
}

// parseInstrumentID parses the instrument ID side of a mapping.
func parseInstrumentID(inverse bool, inSym, outSym string) (uint32, bool) {
	s := outSym
	if inverse {
		s = inSym
	}
	id, err := strconv.ParseUint(s, 10, 32)
	return uint32(id), err == nil
}
