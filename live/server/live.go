// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/version"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
)

// DefaultStreamBufferSize is the default per-session record buffer capacity for StreamServer.
const DefaultStreamBufferSize = 4096

// StreamConfig configures a live StreamServer that fans out DBN records from a
// message bus, RecordSource, or io.Reader to connected LSG clients.
type StreamConfig struct {
	Datasets         []string         // initial datasets to accept (empty accepts any dataset until datasets are registered)
	ApiKey           string           // if empty, any well-formed CRAM reply is accepted
	AtEnd            AtEnd            // AtEndHold (default) or AtEndClose when EndInput() is called
	BufferSize       int              // per-session record buffer warning/skip threshold; default DefaultStreamBufferSize
	MaxBufferSize    int              // hard per-session inbox capacity under warn before disconnecting stalled client; default max(16*BufferSize, DefaultStreamBufferSize)
	WaitForClient    bool             // if true, IngestReader/IngestSource/StreamScanner waits for a client to start a session
	Now              func() time.Time // default time.Now; injectable for tests
	Logger           *slog.Logger     // default slog.Default()
	LsgVersion       string           // default "dbn-go-" + version.Get()
	HandshakeTimeout time.Duration    // default DefaultHandshakeTimeout
}

func (cfg StreamConfig) withDefaults() StreamConfig {
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = DefaultStreamBufferSize
	}
	if cfg.MaxBufferSize <= 0 {
		cfg.MaxBufferSize = max(16*cfg.BufferSize, DefaultStreamBufferSize)
	}
	if cfg.HandshakeTimeout == 0 {
		cfg.HandshakeTimeout = DefaultHandshakeTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.LsgVersion == "" {
		cfg.LsgVersion = "dbn-go-" + version.Get()
	}
	return cfg
}

// liveSymbolMapping is a symbol-to-instrument-ID mapping in a StreamServer's live symbol table.
type liveSymbolMapping struct {
	StypeIn      dbn.SType
	Requested    string
	RawSymbol    string
	InstrumentID uint32
	StartTs      uint64
	EndTs        uint64
}

type liveMappingKey struct {
	stypeIn dbn.SType
	symbol  string
	id      uint32
}

type streamDataset struct {
	mappings []liveSymbolMapping
	byKey    map[liveMappingKey]int
	// pending holds mapping intervals from loaded metadata that have not
	// started yet, ordered by StartTs. Each is applied when a published
	// record's timestamp reaches it.
	pending []liveSymbolMapping
}

// StreamServer is a local server speaking Databento's Live LSG wire protocol
// that fans out live DBN records pushed via Publish or read via IngestReader /
// IngestSource to connected clients.
type StreamServer struct {
	sessionListener[*streamSession]
	cfg           StreamConfig
	customNow     bool
	nextSessionID atomic.Uint64

	firstClientOnce sync.Once
	firstClientCh   chan struct{}
	inputEndedOnce  sync.Once
	inputEndedCh    chan struct{}

	datasets map[string]*streamDataset
}

// NewStreamServer builds a StreamServer. Pass a listener to Serve to accept connections.
func NewStreamServer(cfg StreamConfig) (*StreamServer, error) {
	customNow := cfg.Now != nil
	cfg = cfg.withDefaults()
	if cfg.ApiKey != "" && len(cfg.ApiKey) != dbn_live.API_KEY_LENGTH {
		return nil, fmt.Errorf("invalid API key: must be %d characters, got %d", dbn_live.API_KEY_LENGTH, len(cfg.ApiKey))
	}
	if cfg.AtEnd == AtEndLoop {
		return nil, errors.New("invalid at-end \"loop\": stream server supports \"hold\" or \"close\"")
	}
	datasets := make(map[string]*streamDataset, len(cfg.Datasets))
	for _, ds := range cfg.Datasets {
		if ds != "" {
			datasets[ds] = &streamDataset{}
		}
	}
	return &StreamServer{
		sessionListener: newSessionListener[*streamSession](),
		cfg:             cfg,
		customNow:       customNow,
		firstClientCh:   make(chan struct{}),
		inputEndedCh:    make(chan struct{}),
		datasets:        datasets,
	}, nil
}

// Serve accepts connections on ln until the StreamServer is closed, serving each
// in its own goroutine. It takes ownership of ln and returns nil after Close.
func (s *StreamServer) Serve(ln net.Listener) error {
	return s.serve(ln, s.cfg.Logger, "[StreamServer]", func(conn net.Conn) *streamSession {
		return newStreamSession(s, conn)
	})
}

// EndInput signals that upstream stream input has ended. Sessions with AtEndClose
// drain their buffered records, send an end-of-data SystemMsg, and close.
func (s *StreamServer) EndInput() {
	s.inputEndedOnce.Do(func() {
		close(s.inputEndedCh)
	})
}

func (s *StreamServer) notifyClientStarted() {
	s.firstClientOnce.Do(func() {
		close(s.firstClientCh)
	})
}

func (s *StreamServer) waitClientOrClose() bool {
	if !s.cfg.WaitForClient {
		return true
	}
	select {
	case <-s.firstClientCh:
		return true
	case <-s.closedCh:
		return false
	}
}

// LoadMetadata registers meta.Dataset and loads any symbol mappings from meta.Mappings
// into the server's live symbol table.
//
// A symbol can map to different instruments over time: a continuous symbol
// rolls from one contract to the next. Only the first interval of a symbol
// that has no mapping yet takes effect at once. Each later interval takes
// effect when a published record's timestamp reaches its start, and is then
// delivered to subscribed sessions like an in-band SymbolMappingMsg.
func (s *StreamServer) LoadMetadata(meta *dbn.Metadata) {
	if meta == nil || meta.Dataset == "" {
		return
	}
	inverse, err := meta.IsInverseMapping()
	if err != nil {
		inverse = false
	}
	var parsed []liveSymbolMapping
	for _, m := range meta.Mappings {
		for _, iv := range m.Intervals {
			inSym, outSym := m.RawSymbol, iv.Symbol
			if inSym == "" || outSym == "" {
				continue
			}
			id, ok := parseInstrumentID(inverse, inSym, outSym)
			if !ok {
				continue
			}
			raw := inSym
			stype := meta.StypeIn
			if inverse {
				raw = outSym
				stype = meta.StypeOut
			}
			if stype == dbn.SType(255) {
				stype = dbn.SType_RawSymbol
			}
			parsed = append(parsed, liveSymbolMapping{
				StypeIn:      stype,
				Requested:    raw,
				RawSymbol:    raw,
				InstrumentID: id,
				StartTs:      dateMidnightNs(iv.StartDate),
				EndTs:        dateMidnightNs(iv.EndDate),
			})
		}
	}
	// Intervals are applied in time order.
	byStart := func(a, b liveSymbolMapping) int { return cmp.Compare(a.StartTs, b.StartTs) }
	slices.SortStableFunc(parsed, byStart)

	s.mu.Lock()
	ds := s.ensureDatasetLocked(meta.Dataset)
	for _, entry := range parsed {
		// A parent symbol covers several instruments at once, so its
		// mappings do not replace each other.
		if entry.StypeIn != dbn.SType_Parent && mappingWouldReplace(ds, entry) {
			ds.pending = append(ds.pending, entry)
			continue
		}
		addLiveMapping(ds, entry)
		// A session may have subscribed before this metadata arrived.
		s.notifyMappingLocked(meta.Dataset, entry, nil)
	}
	slices.SortStableFunc(ds.pending, byStart)
	s.mu.Unlock()
}

// mappingWouldReplace reports whether the dataset already maps m's symbol, now
// or in a pending interval, to a different instrument.
func mappingWouldReplace(ds *streamDataset, m liveSymbolMapping) bool {
	same := func(other liveSymbolMapping) bool {
		return other.StypeIn == m.StypeIn && other.Requested == m.Requested && other.InstrumentID != m.InstrumentID
	}
	return slices.ContainsFunc(ds.mappings, same) || slices.ContainsFunc(ds.pending, same)
}

// applyDueMappingsLocked applies the pending mapping intervals that have
// started by ts, the timestamp of a record about to be published, and tells
// the dataset's sessions about each. The caller holds s.mu.
func (s *StreamServer) applyDueMappingsLocked(dataset string, ds *streamDataset, ts uint64) {
	if ts == 0 || ts == dbn.UNDEF_TIMESTAMP {
		return // the record carries no usable timestamp
	}
	for len(ds.pending) > 0 && ds.pending[0].StartTs <= ts {
		entry := ds.pending[0]
		ds.pending = ds.pending[1:]
		addLiveMapping(ds, entry)
		s.notifyMappingLocked(dataset, entry, nil)
	}
}

// notifyMappingLocked tells the dataset's active sessions about a mapping that
// was just added to the symbol table. raw is the SymbolMappingMsg it came
// from, if any, to forward as received. The caller holds s.mu.
func (s *StreamServer) notifyMappingLocked(dataset string, entry liveSymbolMapping, raw []byte) {
	for sess := range s.sessions {
		if sess.active.Load() && sess.auth != nil && sess.auth.Dataset == dataset {
			sess.onNewMapping(entry, raw)
		}
	}
}

// MapSymbol registers a symbol-to-instrument-ID mapping for dataset and delivers
// the mapping to any active sessions whose subscriptions match (including ALL_SYMBOLS
// and pending symbol subscriptions).
func (s *StreamServer) MapSymbol(dataset string, stypeIn dbn.SType, symbol, rawSymbol string, instrumentID uint32, startTs, endTs uint64) {
	s.mapSymbolWithRaw(dataset, stypeIn, symbol, rawSymbol, instrumentID, startTs, endTs, nil)
}

func (s *StreamServer) mapSymbolWithRaw(dataset string, stypeIn dbn.SType, symbol, rawSymbol string, instrumentID uint32, startTs, endTs uint64, raw []byte) {
	if dataset == "" || symbol == "" {
		return
	}
	if rawSymbol == "" {
		rawSymbol = symbol
	}
	if endTs == 0 {
		endTs = dbn.UNDEF_TIMESTAMP
	}
	entry := liveSymbolMapping{
		StypeIn:      stypeIn,
		Requested:    symbol,
		RawSymbol:    rawSymbol,
		InstrumentID: instrumentID,
		StartTs:      startTs,
		EndTs:        endTs,
	}

	s.mu.Lock()
	ds := s.ensureDatasetLocked(dataset)
	addLiveMapping(ds, entry)
	if rawSymbol != symbol {
		addLiveMapping(ds, liveSymbolMapping{
			StypeIn:      dbn.SType_RawSymbol,
			Requested:    rawSymbol,
			RawSymbol:    rawSymbol,
			InstrumentID: instrumentID,
			StartTs:      startTs,
			EndTs:        endTs,
		})
	}
	s.notifyMappingLocked(dataset, entry, raw)
	s.mu.Unlock()
}

func (s *StreamServer) ensureDatasetLocked(dataset string) *streamDataset {
	ds, ok := s.datasets[dataset]
	if !ok {
		ds = &streamDataset{}
		s.datasets[dataset] = ds
	}
	return ds
}

func addLiveMapping(ds *streamDataset, m liveSymbolMapping) {
	if ds.byKey == nil {
		ds.byKey = make(map[liveMappingKey]int)
	}
	key := liveMappingKey{stypeIn: m.StypeIn, symbol: m.Requested, id: m.InstrumentID}
	if idx, ok := ds.byKey[key]; ok {
		ds.mappings[idx] = m
		return
	}
	if m.StypeIn != dbn.SType_Parent {
		for idx, existing := range ds.mappings {
			if existing.StypeIn == m.StypeIn && existing.Requested == m.Requested {
				delete(ds.byKey, liveMappingKey{stypeIn: existing.StypeIn, symbol: existing.Requested, id: existing.InstrumentID})
				ds.mappings[idx] = m
				ds.byKey[key] = idx
				return
			}
		}
	}
	ds.byKey[key] = len(ds.mappings)
	ds.mappings = append(ds.mappings, m)
}

// resolveLocked looks up symbols in the dataset's live symbol table using the same
// rules as fileIndex.resolve: ALL_SYMBOLS selects all known mappings,
// SType_InstrumentId matches numeric instrument IDs, and other STypes match
// mappings registered with that StypeIn. Caller must hold s.mu.
func (s *StreamServer) resolveLocked(dataset string, stypeIn dbn.SType, symbols []string) (resolved []liveSymbolMapping, notFound []string) {
	var mappings []liveSymbolMapping
	if ds := s.datasets[dataset]; ds != nil {
		mappings = ds.mappings
	}

	seen := map[liveSymbolMapping]struct{}{}
	add := func(m liveSymbolMapping) {
		if _, dup := seen[m]; !dup {
			seen[m] = struct{}{}
			resolved = append(resolved, m)
		}
	}

	for _, symbol := range symbols {
		if symbol == allSymbols {
			for _, m := range mappings {
				add(m)
			}
			continue
		}
		if stypeIn == dbn.SType_InstrumentId {
			id64, err := strconv.ParseUint(symbol, 10, 32)
			if err != nil {
				notFound = append(notFound, symbol)
				continue
			}
			id := uint32(id64)
			found := false
			for _, m := range mappings {
				if m.InstrumentID == id {
					m.StypeIn = dbn.SType_InstrumentId
					m.Requested = symbol
					add(m)
					found = true
				}
			}
			if !found {
				add(liveSymbolMapping{
					StypeIn:      dbn.SType_InstrumentId,
					Requested:    symbol,
					RawSymbol:    symbol,
					InstrumentID: id,
					EndTs:        dbn.UNDEF_TIMESTAMP,
				})
			}
			continue
		}

		found := false
		for _, m := range mappings {
			if m.StypeIn == stypeIn && m.Requested == symbol {
				found = true
				add(m)
			}
		}
		if !found {
			notFound = append(notFound, symbol)
		}
	}
	return resolved, notFound
}

// Publish fans out a raw DBN v3 record to all connected sessions on dataset
// whose subscriptions match the record's RType and InstrumentID.
// For RType_Mbp1 (shared by mbp-1 and tbbo), Publish routes to mbp-1; use
// PublishWithSchema with dbn.Schema_Tbbo to route TBBO records.
// A SymbolMappingMsg record updates the server's live symbol table and is
// forwarded to matching sessions (including ALL_SYMBOLS and pending symbol subscriptions).
func (s *StreamServer) Publish(dataset string, rawV3 []byte) error {
	return s.PublishWithSchema(dataset, dbn.Schema_Mixed, rawV3)
}

// PublishWithSchema fans out a raw DBN v3 record with an explicit source schema
// (or dbn.Schema_Mixed to infer from RType) to all matching sessions on dataset.
func (s *StreamServer) PublishWithSchema(dataset string, schema dbn.Schema, rawV3 []byte) error {
	if len(rawV3) < dbn.RHeader_Size {
		return dbn.ErrMalformedRecord
	}
	recLen := 4 * int(rawV3[0])
	if recLen < dbn.RHeader_Size || len(rawV3) < recLen {
		return dbn.ErrMalformedRecord
	}
	rec := rawV3[:recLen]
	rtype := dbn.RType(rec[1])

	switch rtype {
	case dbn.RType_SymbolMapping:
		raw := bytes.Clone(rec)
		var sm dbn.SymbolMappingMsgV2
		if err := sm.Fill_Raw(raw); err != nil {
			return err
		}
		inType := sm.StypeIn
		if inType == dbn.SType(255) {
			inType = dbn.SType_RawSymbol
		}
		inSym := sm.StypeInSymbol
		outSym := sm.StypeOutSymbol
		if inSym == "" {
			inSym = outSym
		}
		rawSym := outSym
		if sm.StypeOut == dbn.SType_InstrumentId && inType != dbn.SType_InstrumentId && inSym != "" {
			rawSym = inSym
		}
		if rawSym == "" {
			rawSym = inSym
		}
		s.mapSymbolWithRaw(dataset, inType, inSym, rawSym, sm.Header.InstrumentID, sm.StartTs, sm.EndTs, raw)
		return nil
	case dbn.RType_System, dbn.RType_Error:
		// Gateway control records are generated per session.
		return nil
	}

	targetSchema, ok := targetSchemaForRecord(schema, rtype)
	id := binary.LittleEndian.Uint32(rec[4:8])

	var cloned []byte
	s.mu.Lock()
	ds := s.ensureDatasetLocked(dataset)
	// A mapping interval from loaded metadata takes effect when the stream
	// reaches it, before the record that crosses into it is routed.
	s.applyDueMappingsLocked(dataset, ds, dbn.RecordIndexTs(rec))
	if ok {
		for sess := range s.sessions {
			if sess.active.Load() && sess.auth != nil && sess.auth.Dataset == dataset && sess.isSubscribed(targetSchema, id) {
				if cloned == nil {
					cloned = bytes.Clone(rec)
				}
				sess.enqueueRaw(cloned)
			}
		}
	}
	s.mu.Unlock()
	return nil
}

// PrepareReader wraps r in a DbnScanner, reads its Metadata header, registers
// the dataset and symbol mappings with the server, and returns the scanner and metadata.
func (s *StreamServer) PrepareReader(r io.Reader) (*dbn.DbnScanner, *dbn.Metadata, error) {
	scanner := dbn.NewDbnScanner(r)
	meta, err := scanner.Metadata()
	if err != nil {
		return nil, nil, err
	}
	s.LoadMetadata(meta)
	return scanner, meta, nil
}

// StreamScanner reads all remaining records from scanner (upgrading v1/v2 records
// to v3) and publishes them to connected clients on meta.Dataset.
// If StreamConfig.WaitForClient is true, it waits for the first client session to
// start before consuming records.
func (s *StreamServer) StreamScanner(scanner *dbn.DbnScanner, meta *dbn.Metadata) error {
	if !s.waitClientOrClose() {
		return nil
	}
	var buf []byte
	for scanner.Next() {
		select {
		case <-s.closedCh:
			return nil
		default:
		}
		var err error
		buf, err = scanner.LastRecordV3(buf[:0])
		if err != nil {
			return err
		}
		if err := s.PublishWithSchema(meta.Dataset, meta.Schema, buf); err != nil {
			return err
		}
	}
	select {
	case <-s.closedCh:
		return nil
	default:
	}
	if err := scanner.Error(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// IngestReader reads a DBN stream (metadata header + records) from r and fans out
// its records to connected sessions.
func (s *StreamServer) IngestReader(r io.Reader) error {
	scanner, meta, err := s.PrepareReader(r)
	if err != nil {
		return err
	}
	return s.StreamScanner(scanner, meta)
}

// IngestSource reads records from src, upgrades them from version (1, 2, or 3; 0 defaults to 3)
// to v3, and publishes them under dataset and schema (use dbn.Schema_Mixed to infer from RType).
func (s *StreamServer) IngestSource(dataset string, schema dbn.Schema, version uint8, src dbn.RecordSource) error {
	if src == nil {
		return dbn.ErrNilRecordSource
	}
	s.mu.Lock()
	s.ensureDatasetLocked(dataset)
	s.mu.Unlock()

	if !s.waitClientOrClose() {
		return nil
	}
	var buf []byte
	for src.Next() {
		select {
		case <-s.closedCh:
			return nil
		default:
		}
		var err error
		buf, err = dbn.UpgradeRecordToV3(buf[:0], src.GetLastRecord(), version)
		if err != nil {
			return err
		}
		if err := s.PublishWithSchema(dataset, schema, buf); err != nil {
			return err
		}
	}
	select {
	case <-s.closedCh:
		return nil
	default:
	}
	if err := src.Error(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// targetSchemaForRecord resolves a record's source schema and RType to the single
// client subscription schema it can match. On a Schema_Mixed source, RType_Mbp1
// routes to Schema_Mbp1 only; pass an explicit Schema_Tbbo to PublishWithSchema
// to route TBBO records.
func targetSchemaForRecord(srcSchema dbn.Schema, rtype dbn.RType) (dbn.Schema, bool) {
	if srcSchema != dbn.Schema_Mixed {
		return srcSchema, true
	}
	switch rtype {
	case dbn.RType_Mbo:
		return dbn.Schema_Mbo, true
	case dbn.RType_Mbp0:
		return dbn.Schema_Trades, true
	case dbn.RType_Mbp1:
		return dbn.Schema_Mbp1, true
	case dbn.RType_Mbp10:
		return dbn.Schema_Mbp10, true
	case dbn.RType_Ohlcv1S:
		return dbn.Schema_Ohlcv1S, true
	case dbn.RType_Ohlcv1M:
		return dbn.Schema_Ohlcv1M, true
	case dbn.RType_Ohlcv1H:
		return dbn.Schema_Ohlcv1H, true
	case dbn.RType_Ohlcv1D:
		return dbn.Schema_Ohlcv1D, true
	case dbn.RType_OhlcvEod:
		return dbn.Schema_OhlcvEod, true
	case dbn.RType_Status:
		return dbn.Schema_Status, true
	case dbn.RType_InstrumentDef:
		return dbn.Schema_Definition, true
	case dbn.RType_Imbalance:
		return dbn.Schema_Imbalance, true
	case dbn.RType_Statistics:
		return dbn.Schema_Statistics, true
	case dbn.RType_Cmbp1:
		return dbn.Schema_Cmbp1, true
	case dbn.RType_Cbbo1S:
		return dbn.Schema_Cbbo1S, true
	case dbn.RType_Cbbo1M:
		return dbn.Schema_Cbbo1M, true
	case dbn.RType_Tcbbo:
		return dbn.Schema_Tcbbo, true
	case dbn.RType_Bbo1S:
		return dbn.Schema_Bbo1S, true
	case dbn.RType_Bbo1M:
		return dbn.Schema_Bbo1M, true
	default:
		return dbn.Schema_Mixed, false
	}
}

///////////////////////////////////////////////////////////////////////////////

type symbolSub struct {
	schema   dbn.Schema
	stypeIn  dbn.SType
	symbol   string
	id       uint32
	resolved bool
}

type streamSession struct {
	sessionConn
	srv *StreamServer

	active       atomic.Bool
	subMu        sync.Mutex
	streamed     map[streamKey]struct{}
	excluded     map[streamKey]struct{}
	sentMappings map[liveMappingKey]struct{}
	symbolSubs   []symbolSub

	inboxMu    sync.Mutex
	inboxQueue [][]byte
	inboxWake  chan struct{}
	lagging    bool
}

func newStreamSession(srv *StreamServer, conn net.Conn) *streamSession {
	return &streamSession{
		sessionConn:  newSessionConn(conn),
		srv:          srv,
		streamed:     make(map[streamKey]struct{}),
		excluded:     make(map[streamKey]struct{}),
		sentMappings: make(map[liveMappingKey]struct{}),
		inboxWake:    make(chan struct{}, 1),
	}
}

func (s *streamSession) run() {
	defer s.close()
	log := s.srv.cfg.Logger

	if err := s.handshake(); err != nil {
		log.Debug("[StreamServer] handshake failed", "remote", s.remoteAddr, "error", err)
		return
	}
	log.Debug("[StreamServer] session authenticated", "remote", s.remoteAddr, "session_id", s.id, "dataset", s.auth.Dataset)

	s.serveControl()
}

func (s *streamSession) handshake() error {
	cfg := s.srv.cfg
	return s.handshakeClient(cfg.LsgVersion, cfg.ApiKey, cfg.HandshakeTimeout, &s.srv.nextSessionID, func(ds string) bool {
		s.srv.mu.Lock()
		defer s.srv.mu.Unlock()
		return len(s.srv.datasets) == 0 || s.srv.datasets[ds] != nil
	})
}

func (s *streamSession) serveControl() {
	queued, ok := s.awaitStartSession()
	if !ok {
		return
	}
	defer func() {
		s.active.Store(false)
		s.closeStream()
	}()

	if err := s.startSession(queued); err != nil {
		s.srv.cfg.Logger.Debug("[StreamServer] session ended", "session_id", s.id, "error", err)
		return
	}
	if err := s.stream(); err != nil {
		s.srv.cfg.Logger.Debug("[StreamServer] session ended", "session_id", s.id, "error", err)
	}
}

func (s *streamSession) startSession(queued []controlItem) error {
	now := s.srv.cfg.Now()
	if err := s.initWriter(s.auth.Dataset, uint64(now.UnixNano()), now); err != nil {
		return err
	}

	s.active.Store(true)
	for _, item := range queued {
		if err := s.handleControl(item); err != nil {
			return err
		}
	}
	if err := s.flush(); err != nil {
		return err
	}

	s.srv.notifyClientStarted()
	// From here the session receives what is published. Whoever feeds the
	// stream can wait for this line before sending what a client must not miss.
	s.srv.cfg.Logger.Debug("[StreamServer] session started", "session_id", s.id)
	return nil
}

func (s *streamSession) handleControl(item controlItem) error {
	switch {
	case item.err != nil:
		return s.writeError(dbn.ErrorCode_InvalidSubscription, item.err.Error())
	case item.start:
		s.srv.cfg.Logger.Debug("[StreamServer] ignoring repeated start_session", "session_id", s.id)
		return nil
	case item.unsub != nil:
		return s.unsubscribe(item.unsub)
	default:
		return s.subscribe(item.sub)
	}
}

func (s *streamSession) subscribe(sub *dbn_live.SubscriptionRequestMsg) error {
	schema, err := subscriptionSchema(sub.Schema)
	if err != nil {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, err.Error())
	}
	if sub.Snapshot {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, "Snapshot subscriptions are not supported")
	}
	if !sub.Start.IsZero() {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, "Intraday replay (start) is not supported in stream mode; use replay mode")
	}

	all := slices.Contains(sub.Symbols, allSymbols)

	// Under s.srv.mu -> s.subMu (same lock order as mapSymbolWithRaw -> onNewMapping),
	// resolve against the symbol table, install streamed and pending sets, and record
	// sentMappings before any socket write so no concurrent mapping can be missed.
	s.srv.mu.Lock()
	s.subMu.Lock()
	resolved, notFound := s.srv.resolveLocked(s.auth.Dataset, sub.StypeIn, sub.Symbols)

	var badIDs []string
	if sub.StypeIn == dbn.SType_InstrumentId && len(notFound) > 0 {
		badIDs = notFound
		notFound = nil
	}

	var toSend []liveSymbolMapping
	if len(badIDs) == 0 || len(resolved) > 0 || all {
		for _, r := range resolved {
			key := liveMappingKey{stypeIn: sub.StypeIn, symbol: r.Requested, id: r.InstrumentID}
			if _, alreadySent := s.sentMappings[key]; !alreadySent {
				s.sentMappings[key] = struct{}{}
				toSend = append(toSend, r)
			}
		}
		if all {
			s.streamed[streamKey{schema: schema, all: true}] = struct{}{}
			for key := range s.excluded {
				if key.schema == schema {
					delete(s.excluded, key)
				}
			}
		} else {
			for _, r := range resolved {
				delete(s.excluded, streamKey{schema: schema, id: r.InstrumentID})
				s.streamed[streamKey{schema: schema, id: r.InstrumentID}] = struct{}{}
				if sub.StypeIn != dbn.SType_InstrumentId {
					s.upsertSymbolSubLocked(symbolSub{
						schema:   schema,
						stypeIn:  sub.StypeIn,
						symbol:   r.Requested,
						id:       r.InstrumentID,
						resolved: true,
					})
				}
			}
		}
		for _, sym := range notFound {
			s.upsertSymbolSubLocked(symbolSub{
				schema:  schema,
				stypeIn: sub.StypeIn,
				symbol:  sym,
			})
		}
	}
	s.subMu.Unlock()
	s.srv.mu.Unlock()

	if len(badIDs) > 0 {
		if err := s.writeError(dbn.ErrorCode_SymbolResolutionFailed,
			"Failed to resolve symbols: "+strings.Join(badIDs, ",")); err != nil {
			return err
		}
		if len(resolved) == 0 && !all {
			return nil
		}
	}

	nowNs := uint64(s.srv.cfg.Now().UnixNano())
	for _, r := range toSend {
		m := dbn.NewSymbolMappingMsgV2()
		m.Header.InstrumentID = r.InstrumentID
		m.Header.TsEvent = nowNs
		m.StypeIn = sub.StypeIn
		m.StypeInSymbol = r.Requested
		m.StypeOut = dbn.SType_RawSymbol
		m.StypeOutSymbol = r.RawSymbol
		m.StartTs = r.StartTs
		m.EndTs = r.EndTs
		if err := s.writeControlRecord(&m); err != nil {
			return err
		}
	}

	return s.writeSystem(dbn.SystemCode_SubscriptionAck,
		fmt.Sprintf("Subscription request %d for %s data succeeded", sub.ID, sub.Schema))
}

func (s *streamSession) upsertSymbolSubLocked(sub symbolSub) {
	for i, existing := range s.symbolSubs {
		if existing.schema == sub.schema && existing.stypeIn == sub.stypeIn && existing.symbol == sub.symbol {
			if sub.stypeIn == dbn.SType_Parent && existing.resolved && sub.resolved && existing.id != sub.id {
				continue
			}
			s.symbolSubs[i] = sub
			return
		}
	}
	s.symbolSubs = append(s.symbolSubs, sub)
}

func (s *streamSession) unsubscribe(unsub *dbn_live.UnsubscriptionRequestMsg) error {
	schema, err := subscriptionSchema(unsub.Schema)
	if err != nil {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, err.Error())
	}
	if err := validateUnsubscribeStypeIn(unsub.StypeIn); err != nil {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, err.Error())
	}

	all := slices.Contains(unsub.Symbols, allSymbols)

	s.srv.mu.Lock()
	s.subMu.Lock()
	var badIDs []string
	var resolved []liveSymbolMapping
	if all {
		for key := range s.streamed {
			if key.schema == schema {
				delete(s.streamed, key)
			}
		}
		for key := range s.excluded {
			if key.schema == schema {
				delete(s.excluded, key)
			}
		}
		keptSubs := s.symbolSubs[:0]
		for _, p := range s.symbolSubs {
			if p.schema != schema {
				keptSubs = append(keptSubs, p)
			}
		}
		clear(s.symbolSubs[len(keptSubs):])
		s.symbolSubs = keptSubs
	} else {
		var notFound []string
		resolved, notFound = s.srv.resolveLocked(s.auth.Dataset, unsub.StypeIn, unsub.Symbols)
		if unsub.StypeIn == dbn.SType_RawSymbol {
			if ds := s.srv.datasets[s.auth.Dataset]; ds != nil {
				for _, sym := range unsub.Symbols {
					for _, m := range ds.mappings {
						if m.RawSymbol == sym {
							resolved = append(resolved, m)
						}
					}
				}
			}
		}
		if unsub.StypeIn == dbn.SType_InstrumentId && len(notFound) > 0 {
			badIDs = notFound
		}
		if len(badIDs) == 0 || len(resolved) > 0 {
			_, hasAll := s.streamed[streamKey{schema: schema, all: true}]
			for _, r := range resolved {
				delete(s.streamed, streamKey{schema: schema, id: r.InstrumentID})
				if hasAll {
					s.excluded[streamKey{schema: schema, id: r.InstrumentID}] = struct{}{}
				}
			}
			keptSubs := s.symbolSubs[:0]
			for _, p := range s.symbolSubs {
				if p.schema == schema {
					if p.stypeIn == unsub.StypeIn && slices.Contains(unsub.Symbols, p.symbol) {
						continue
					}
					if p.resolved && slices.ContainsFunc(resolved, func(r liveSymbolMapping) bool {
						return r.InstrumentID == p.id
					}) {
						continue
					}
				}
				keptSubs = append(keptSubs, p)
			}
			clear(s.symbolSubs[len(keptSubs):])
			s.symbolSubs = keptSubs
		}
	}
	s.subMu.Unlock()
	s.srv.mu.Unlock()

	if len(badIDs) > 0 {
		if err := s.writeError(dbn.ErrorCode_SymbolResolutionFailed,
			"Failed to resolve symbols: "+strings.Join(badIDs, ",")); err != nil {
			return err
		}
		if len(resolved) == 0 && !all {
			return nil
		}
	}

	return s.writeSystem(dbn.SystemCode_UnsubscribeAck,
		fmt.Sprintf("Unsubscribe request for %s data succeeded", unsub.Schema))
}

// onNewMapping resolves or updates any symbol subscriptions that match entry,
// updates their (schema, InstrumentID) filter (including rolling a previously
// resolved symbol to a new InstrumentID), and forwards the mapping (preserving
// the original raw SymbolMappingMsgV2 bytes when published in-band) to sessions
// subscribed via symbol, ALL_SYMBOLS, or that InstrumentID.
func (s *streamSession) onNewMapping(entry liveSymbolMapping, raw []byte) {
	s.subMu.Lock()
	var matched []symbolSub
	for i := range s.symbolSubs {
		p := s.symbolSubs[i]
		match := (p.stypeIn == entry.StypeIn && p.symbol == entry.Requested) ||
			(p.stypeIn == dbn.SType_RawSymbol && p.symbol == entry.RawSymbol)
		if !match {
			continue
		}
		oldID := p.id
		wasResolved := p.resolved
		if wasResolved && p.stypeIn == dbn.SType_Parent && oldID != entry.InstrumentID {
			s.upsertSymbolSubLocked(symbolSub{
				schema:   p.schema,
				stypeIn:  p.stypeIn,
				symbol:   p.symbol,
				id:       entry.InstrumentID,
				resolved: true,
			})
		} else {
			s.symbolSubs[i].id = entry.InstrumentID
			s.symbolSubs[i].resolved = true
			if wasResolved && oldID != entry.InstrumentID {
				stillUsed := false
				for j, other := range s.symbolSubs {
					if j != i && other.schema == p.schema && other.resolved && other.id == oldID {
						stillUsed = true
						break
					}
				}
				if !stillUsed {
					delete(s.streamed, streamKey{schema: p.schema, id: oldID})
				}
			}
		}
		delete(s.excluded, streamKey{schema: p.schema, id: entry.InstrumentID})
		s.streamed[streamKey{schema: p.schema, id: entry.InstrumentID}] = struct{}{}
		matched = append(matched, p)
	}

	// Also forward mappings to sessions subscribed to ALL_SYMBOLS or already
	// streaming this InstrumentID, so they receive symbology updates.
	subscribedToIDOrAll := false
	for key := range s.streamed {
		if key.id == entry.InstrumentID {
			subscribedToIDOrAll = true
			break
		}
		if key.all {
			if _, excl := s.excluded[streamKey{schema: key.schema, id: entry.InstrumentID}]; !excl {
				subscribedToIDOrAll = true
				break
			}
		}
	}

	if raw != nil {
		shouldSend := false
		for _, p := range matched {
			key := liveMappingKey{stypeIn: p.stypeIn, symbol: p.symbol, id: entry.InstrumentID}
			if _, dup := s.sentMappings[key]; !dup {
				s.sentMappings[key] = struct{}{}
				shouldSend = true
			}
		}
		entryKey := liveMappingKey{stypeIn: entry.StypeIn, symbol: entry.Requested, id: entry.InstrumentID}
		if len(matched) == 0 && subscribedToIDOrAll {
			if _, dup := s.sentMappings[entryKey]; !dup {
				s.sentMappings[entryKey] = struct{}{}
				shouldSend = true
			}
		}
		if shouldSend {
			s.sentMappings[entryKey] = struct{}{}
			if entry.RawSymbol != "" {
				s.sentMappings[liveMappingKey{stypeIn: dbn.SType_RawSymbol, symbol: entry.RawSymbol, id: entry.InstrumentID}] = struct{}{}
			}
		}
		s.subMu.Unlock()
		if shouldSend {
			s.enqueueControlRaw(raw)
		}
		return
	}

	var toSend []liveSymbolMapping
	for _, p := range matched {
		key := liveMappingKey{stypeIn: p.stypeIn, symbol: p.symbol, id: entry.InstrumentID}
		if _, dup := s.sentMappings[key]; !dup {
			s.sentMappings[key] = struct{}{}
			m := entry
			m.StypeIn = p.stypeIn
			m.Requested = p.symbol
			toSend = append(toSend, m)
		}
	}
	if len(matched) == 0 && subscribedToIDOrAll {
		key := liveMappingKey{stypeIn: entry.StypeIn, symbol: entry.Requested, id: entry.InstrumentID}
		if _, dup := s.sentMappings[key]; !dup {
			s.sentMappings[key] = struct{}{}
			toSend = append(toSend, entry)
		}
	}
	s.subMu.Unlock()

	nowNs := uint64(s.srv.cfg.Now().UnixNano())
	for _, item := range toSend {
		m := dbn.NewSymbolMappingMsgV2()
		m.Header.InstrumentID = item.InstrumentID
		m.Header.TsEvent = nowNs
		m.StypeIn = item.StypeIn
		m.StypeInSymbol = item.Requested
		m.StypeOut = dbn.SType_RawSymbol
		m.StypeOutSymbol = item.RawSymbol
		m.StartTs = item.StartTs
		m.EndTs = item.EndTs
		s.enqueueControlRaw(m.AppendRaw(nil))
	}
}

// isSubscribed reports whether the session is subscribed to (targetSchema, id).
func (s *streamSession) isSubscribed(targetSchema dbn.Schema, id uint32) bool {
	s.subMu.Lock()
	_, matched := s.streamed[streamKey{schema: targetSchema, id: id}]
	if !matched {
		if _, all := s.streamed[streamKey{schema: targetSchema, all: true}]; all {
			_, excl := s.excluded[streamKey{schema: targetSchema, id: id}]
			matched = !excl
		}
	}
	s.subMu.Unlock()
	return matched
}

func (s *streamSession) signalInbox() {
	select {
	case s.inboxWake <- struct{}{}:
	default:
	}
}

func (s *streamSession) encodeSystemRaw(code dbn.SystemCode, msg string) []byte {
	return encodeSystemRecord(nil, uint64(s.srv.cfg.Now().UnixNano()), code, msg)
}

func (s *streamSession) encodeErrorRaw(code dbn.ErrorCode, msg string) []byte {
	return encodeErrorRecord(nil, uint64(s.srv.cfg.Now().UnixNano()), code, msg)
}

// enqueueControlRaw appends a control or symbol-mapping record to the session's
// inbox queue without ever dropping it under slow_reader_behavior=skip.
func (s *streamSession) enqueueControlRaw(raw []byte) {
	s.inboxMu.Lock()
	if len(s.inboxQueue) >= s.srv.cfg.MaxBufferSize {
		s.inboxQueue = nil
		s.active.Store(false)
		s.inboxMu.Unlock()
		s.close()
		return
	}
	s.inboxQueue = append(s.inboxQueue, raw)
	s.inboxMu.Unlock()
	s.signalInbox()
}

// enqueueRaw adds a data record to the session's inbox queue without blocking the
// publisher goroutine or other sessions. When the queued backlog reaches BufferSize,
// it appends a SlowReaderWarning SystemMsg in-stream at the point of lag once per
// episode; with slow_reader_behavior=skip it also appends a SkippedRecordsAfterSlowReading
// ErrorMsg right at the gap and drops incoming data records until the session catches up,
// while with warn (the default) it queues the record up to MaxBufferSize (disconnecting
// the session if it exceeds MaxBufferSize so a stalled client cannot exhaust memory).
func (s *streamSession) enqueueRaw(raw []byte) {
	s.inboxMu.Lock()
	if s.lagging && s.auth != nil && s.auth.SlowReaderBehavior == dbn.SlowReaderBehavior_Skip {
		s.inboxMu.Unlock()
		s.signalInbox()
		return
	}
	if len(s.inboxQueue) >= s.srv.cfg.BufferSize {
		if !s.lagging {
			s.lagging = true
			s.inboxQueue = append(s.inboxQueue,
				s.encodeSystemRaw(dbn.SystemCode_SlowReaderWarning, "Warning: slow reading"))
			if s.auth != nil && s.auth.SlowReaderBehavior == dbn.SlowReaderBehavior_Skip {
				s.inboxQueue = append(s.inboxQueue,
					s.encodeErrorRaw(dbn.ErrorCode_SkippedRecordsAfterSlowReading, "Skipped records after slow reading"))
			}
		}
		if s.auth != nil && s.auth.SlowReaderBehavior == dbn.SlowReaderBehavior_Skip {
			s.inboxMu.Unlock()
			s.signalInbox()
			return
		}
		if len(s.inboxQueue) >= s.srv.cfg.MaxBufferSize {
			s.inboxQueue = nil
			s.active.Store(false)
			s.inboxMu.Unlock()
			s.close()
			return
		}
	}
	s.inboxQueue = append(s.inboxQueue, raw)
	s.inboxMu.Unlock()
	s.signalInbox()
}

func (s *streamSession) popInbox() (raw []byte, ok bool) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	if len(s.inboxQueue) == 0 {
		return nil, false
	}
	raw = s.inboxQueue[0]
	s.inboxQueue[0] = nil
	s.inboxQueue = s.inboxQueue[1:]
	if len(s.inboxQueue) == 0 {
		s.inboxQueue = nil
	}
	return raw, true
}

func (s *streamSession) onInboxFlushed() {
	s.inboxMu.Lock()
	if len(s.inboxQueue) == 0 {
		s.lagging = false
	} else {
		s.signalInbox()
	}
	s.inboxMu.Unlock()
}

func (s *streamSession) drainInboxBatch(limit int) error {
	for count := 0; limit <= 0 || count < limit; count++ {
		raw, ok := s.popInbox()
		if !ok {
			break
		}
		if err := s.writeRecord(raw); err != nil {
			return err
		}
	}
	return nil
}

func (s *streamSession) reportUnresolvedPending() error {
	s.subMu.Lock()
	seen := map[string]struct{}{}
	var missing []string
	kept := s.symbolSubs[:0]
	for _, p := range s.symbolSubs {
		if p.resolved {
			kept = append(kept, p)
			continue
		}
		if _, dup := seen[p.symbol]; !dup {
			seen[p.symbol] = struct{}{}
			missing = append(missing, p.symbol)
		}
	}
	clear(s.symbolSubs[len(kept):])
	s.symbolSubs = kept
	s.subMu.Unlock()
	if len(missing) == 0 {
		return nil
	}
	return s.writeError(dbn.ErrorCode_SymbolResolutionFailed,
		"Failed to resolve symbols: "+strings.Join(missing, ","))
}

func (s *streamSession) stream() error {
	inputEnded := s.srv.inputEndedCh
	for {
		now := s.srv.cfg.Now()
		hbDue := s.lastWrite.Add(s.heartbeat)
		if !now.Before(hbDue) {
			if err := s.writeSystem(dbn.SystemCode_Heartbeat, "Heartbeat"); err != nil {
				return err
			}
			if err := s.flush(); err != nil {
				return err
			}
			continue
		}

		sleep := hbDue.Sub(now)
		if s.srv.customNow {
			sleep = min(sleep, maxWaitSlice)
		}
		timer := time.NewTimer(sleep)
		select {
		case <-s.inboxWake:
			timer.Stop()
			if err := s.drainInboxBatch(s.srv.cfg.BufferSize); err != nil {
				return err
			}
			if err := s.flush(); err != nil {
				return err
			}
			s.onInboxFlushed()
		case item := <-s.control:
			timer.Stop()
			if err := s.drainInboxBatch(0); err != nil {
				return err
			}
			s.onInboxFlushed()
			if err := s.handleControl(item); err != nil {
				return err
			}
			if err := s.flush(); err != nil {
				return err
			}
		case <-inputEnded:
			timer.Stop()
			if err := s.drainInboxBatch(0); err != nil {
				return err
			}
			s.onInboxFlushed()
			if err := s.reportUnresolvedPending(); err != nil {
				return err
			}
			if s.srv.cfg.AtEnd == AtEndClose {
				if err := s.writeSystem(dbn.SystemCode_Unset, "End of stream data"); err != nil {
					return err
				}
				return s.flush()
			}
			if err := s.flush(); err != nil {
				return err
			}
			inputEnded = nil // hold open, sending heartbeats and serving future Publish calls
		case <-s.readerDone:
			timer.Stop()
			return errClientGone
		case <-s.srv.closedCh:
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func (s *streamSession) writeSystem(code dbn.SystemCode, msg string) error {
	now := s.srv.cfg.Now()
	return s.writeSystemAt(uint64(now.UnixNano()), now, code, msg)
}

func (s *streamSession) writeError(code dbn.ErrorCode, msg string) error {
	now := s.srv.cfg.Now()
	return s.writeErrorAt(uint64(now.UnixNano()), now, code, msg)
}

func (s *streamSession) writeControlRecord(r any) error {
	return s.writeControlRecordAt(r, s.srv.cfg.Now())
}

func (s *streamSession) writeRecord(raw []byte) error {
	return s.writeRecordAt(raw, s.srv.cfg.Now())
}
