// Copyright (c) 2026 Neomantra Corp

package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

///////////////////////////////////////////////////////////////////////////////

// field is a chartable value extracted from a DBN record.
type field int

const (
	fieldPrice field = iota
	fieldSize
	fieldBid
	fieldAsk
	fieldMid
	fieldSpread
	fieldBidSize
	fieldAskSize
	fieldOpen
	fieldHigh
	fieldLow
	fieldClose
	fieldVolume
	fieldRefPrice
	fieldQuantity
	numFields
)

var fieldNames = [numFields]string{
	fieldPrice:    "price",
	fieldSize:     "size",
	fieldBid:      "bid",
	fieldAsk:      "ask",
	fieldMid:      "mid",
	fieldSpread:   "spread",
	fieldBidSize:  "bid_sz",
	fieldAskSize:  "ask_sz",
	fieldOpen:     "open",
	fieldHigh:     "high",
	fieldLow:      "low",
	fieldClose:    "close",
	fieldVolume:   "volume",
	fieldRefPrice: "ref_price",
	fieldQuantity: "quantity",
}

func (f field) String() string { return fieldNames[f] }

// parseFields parses a list of field names, which may also be comma-separated.
func parseFields(names []string) ([]field, error) {
	var fields []field
	for _, name := range names {
		for part := range strings.SplitSeq(name, ",") {
			part = strings.ToLower(strings.TrimSpace(part))
			if part == "" {
				continue
			}
			idx := slices.Index(fieldNames[:], part)
			if idx < 0 {
				return nil, fmt.Errorf("unknown field %q; valid fields: %s", part, strings.Join(fieldNames[:], ", "))
			}
			if !slices.Contains(fields, field(idx)) {
				fields = append(fields, field(idx))
			}
		}
	}
	return fields, nil
}

///////////////////////////////////////////////////////////////////////////////

// sample is the chartable content of one DBN record.
type sample struct {
	Ts           uint64 // index time: ts_recv where the record has one, else ts_event
	InstrumentID uint32
	Symbol       string
	RType        dbn.RType
	Action       byte // 0 if the record has no action
	vals         [numFields]float64
	has          uint32 // bitmask of fields present in vals
}

func (s *sample) set(f field, v float64) {
	s.vals[f] = v
	s.has |= 1 << f
}

func (s *sample) setPrice(f field, px int64) {
	if px != dbn.UNDEF_PRICE {
		s.set(f, dbn.Fixed9ToFloat64(px))
	}
}

// setBidAsk sets the top-of-book fields, and the mid and spread when both sides are present.
func (s *sample) setBidAsk(bidPx, askPx int64, bidSz, askSz uint32) {
	s.setPrice(fieldBid, bidPx)
	s.setPrice(fieldAsk, askPx)
	if s.Has(fieldBid) {
		s.set(fieldBidSize, float64(bidSz))
	}
	if s.Has(fieldAsk) {
		s.set(fieldAskSize, float64(askSz))
	}
	if s.Has(fieldBid) && s.Has(fieldAsk) {
		bid, ask := s.vals[fieldBid], s.vals[fieldAsk]
		s.set(fieldMid, (bid+ask)/2)
		s.set(fieldSpread, ask-bid)
	}
}

// Has returns true if the sample carries field f.
func (s *sample) Has(f field) bool { return s.has&(1<<f) != 0 }

// Get returns the value of field f, and whether it is present.
func (s *sample) Get(f field) (float64, bool) { return s.vals[f], s.Has(f) }

// Time returns the sample's event time.
func (s *sample) Time() time.Time { return dbn.TimestampToTime(s.Ts).UTC() }

// IsCandle returns true if the sample is an OHLCV bar.
func (s *sample) IsCandle() bool {
	return s.Has(fieldOpen) && s.Has(fieldHigh) && s.Has(fieldLow) && s.Has(fieldClose)
}

///////////////////////////////////////////////////////////////////////////////

// filter selects the subset of records to chart.
type filter struct {
	Symbols       []string // symbols or instrument IDs; empty means all
	InstrumentIDs []uint32 // empty means all
	Start, End    uint64   // index-time bounds [Start, End); 0 means unbounded
	TradesOnly    bool     // keep only records with Action 'T' (records without an action pass)
	Limit         int      // maximum number of records to keep; 0 means unlimited
}

func (f *filter) matchSymbol(s *sample) bool {
	if len(f.InstrumentIDs) != 0 && !slices.Contains(f.InstrumentIDs, s.InstrumentID) {
		return false
	}
	if len(f.Symbols) == 0 {
		return true
	}
	iid := strconv.FormatUint(uint64(s.InstrumentID), 10)
	for _, sym := range f.Symbols {
		if strings.EqualFold(sym, s.Symbol) || sym == iid {
			return true
		}
	}
	return false
}

func (f *filter) match(s *sample) bool {
	if f.Start != 0 && s.Ts < f.Start {
		return false
	}
	if f.End != 0 && s.Ts >= f.End {
		return false
	}
	if f.TradesOnly && s.Action != 0 && s.Action != byte(dbn.Action_Trade) {
		return false
	}
	return f.matchSymbol(s)
}

///////////////////////////////////////////////////////////////////////////////

// loaded is the result of reading a DBN stream.
type loaded struct {
	Metadata *dbn.Metadata
	Samples  []sample
	Records  int  // number of records read, of any kind
	Scanned  int  // number of chartable records read, before filtering
	Limited  bool // true if reading stopped at filter.Limit

	// What the chartable records cover, before filtering.
	Symbols         []string      // the first maxKeptSymbols symbols, in the order met
	SymbolCounts    []symbolCount // every symbol and how many records it has, by name
	FirstTs, LastTs uint64        // earliest and latest index times
}

// symbolCount is how many chartable records a symbol has.
type symbolCount struct {
	Symbol  string
	Records int
}

// maxKeptSymbols is how many of a file's symbols are kept to describe it.
const maxKeptSymbols = 200

// loadSamples reads a DBN stream and returns the samples that match filt.
func loadSamples(r io.Reader, filt filter) (*loaded, error) {
	scanner := dbn.NewDbnScanner(r)
	metadata, err := scanner.Metadata()
	if err != nil {
		return nil, fmt.Errorf("failed to read metadata: %w", err)
	}

	v := &sampleVisitor{symbols: dbn.NewTsSymbolMap()}
	if err := v.symbols.FillFromMetadata(metadata); err != nil {
		return nil, fmt.Errorf("failed to read symbology: %w", err)
	}

	// A record belongs to the symbol its instrument goes by at the record's
	// own time. Several instruments can go by one symbol, and one instrument
	// by a different symbol on another day, so records are counted by symbol
	// and not by instrument. An instrument with no symbol goes by its ID.
	type known struct {
		mapped string // what the symbol map gave: empty when it had nothing
		count  *symbolCount
	}
	res := &loaded{Metadata: metadata}
	counts := map[string]*symbolCount{}
	lastOf := map[uint32]known{} // what each instrument last went by: most records repeat it
	for scanner.Next() {
		res.Records++
		v.ok = false
		if err := scanner.Visit(v); err != nil {
			return nil, fmt.Errorf("failed to decode record: %w", err)
		}
		if !v.ok {
			continue
		}
		res.Scanned++
		s := v.cur
		mapped := v.symbols.GetForTs(s.Ts, s.InstrumentID)
		is, ok := lastOf[s.InstrumentID]
		if !ok || is.mapped != mapped {
			s.Symbol = mapped
			name := displaySymbol(&s)
			count := counts[name]
			if count == nil {
				count = &symbolCount{Symbol: name}
				counts[name] = count
				if len(res.Symbols) < maxKeptSymbols {
					res.Symbols = append(res.Symbols, name)
				}
			}
			is = known{mapped, count}
			lastOf[s.InstrumentID] = is
		}
		s.Symbol = is.count.Symbol
		is.count.Records++
		if res.Scanned == 1 || s.Ts < res.FirstTs {
			res.FirstTs = s.Ts
		}
		res.LastTs = max(res.LastTs, s.Ts)
		if !filt.match(&s) {
			continue
		}
		res.Samples = append(res.Samples, s)
		if filt.Limit > 0 && len(res.Samples) >= filt.Limit {
			res.Limited = true
			break
		}
	}
	if err := scanner.Error(); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to scan records: %w", err)
	}

	for _, count := range counts {
		res.SymbolCounts = append(res.SymbolCounts, *count)
	}
	slices.SortFunc(res.SymbolCounts, func(a, b symbolCount) int { return strings.Compare(a.Symbol, b.Symbol) })
	return res, nil
}

///////////////////////////////////////////////////////////////////////////////

// sampleVisitor converts each visited record into a sample.
type sampleVisitor struct {
	dbn.NullVisitor
	symbols *dbn.TsSymbolMap
	cur     sample
	ok      bool // true if the last visited record produced a sample
}

// start begins a sample for a record with header h, indexed by tsRecv when it is defined.
// Like Databento's DataFrames, this indexes by ts_recv, which BBO records need:
// their ts_event is the last trade's, and undefined for an interval without trades.
func (v *sampleVisitor) start(h *dbn.RHeader, tsRecv uint64) *sample {
	ts := h.TsEvent
	if tsRecv != dbn.UNDEF_TIMESTAMP && tsRecv != 0 {
		ts = tsRecv
	}
	v.cur = sample{Ts: ts, InstrumentID: h.InstrumentID, RType: h.RType}
	v.ok = true
	return &v.cur
}

func (v *sampleVisitor) OnSymbolMappingMsg(record *dbn.SymbolMappingMsg) error {
	return v.symbols.OnSymbolMappingMsg(record)
}

func (v *sampleVisitor) OnMbp0(r *dbn.Mbp0Msg) error {
	s := v.start(&r.Header, r.TsRecv)
	s.Action = r.Action
	s.setPrice(fieldPrice, r.Price)
	s.set(fieldSize, float64(r.Size))
	return nil
}

func (v *sampleVisitor) OnMbo(r *dbn.MboMsg) error {
	s := v.start(&r.Header, r.TsRecv)
	s.Action = r.Action
	s.setPrice(fieldPrice, r.Price)
	s.set(fieldSize, float64(r.Size))
	return nil
}

func (v *sampleVisitor) OnMbp1(r *dbn.Mbp1Msg) error {
	s := v.start(&r.Header, r.TsRecv)
	s.Action = r.Action
	s.setPrice(fieldPrice, r.Price)
	s.set(fieldSize, float64(r.Size))
	s.setBidAsk(r.Level.BidPx, r.Level.AskPx, r.Level.BidSz, r.Level.AskSz)
	return nil
}

func (v *sampleVisitor) OnMbp10(r *dbn.Mbp10Msg) error {
	s := v.start(&r.Header, r.TsRecv)
	s.Action = r.Action
	s.setPrice(fieldPrice, r.Price)
	s.set(fieldSize, float64(r.Size))
	s.setBidAsk(r.Levels[0].BidPx, r.Levels[0].AskPx, r.Levels[0].BidSz, r.Levels[0].AskSz)
	return nil
}

func (v *sampleVisitor) OnCmbp1(r *dbn.Cmbp1Msg) error {
	s := v.start(&r.Header, r.TsRecv)
	s.Action = r.Action
	s.setPrice(fieldPrice, r.Price)
	s.set(fieldSize, float64(r.Size))
	s.setBidAsk(r.Level.BidPx, r.Level.AskPx, r.Level.BidSz, r.Level.AskSz)
	return nil
}

func (v *sampleVisitor) OnBbo(r *dbn.BboMsg) error {
	s := v.start(&r.Header, r.TsRecv)
	s.setPrice(fieldPrice, r.Price)
	s.set(fieldSize, float64(r.Size))
	s.setBidAsk(r.Level.BidPx, r.Level.AskPx, r.Level.BidSz, r.Level.AskSz)
	return nil
}

func (v *sampleVisitor) OnOhlcv(r *dbn.OhlcvMsg) error {
	s := v.start(&r.Header, dbn.UNDEF_TIMESTAMP)
	s.setPrice(fieldOpen, r.Open)
	s.setPrice(fieldHigh, r.High)
	s.setPrice(fieldLow, r.Low)
	s.setPrice(fieldClose, r.Close)
	s.set(fieldVolume, float64(r.Volume))
	return nil
}

func (v *sampleVisitor) OnImbalance(r *dbn.ImbalanceMsg) error {
	s := v.start(&r.Header, r.TsRecv)
	s.setPrice(fieldRefPrice, r.RefPrice)
	s.set(fieldQuantity, float64(r.TotalImbalanceQty))
	return nil
}

func (v *sampleVisitor) OnStatMsg(r *dbn.StatMsg) error {
	s := v.start(&r.Header, r.TsRecv)
	s.setPrice(fieldPrice, r.Price)
	if r.Quantity != dbn.StatMsgV3_UNDEF_STAT_QUANTITY {
		s.set(fieldQuantity, float64(r.Quantity))
	}
	return nil
}

///////////////////////////////////////////////////////////////////////////////

// parseTime parses a CLI timestamp: RFC 3339 (with or without zone), a date,
// or an integer of nanoseconds since the UNIX epoch. Zoneless times are UTC.
func parseTime(str string) (uint64, error) {
	str = strings.TrimSpace(str)
	if str == "" {
		return 0, nil
	}
	if ns, err := strconv.ParseUint(str, 10, 64); err == nil && len(str) > 8 {
		return ns, nil
	}
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
		"20060102",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, str, time.UTC); err == nil {
			return uint64(t.UnixNano()), nil
		}
	}
	return 0, fmt.Errorf("invalid time %q: use RFC 3339, YYYY-MM-DD, or nanoseconds since the epoch", str)
}
