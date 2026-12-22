// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
)

// defaultHeartbeatInterval applies when the auth request has no heartbeat_interval_s.
const defaultHeartbeatInterval = 30 * time.Second

// sessionWriteBufferSize is the size of a session's output buffer.
const sessionWriteBufferSize = 64 * 1024

// maxWaitSlice bounds each sleep while pacing, so that a change in what
// ServerConfig.Now reports (such as a test clock being advanced) is noticed promptly.
const maxWaitSlice = 50 * time.Millisecond

// errClientGone reports that the client's side of the connection has ended, or
// that the server is closing it.
var errClientGone = errors.New("client disconnected")

///////////////////////////////////////////////////////////////////////////////

// controlItem is one parsed client control message.
type controlItem struct {
	sub   *dbn_live.SubscriptionRequestMsg   // a complete subscription
	unsub *dbn_live.UnsubscriptionRequestMsg // a complete unsubscription
	err   error                              // an unparseable line
	start bool                               // start_session
}

// subscriptionAssembler merges is_last=0 chunks into one subscription or unsubscription.
type subscriptionAssembler struct {
	pending      *dbn_live.SubscriptionRequestMsg
	pendingUnsub *dbn_live.UnsubscriptionRequestMsg
}

// parse interprets a control line. It returns ok=false for a subscription or
// unsubscription chunk that awaits more chunks.
func (a *subscriptionAssembler) parse(line []byte) (item controlItem, ok bool) {
	if _, err := dbn_live.ParseSessionStartMsg(line); err == nil {
		return controlItem{start: true}, true
	}
	trimmed := bytes.TrimRight(line, "\r\n")
	first, _, _ := bytes.Cut(trimmed, []byte{'|'})
	if string(first) == "unsubscribe" {
		unsub, err := dbn_live.ParseUnsubscriptionRequestMsg(line)
		if err != nil {
			a.pending = nil
			a.pendingUnsub = nil
			return controlItem{err: err}, true
		}
		if a.pending != nil {
			a.pending = nil
			a.pendingUnsub = nil
			return controlItem{err: errors.New("incomplete subscription request before unsubscribe")}, true
		}
		if a.pendingUnsub != nil {
			a.pendingUnsub.Symbols = append(a.pendingUnsub.Symbols, unsub.Symbols...)
		} else {
			a.pendingUnsub = unsub
		}
		if unsub.Partial {
			return controlItem{}, false
		}
		return controlItem{unsub: a.takeUnsub()}, true
	}
	sub, err := dbn_live.ParseSubscriptionRequestMsg(line)
	if err != nil {
		a.pending = nil
		a.pendingUnsub = nil
		return controlItem{err: err}, true
	}
	if a.pendingUnsub != nil {
		a.pending = nil
		a.pendingUnsub = nil
		return controlItem{err: errors.New("incomplete unsubscription request before subscribe")}, true
	}
	if a.pending != nil {
		a.pending.Symbols = append(a.pending.Symbols, sub.Symbols...)
	} else {
		a.pending = sub
	}
	if sub.Partial {
		return controlItem{}, false
	}
	return controlItem{sub: a.take()}, true
}

// take returns and clears the pending subscription, or nil.
func (a *subscriptionAssembler) take() *dbn_live.SubscriptionRequestMsg {
	sub := a.pending
	a.pending = nil
	if sub != nil {
		sub.Partial = false
	}
	return sub
}

// takeUnsub returns and clears the pending unsubscription, or nil.
func (a *subscriptionAssembler) takeUnsub() *dbn_live.UnsubscriptionRequestMsg {
	unsub := a.pendingUnsub
	a.pendingUnsub = nil
	if unsub != nil {
		unsub.Partial = false
	}
	return unsub
}

// validateUnsubscribeStypeIn checks that stypeIn is one of the STypes supported
// by the Live gateway's unsubscribe message.
func validateUnsubscribeStypeIn(stypeIn dbn.SType) error {
	switch stypeIn {
	case dbn.SType_RawSymbol, dbn.SType_Parent, dbn.SType_InstrumentId:
		return nil
	default:
		return fmt.Errorf("unsupported stype_in %s for unsubscribe", stypeIn)
	}
}

// subscriptionSources is what is needed to re-add a subscription's sources on a new lap.
type subscriptionSources struct {
	schema  dbn.Schema
	files   []indexedFile
	ids     map[uint32][]tsRange // nil means all instruments (ALL_SYMBOLS)
	exclude map[uint32][]tsRange // with nil ids, instrument intervals already streamed otherwise
}

// streamKey identifies one instrument's stream in one schema, or with all set,
// the stream of every instrument in the schema (ALL_SYMBOLS). A session
// streams each at most once, however many subscriptions request it.
type streamKey struct {
	schema dbn.Schema
	id     uint32
	all    bool
}

// replaySub tracks an intraday replay subscription (one with a start) until
// it catches up with the playback clock. A replay whose start is at or after
// the current playback time has nothing to replay, so it completes at once and
// its records then arrive as live data.
type replaySub struct {
	schema  string
	sources []*fileSource
	done    bool // ReplayCompleted has been sent
}

// caughtUp reports whether every source of the replay is exhausted or has its
// next record at or after the wire time now. It must be called when no source
// has an emitted record still pending its advance (that is, after PeekTs).
func (r *replaySub) caughtUp(now uint64) bool {
	for _, src := range r.sources {
		if !src.exhausted && src.head < now {
			return false
		}
	}
	return true
}

// recTsAt converts a wire timestamp to a recorded one, clamping at zero.
func recTsAt(wireTs int64, offset int64) uint64 {
	return uint64(max(wireTs-offset, 0))
}

///////////////////////////////////////////////////////////////////////////////

// serveControl queues control messages until start_session, then streams.
func (s *session) serveControl() {
	queued, ok := s.awaitStartSession()
	if !ok {
		return
	}
	defer func() {
		s.closeStream()
		for _, src := range s.sources {
			src.close()
		}
	}()

	if err := s.startSession(queued); err != nil {
		s.srv.cfg.Logger.Debug("[Server] session ended", "session_id", s.id, "error", err)
		return
	}
	if err := s.stream(); err != nil {
		s.srv.cfg.Logger.Debug("[Server] session ended", "session_id", s.id, "error", err)
	}
}

// startSession sets up the output and clock, writes the metadata, and handles
// the subscriptions queued before start_session.
func (s *session) startSession(queued []controlItem) error {
	cfg := s.srv.cfg
	dataset := s.auth.Dataset
	if cfg.Clock == ClockSession || cfg.Rate == 0 {
		firstTs, lastTs := s.srv.index.timeline(dataset)
		s.clock = newPlaybackClock(cfg, firstTs, lastTs, cfg.Now())
		s.joinWire = s.clock.startWire
	} else {
		// Join the shared feed wherever it is now, on the lap it is playing.
		s.clock = s.srv.clocks[dataset]
		s.joinWire = s.clock.wireNow()
		s.lap = s.clock.lapAt(s.joinWire)
		s.joinLap = s.lap
	}
	s.streamedAll = make(map[dbn.Schema]bool)
	s.streamed = make(map[streamKey][]tsRange)
	s.excluded = make(map[streamKey][]tsRange)
	s.merger = dbn.NewTemporalMerger()

	// Send the metadata now: resolving the queued subscriptions may scan the
	// files for a while, and the client should not wait on it for the metadata.
	if err := s.initWriter(dataset, s.joinWire, cfg.Now()); err != nil {
		return err
	}

	for _, item := range queued {
		if err := s.handleControl(item, true); err != nil {
			return err
		}
	}
	s.streamStart = cfg.Now()
	return s.flush()
}

// handleControl acts on one control message.
func (s *session) handleControl(item controlItem, beforeStart bool) error {
	switch {
	case item.err != nil:
		return s.writeError(dbn.ErrorCode_InvalidSubscription, item.err.Error())
	case item.start:
		s.srv.cfg.Logger.Debug("[Server] ignoring repeated start_session", "session_id", s.id)
		return nil
	case item.unsub != nil:
		return s.unsubscribe(item.unsub)
	default:
		return s.subscribe(item.sub, beforeStart)
	}
}

// uncoveredRanges returns the sub-intervals of want that are not yet streamed
// for (schema, id), taking both explicit s.streamed intervals and s.streamedAll
// (minus s.excluded) into account.
func (s *session) uncoveredRanges(schema dbn.Schema, id uint32, want []tsRange) []tsRange {
	key := streamKey{schema: schema, id: id}
	if s.streamedAll[schema] {
		// Under ALL_SYMBOLS, only the currently excluded sub-intervals of want are not yet streamed.
		excl := s.excluded[key]
		if len(excl) == 0 {
			return nil
		}
		var out []tsRange
		for _, w := range want {
			wEnd := w.end
			if wEnd == 0 {
				wEnd = dbn.UNDEF_TIMESTAMP
			}
			for _, ex := range excl {
				exEnd := ex.end
				if exEnd == 0 {
					exEnd = dbn.UNDEF_TIMESTAMP
				}
				start := max(w.start, ex.start)
				end := min(wEnd, exEnd)
				if start < end {
					out = append(out, tsRange{start: start, end: end})
				}
			}
		}
		return subtractRanges(out, s.streamed[key])
	}
	return subtractRanges(want, s.streamed[key])
}

// subscribe resolves a subscription, writes its mappings and ack or errors,
// and adds its sources to the merge. Its records start at the session's join
// point if it was made before start_session, at the current playback time if
// made after, or at its own start for an intraday replay.
func (s *session) subscribe(sub *dbn_live.SubscriptionRequestMsg, beforeStart bool) error {
	dataset := s.auth.Dataset
	schema, err := subscriptionSchema(sub.Schema)
	if err != nil {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, err.Error())
	}
	files := s.srv.index.files(dataset, schema)
	if len(files) == 0 {
		msg := fmt.Sprintf("No data for schema %s in dataset %s", sub.Schema, dataset)
		if len(s.srv.index.files(dataset, dbn.Schema_Mixed)) > 0 {
			msg += " (its schema-mixed files are not yet routable; split them by schema)"
		}
		return s.writeError(dbn.ErrorCode_InvalidSubscription, msg)
	}
	if sub.Snapshot {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, "Snapshot subscriptions are not supported")
	}

	resolved, notFound := s.srv.index.resolve(dataset, schema, sub.StypeIn, sub.Symbols)
	// ALL_SYMBOLS streams every instrument in the files, whether or not they have mappings.
	all := slices.Contains(sub.Symbols, allSymbols)
	// Every source in the merge shares the session's current lap, which may
	// differ from the shared clock's (a session moves to the next lap as soon as
	// its data runs out). A subscription made after that lap's data has passed
	// reads nothing until the next lap re-adds it from the beginning.
	offset := s.clock.wireOffset(s.lap)
	ids := make(map[uint32][]tsRange, len(resolved))
	for _, r := range resolved {
		// An instrument ID that no file maps has no dates: it is open-ended.
		startNs, endNs := uint64(0), uint64(dbn.UNDEF_TIMESTAMP)
		mapStart, mapEnd := startNs, endNs
		if r.StartDate != 0 {
			startNs = dateMidnightNs(r.StartDate)
			mapStart = addOffset(startNs, offset)
		}
		if r.EndDate != 0 {
			endNs = dateMidnightNs(r.EndDate)
			mapEnd = addOffset(endNs, offset)
		}
		if sub.StypeIn == dbn.SType_InstrumentId {
			ids[r.InstrumentID] = []tsRange{{start: 0, end: dbn.UNDEF_TIMESTAMP}}
		} else {
			ids[r.InstrumentID] = append(ids[r.InstrumentID], tsRange{start: startNs, end: endNs})
		}
		m := dbn.NewSymbolMappingMsgV2()
		m.Header.InstrumentID = r.InstrumentID
		m.Header.TsEvent = s.clock.wireNow()
		m.StypeIn = sub.StypeIn
		m.StypeInSymbol = r.Requested
		m.StypeOut = dbn.SType_RawSymbol
		m.StypeOutSymbol = r.RawSymbol
		m.StartTs = mapStart
		m.EndTs = mapEnd
		if err := s.writeControlRecord(&m); err != nil {
			return err
		}
	}
	if len(notFound) > 0 {
		if err := s.writeError(dbn.ErrorCode_SymbolResolutionFailed,
			"Failed to resolve symbols: "+strings.Join(notFound, ",")); err != nil {
			return err
		}
	}
	if len(resolved) == 0 && !all {
		return nil
	}
	if err := s.writeSystem(dbn.SystemCode_SubscriptionAck,
		fmt.Sprintf("Subscription request %d for %s data succeeded", sub.ID, sub.Schema)); err != nil {
		return err
	}

	fromWire := int64(s.joinWire)
	if !beforeStart {
		fromWire = int64(s.clock.wireNow())
	}
	var replay *replaySub
	if !sub.Start.IsZero() {
		fromWire = sub.Start.UnixNano()
		replay = &replaySub{schema: sub.Schema}
		s.replays = append(s.replays, replay)
	}

	// Only add streams (and timestamp intervals) this session is not already sending.
	var subSrc subscriptionSources
	if all {
		if s.streamedAll[schema] {
			newIDs := make(map[uint32][]tsRange)
			for key, excl := range s.excluded {
				if key.schema == schema && len(excl) > 0 {
					delete(s.excluded, key)
					s.streamed[key] = append(s.streamed[key], excl...)
					newIDs[key.id] = slices.Clone(excl)
				}
			}
			if len(newIDs) == 0 {
				return nil
			}
			subSrc = subscriptionSources{schema: schema, files: files, ids: newIDs}
		} else {
			s.streamedAll[schema] = true
			exclude := make(map[uint32][]tsRange)
			for key, ranges := range s.streamed {
				if key.schema == schema && len(ranges) > 0 {
					exclude[key.id] = slices.Clone(ranges)
				}
			}
			subSrc = subscriptionSources{schema: schema, files: files, exclude: exclude}
		}
	} else {
		newIDs := make(map[uint32][]tsRange, len(ids))
		for id, want := range ids {
			key := streamKey{schema: schema, id: id}
			uncovered := s.uncoveredRanges(schema, id, want)
			if len(uncovered) > 0 {
				s.excluded[key] = subtractRanges(s.excluded[key], uncovered)
				if len(s.excluded[key]) == 0 {
					delete(s.excluded, key)
				}
				s.streamed[key] = append(s.streamed[key], uncovered...)
				newIDs[id] = uncovered
			}
		}
		if len(newIDs) == 0 {
			return nil
		}
		subSrc = subscriptionSources{schema: schema, files: files, ids: newIDs}
	}
	s.subs = append(s.subs, subSrc)
	fromRecTs := recTsAt(fromWire, offset)
	if fromRecTs <= s.clock.firstTs {
		// Starting at or before the dataset's first record means every record.
		// The cutoff compares ts_event, which can precede the start of the
		// timeline because files are cut by ts_recv, so applying it here
		// would drop the earliest records.
		fromRecTs = 0
	}
	return s.addSources(subSrc, fromRecTs, offset, replay)
}

// unsubscribe removes the requested symbols (or ALL_SYMBOLS) for unsub.Schema
// from the session's active streams and acknowledges with SystemCode_UnsubscribeAck.
func (s *session) unsubscribe(unsub *dbn_live.UnsubscriptionRequestMsg) error {
	schema, err := subscriptionSchema(unsub.Schema)
	if err != nil {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, err.Error())
	}
	if err := validateUnsubscribeStypeIn(unsub.StypeIn); err != nil {
		return s.writeError(dbn.ErrorCode_InvalidSubscription, err.Error())
	}

	all := slices.Contains(unsub.Symbols, allSymbols)
	if all {
		delete(s.streamedAll, schema)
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
		keptSubs := s.subs[:0]
		for _, sub := range s.subs {
			if sub.schema != schema {
				keptSubs = append(keptSubs, sub)
			}
		}
		clear(s.subs[len(keptSubs):])
		s.subs = keptSubs

		for _, src := range s.sources {
			if src.schema == schema {
				src.canceled = true
				src.close()
				src.exhausted = true
			}
		}
	} else {
		unsubIDs := make(map[uint32][]tsRange)
		var badIDs []string
		if unsub.StypeIn == dbn.SType_InstrumentId {
			for _, sym := range unsub.Symbols {
				id64, err := strconv.ParseUint(sym, 10, 32)
				if err != nil {
					badIDs = append(badIDs, sym)
					continue
				}
				unsubIDs[uint32(id64)] = []tsRange{{start: 0, end: dbn.UNDEF_TIMESTAMP}}
			}
		} else {
			resolved, _ := s.srv.index.resolve(s.auth.Dataset, schema, unsub.StypeIn, unsub.Symbols)
			for _, r := range resolved {
				unsubIDs[r.InstrumentID] = append(unsubIDs[r.InstrumentID], tsRange{
					start: dateMidnightNs(r.StartDate),
					end:   dateMidnightNs(r.EndDate),
				})
			}
		}
		if len(badIDs) > 0 {
			if err := s.writeError(dbn.ErrorCode_SymbolResolutionFailed,
				"Failed to resolve symbols: "+strings.Join(badIDs, ",")); err != nil {
				return err
			}
			if len(unsubIDs) == 0 {
				return nil
			}
		}

		hasAll := s.streamedAll[schema]
		for id, drops := range unsubIDs {
			key := streamKey{schema: schema, id: id}
			s.streamed[key] = subtractRanges(s.streamed[key], drops)
			if len(s.streamed[key]) == 0 {
				delete(s.streamed, key)
			}
			if hasAll {
				s.excluded[key] = append(s.excluded[key], drops...)
			}
		}

		keptSubs := s.subs[:0]
		for _, sub := range s.subs {
			if sub.schema != schema {
				keptSubs = append(keptSubs, sub)
				continue
			}
			if sub.ids != nil {
				for id, drops := range unsubIDs {
					if ranges, ok := sub.ids[id]; ok {
						rem := subtractRanges(ranges, drops)
						if len(rem) == 0 {
							delete(sub.ids, id)
						} else {
							sub.ids[id] = rem
						}
					}
				}
				if len(sub.ids) > 0 {
					keptSubs = append(keptSubs, sub)
				}
			} else {
				if sub.exclude == nil {
					sub.exclude = make(map[uint32][]tsRange)
				}
				for id, drops := range unsubIDs {
					sub.exclude[id] = append(sub.exclude[id], drops...)
				}
				keptSubs = append(keptSubs, sub)
			}
		}
		clear(s.subs[len(keptSubs):])
		s.subs = keptSubs

		for _, src := range s.sources {
			if src.schema == schema && src.ids != nil && len(src.ids) == 0 {
				src.canceled = true
				src.close()
				src.exhausted = true
			}
		}
	}

	if err := s.rebuildMerger(); err != nil {
		return err
	}
	return s.writeSystem(dbn.SystemCode_UnsubscribeAck,
		fmt.Sprintf("Unsubscribe request for %s data succeeded", unsub.Schema))
}

// rebuildMerger reconstructs s.merger after an unsubscription modifies source
// filters. Sources whose prefetched record is still subscribed keep it;
// sources whose prefetched record was unsubscribed advance to their next
// subscribed record.
func (s *session) rebuildMerger() error {
	s.merger = dbn.NewTemporalMerger()
	for _, src := range s.sources {
		src.reuseCurrent = src.keepsCurrent()
		if !src.reuseCurrent && !src.exhausted {
			s.needsInitScan = true
		}
		if _, err := s.merger.Add(src); err != nil {
			return fmt.Errorf("add source: %w", s.failInternal(err))
		}
	}
	if len(s.replays) > 0 {
		kept := s.replays[:0]
		for _, r := range s.replays {
			active := false
			for _, src := range r.sources {
				if !src.canceled {
					active = true
					break
				}
			}
			if active {
				kept = append(kept, r)
			}
		}
		clear(s.replays[len(kept):])
		s.replays = kept
	}
	return nil
}

// fileOverlapsSub reports whether file f with timeline tl can contain any
// record at or after fromRecTs matching sub.ids.
func fileOverlapsSub(tl fileTimeline, fromRecTs uint64, ids map[uint32][]tsRange) bool {
	if tl.lastTs < fromRecTs {
		return false
	}
	if ids == nil {
		return true
	}
	for _, ranges := range ids {
		for _, r := range ranges {
			if r.overlaps(tl.firstTs, tl.lastTs) {
				return true
			}
		}
	}
	return false
}

// addSources partitions the relevant files of sub into non-overlapping chains
// and adds one lazy fileSource per chain to the merge, attributing them to
// replay if it is not nil. Files whose timeline ends before fromRecTs or does
// not overlap sub.ids are skipped without opening them.
//
// s.sources is appended in the same order as merger.Add, so a merger source
// index is also an index into s.sources.
func (s *session) addSources(sub subscriptionSources, fromRecTs uint64, wireOffset int64, replay *replaySub) error {
	timelines := s.srv.index.timelines
	var active []indexedFile
	for _, f := range sub.files {
		if fileOverlapsSub(timelines[f.Path], fromRecTs, sub.ids) {
			active = append(active, f)
		}
	}
	if len(active) == 0 {
		return nil
	}
	slices.SortFunc(active, func(a, b indexedFile) int {
		ta, tb := timelines[a.Path], timelines[b.Path]
		if ta.firstTs != tb.firstTs {
			if ta.firstTs < tb.firstTs {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})

	var chains [][]indexedFile
	for _, f := range active {
		tl := timelines[f.Path]
		placed := false
		for i := range chains {
			last := chains[i][len(chains[i])-1]
			lastTl := timelines[last.Path]
			if lastTl.lastTs <= tl.firstTs {
				chains[i] = append(chains[i], f)
				placed = true
				break
			}
		}
		if !placed {
			chains = append(chains, []indexedFile{f})
		}
	}

	for _, chain := range chains {
		src := newFileSource(chain, sub.ids, sub.exclude, fromRecTs, wireOffset, s.onSourceScan)
		src.replay = replay
		if replay != nil {
			replay.sources = append(replay.sources, src)
		}
		s.sources = append(s.sources, src)
		if _, err := s.merger.Add(src); err != nil {
			return fmt.Errorf("add source: %w", s.failInternal(err))
		}
	}
	s.needsInitScan = true
	return nil
}

// onSourceScan is called when fileSource.Next scans past non-matching records.
// It flushes any buffered output before a potentially long scan and services
// heartbeats and disconnects during long scans.
func (s *session) onSourceScan() error {
	if s.dirty {
		if err := s.flush(); err != nil {
			return err
		}
	}
	now := s.srv.cfg.Now()
	if !now.Before(s.lastWrite.Add(s.heartbeat)) {
		if err := s.writeSystem(dbn.SystemCode_Heartbeat, "Heartbeat"); err != nil {
			return err
		}
		if err := s.flush(); err != nil {
			return err
		}
	}
	select {
	case <-s.readerDone:
		return errClientGone
	case <-s.srv.closedCh:
		return errClientGone
	default:
		return nil
	}
}

// dateMidnightNs returns UTC midnight of a YYYYMMDD date in UNIX nanoseconds.
func dateMidnightNs(date uint32) uint64 {
	t := time.Date(int(date/10000), time.Month(date/100%100), int(date%100), 0, 0, 0, 0, time.UTC)
	return uint64(t.UnixNano())
}

// stream writes the merged records, paced by the clock, until the session ends.
//
// It waits on the next record's timestamp with PeekTs before taking it, so no
// record is held while waiting: a subscription added during the wait joins the
// merge and its earlier records (such as an intraday replay) go first.
func (s *session) stream() error {
	for {
		ts, ok := s.merger.PeekTs()
		if s.needsInitScan {
			s.streamStart = s.srv.cfg.Now()
			s.needsInitScan = false
		}
		if err := s.merger.Error(); err != nil {
			if errors.Is(err, errClientGone) {
				return nil
			}
			// Before completeReplays: a failed source is exhausted, not caught up.
			return s.failInternal(err)
		}
		if err := s.completeReplays(); err != nil {
			return err
		}
		if !ok {
			done, err := s.endOfData()
			if done || err != nil {
				return err
			}
			continue
		}

		woke, err := s.wait(s.clock.dueWall(ts))
		if err != nil {
			return err
		}
		if woke || !s.merger.Next() {
			continue // re-evaluate the merge
		}
		raw := s.merger.GetLastRecord()
		s.lapRecords++
		drop, err := s.checkSlowReader(raw)
		if err != nil {
			return err
		}
		if drop {
			continue
		}
		if err := s.writeRecord(raw); err != nil {
			return err
		}
	}
}

// completeReplays sends ReplayCompleted for each replay subscription that has
// caught up with the playback clock. It must be called after PeekTs.
func (s *session) completeReplays() error {
	if len(s.replays) == 0 {
		return nil
	}
	now := s.clock.wireNow()
	pending := s.replays[:0]
	for _, r := range s.replays {
		if !r.caughtUp(now) {
			pending = append(pending, r)
			continue
		}
		r.done = true
		if err := s.writeSystem(dbn.SystemCode_ReplayCompleted, fmt.Sprintf("Finished %s replay", r.schema)); err != nil {
			return err
		}
	}
	clear(s.replays[len(pending):])
	s.replays = pending
	return nil
}

// checkSlowReader applies the slow-reader policy to raw, the record just taken
// from the merge. When it is more than SlowReaderLag past its due time, the
// first such record of a lag episode triggers a SlowReaderWarning (and, with
// slow_reader_behavior=skip, a SkippedRecordsAfterSlowReading ErrorMsg), and with
// slow_reader_behavior=skip the record is dropped. An on-time record ends the
// episode. SymbolMappingMsg records, replayed records (due in the past by design),
// records due at or before streamStart (late only by the time the server spent
// scanning newly added sources to the join point), and rate 0 are exempt.
func (s *session) checkSlowReader(raw []byte) (drop bool, err error) {
	if len(raw) >= dbn.RHeader_Size && dbn.RType(raw[1]) == dbn.RType_SymbolMapping {
		return false, nil
	}
	cfg := s.srv.cfg
	if cfg.Rate <= 0 {
		return false, nil
	}
	if r := s.sources[s.merger.LastSource()].replay; r != nil && !r.done {
		return false, nil
	}
	due := s.clock.dueWall(dbn.RecordIndexTs(raw))
	if !due.After(s.streamStart) {
		return false, nil
	}
	if cfg.Now().Sub(due) <= cfg.SlowReaderLag {
		s.lagging = false
		return false, nil
	}
	if !s.lagging {
		s.lagging = true
		if err := s.writeSystem(dbn.SystemCode_SlowReaderWarning, "Warning: slow reading"); err != nil {
			return false, err
		}
		if s.auth.SlowReaderBehavior == dbn.SlowReaderBehavior_Skip {
			if err := s.writeError(dbn.ErrorCode_SkippedRecordsAfterSlowReading, "Skipped records after slow reading"); err != nil {
				return false, err
			}
		}
	}
	return s.auth.SlowReaderBehavior == dbn.SlowReaderBehavior_Skip, nil
}

// endOfData applies the AtEnd behavior once the merge is exhausted.
// It reports done when the session should end.
func (s *session) endOfData() (done bool, err error) {
	switch s.srv.cfg.AtEnd {
	case AtEndClose:
		if err := s.writeSystem(dbn.SystemCode_Unset, "End of replay data"); err != nil {
			return true, err
		}
		return true, s.flush()
	case AtEndLoop:
		// A full lap that emitted nothing would loop forever; hold instead.
		// The join lap may legitimately be empty (joined after its last record).
		if len(s.subs) > 0 && (s.lap == s.joinLap || s.lapRecords > 0) {
			s.lap++
			s.lapRecords = 0
			for _, src := range s.sources {
				src.close()
			}
			clear(s.sources)
			s.sources = s.sources[:0]
			s.merger = dbn.NewTemporalMerger()
			offset := s.clock.wireOffset(s.lap)
			for _, sub := range s.subs {
				if err := s.addSources(sub, 0, offset, nil); err != nil {
					return true, err
				}
			}
			return false, nil
		}
	}
	// Hold: idle, sending heartbeats, until a control message arrives.
	_, err = s.wait(time.Time{})
	return false, err
}

// wait blocks until the wall-clock time due (indefinitely if zero), flushing
// first and sending heartbeats while idle. It returns early with woke=true
// after handling a control message, so the caller can re-evaluate, and with
// errClientGone when the client disconnects or the server closes.
// When due has already passed it only polls for a control message or a
// disconnect, so they are noticed between records at any rate.
func (s *session) wait(due time.Time) (woke bool, err error) {
	for {
		now := s.srv.cfg.Now()
		if !due.IsZero() && !now.Before(due) {
			select {
			case item := <-s.control:
				if err := s.handleControl(item, false); err != nil {
					return false, err
				}
				return true, nil
			case <-s.readerDone:
				return false, errClientGone
			default:
				return false, nil
			}
		}
		hbDue := s.lastWrite.Add(s.heartbeat)
		if !now.Before(hbDue) {
			if err := s.writeSystem(dbn.SystemCode_Heartbeat, "Heartbeat"); err != nil {
				return false, err
			}
			continue
		}
		if err := s.flush(); err != nil {
			return false, err
		}

		wake := hbDue
		if !due.IsZero() && due.Before(wake) {
			wake = due
		}
		sleep := wake.Sub(now)
		if s.srv.customNow {
			sleep = min(sleep, maxWaitSlice)
		}
		timer := time.NewTimer(sleep)
		select {
		case item := <-s.control:
			timer.Stop()
			if err := s.handleControl(item, false); err != nil {
				return false, err
			}
			return true, s.flush()
		case <-s.readerDone:
			timer.Stop()
			return false, errClientGone
		case <-s.srv.closedCh:
			timer.Stop()
			return false, errClientGone
		case <-timer.C:
		}
	}
}

///////////////////////////////////////////////////////////////////////////////

// failInternal reports a data error to the client as an internal error, on a
// best-effort basis since the session is ending, and returns err.
func (s *session) failInternal(err error) error {
	_ = s.writeError(dbn.ErrorCode_InternalError, fmt.Sprintf("Failed to read data: %v", err))
	_ = s.flush()
	return err
}

// writeSystem writes a SystemMsg stamped with the current wire time.
func (s *session) writeSystem(code dbn.SystemCode, msg string) error {
	return s.writeSystemAt(s.clock.wireNow(), s.srv.cfg.Now(), code, msg)
}

// writeError writes an ErrorMsg, marked as the last of its batch, stamped with the current wire time.
func (s *session) writeError(code dbn.ErrorCode, msg string) error {
	return s.writeErrorAt(s.clock.wireNow(), s.srv.cfg.Now(), code, msg)
}

// writeControlRecord encodes and writes a gateway-generated record.
func (s *session) writeControlRecord(r any) error {
	return s.writeControlRecordAt(r, s.srv.cfg.Now())
}

// writeRecord writes a v3 record, appending the send time when ts_out was requested.
func (s *session) writeRecord(raw []byte) error {
	return s.writeRecordAt(raw, s.srv.cfg.Now())
}
