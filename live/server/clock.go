// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"math"
	"time"
)

const nanosPerDay = uint64(24 * time.Hour)

// playbackClock maps recorded timestamps to wall-clock pacing and to wire timestamps.
//
// Terminology: "rec" timestamps are as recorded in the files; "wire" timestamps
// are what clients see (rec + wireOffset). All day arithmetic is in UTC.
type playbackClock struct {
	rate       float64
	atEndLoop  bool
	firstTs    uint64
	lastTs     uint64
	wallOrigin time.Time
	now        func() time.Time

	startRec    uint64 // recorded timestamp where playback begins
	baseOffset  int64  // remap offset in nanoseconds (lap 0)
	startWire   uint64 // startRec + baseOffset
	firstDayMid uint64 // UTC midnight of the first recorded day
}

// newPlaybackClock builds a clock for a dataset timeline spanning [firstTs, lastTs].
// wallOrigin is the wall-clock instant at which playback of the start position begins.
// A lastTs before firstTs is treated as lastTs == firstTs.
//
// Start handling:
//   - StartFirst begins at firstTs.
//   - StartAt begins at the given time, clamped to [firstTs, lastTs].
//   - StartNow begins at the first recorded UTC day plus the current UTC time of
//     day. It is not clamped: if that lands after lastTs, playback simply reaches
//     end-of-data at once; if before firstTs, playback waits for the data.
func newPlaybackClock(cfg ServerConfig, firstTs, lastTs uint64, wallOrigin time.Time) *playbackClock {
	cfg = cfg.withDefaults()
	lastTs = max(lastTs, firstTs)
	now := cfg.Now()
	c := &playbackClock{
		rate:        cfg.Rate,
		atEndLoop:   cfg.AtEnd == AtEndLoop,
		firstTs:     firstTs,
		lastTs:      lastTs,
		wallOrigin:  wallOrigin,
		now:         cfg.Now,
		firstDayMid: firstTs - firstTs%nanosPerDay,
	}

	switch cfg.Start.Kind {
	case StartAt:
		at := uint64(max(cfg.Start.At.UnixNano(), 0))
		c.startRec = min(max(at, firstTs), lastTs)
	case StartNow:
		nowNs := uint64(max(now.UnixNano(), 0))
		c.startRec = c.firstDayMid + nowNs%nanosPerDay
	default:
		c.startRec = firstTs
	}

	switch cfg.Remap.Kind {
	case RemapToday:
		nowNs := uint64(max(now.UnixNano(), 0))
		c.baseOffset = int64(nowNs-nowNs%nanosPerDay) - int64(c.firstDayMid)
	case RemapOffset:
		c.baseOffset = int64(cfg.Remap.Offset)
	}

	c.startWire = addOffset(c.startRec, c.baseOffset)
	return c
}

// addOffset adds a signed nanosecond offset to a timestamp, saturating to [0, math.MaxInt64].
func addOffset(ts uint64, off int64) uint64 {
	const maxTs = uint64(math.MaxInt64)
	if off >= 0 {
		uoff := uint64(off)
		if ts >= maxTs || uoff >= maxTs-ts {
			return maxTs
		}
		return ts + uoff
	}
	neg := uint64(-off)
	if neg >= ts {
		return 0
	}
	return ts - neg
}

// saturateInt64 converts f to int64, clamping out-of-range values to [math.MinInt64, math.MaxInt64].
func saturateInt64(f float64) int64 {
	if math.IsNaN(f) {
		return 0
	}
	if f >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	if f <= float64(math.MinInt64) {
		return math.MinInt64
	}
	return int64(f)
}

// lapLen returns the timeline length (lastTs minus the first day's UTC
// midnight) rounded up to whole days, and at least one day.
func (c *playbackClock) lapLen() time.Duration {
	span := c.lastTs - c.firstDayMid
	days := (span + nanosPerDay - 1) / nanosPerDay
	return time.Duration(max(days, 1) * nanosPerDay)
}

// wireOffset returns the nanosecond offset added to recorded timestamps on the
// given lap (0-based): the remap offset plus lap whole-day timeline lengths.
func (c *playbackClock) wireOffset(lap int) int64 {
	return c.baseOffset + int64(lap)*int64(c.lapLen())
}

// dueWall returns the wall-clock time at which a record with the given wire
// timestamp should be sent: wallOrigin + (wireTs - startWireTs)/rate. Wire
// timestamps before the start are due before wallOrigin, i.e. already due.
// At rate 0 it is always wallOrigin.
func (c *playbackClock) dueWall(wireTs uint64) time.Time {
	if c.rate <= 0 {
		return c.wallOrigin
	}
	delta := int64(wireTs - c.startWire) // two's complement handles wireTs < startWire
	return c.wallOrigin.Add(time.Duration(saturateInt64(float64(delta) / c.rate)))
}

// wireNow returns the wire timestamp corresponding to the current time; it is
// the inverse of dueWall. At rate 0 it returns the start wire timestamp, since
// rate 0 always runs on a per-session clock whose "now" is the session start.
func (c *playbackClock) wireNow() uint64 {
	if c.rate <= 0 {
		return c.startWire
	}
	elapsed := c.now().Sub(c.wallOrigin)
	return addOffset(c.startWire, saturateInt64(float64(elapsed)*c.rate))
}

// lapAt returns the AtEndLoop lap whose wire timeline contains wireTs: the
// largest lap k >= 0 with wireTs - wireOffset(k) >= firstTs. It is 0 unless
// the clock loops.
func (c *playbackClock) lapAt(wireTs uint64) int {
	if !c.atEndLoop {
		return 0
	}
	unshifted := addOffset(wireTs, -c.baseOffset)
	if unshifted <= c.firstTs {
		return 0
	}
	return int((unshifted - c.firstTs) / uint64(c.lapLen()))
}
