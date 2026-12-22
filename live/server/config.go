// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go/internal/version"
	"github.com/relvacode/iso8601"
)

// StartKind selects where in the recorded data playback begins.
type StartKind int

const (
	// StartFirst begins at the dataset's earliest record (the default).
	StartFirst StartKind = iota
	// StartAt begins at StartSpec.At, clamped to the dataset's timeline.
	StartAt
	// StartNow begins at the current UTC time of day on the first recorded UTC day.
	StartNow
)

// StartSpec is the parsed form of the --start flag.
type StartSpec struct {
	Kind StartKind
	At   time.Time // used when Kind == StartAt
}

// ParseStartSpec parses a --start value: "" for the first record, "now",
// or an ISO 8601 timestamp.
func ParseStartSpec(s string) (StartSpec, error) {
	switch s = strings.TrimSpace(s); s {
	case "":
		return StartSpec{Kind: StartFirst}, nil
	case "now":
		return StartSpec{Kind: StartNow}, nil
	}
	at, err := iso8601.ParseString(s)
	if err != nil {
		return StartSpec{}, fmt.Errorf("invalid start %q (want empty, \"now\", or ISO 8601): %w", s, err)
	}
	return StartSpec{Kind: StartAt, At: at}, nil
}

// RemapKind selects how recorded timestamps are rewritten on the wire.
type RemapKind int

const (
	// RemapNone leaves timestamps as recorded (the default).
	RemapNone RemapKind = iota
	// RemapToday shifts the first recorded UTC day to today (UTC), keeping time of day.
	RemapToday
	// RemapOffset shifts by a fixed RemapSpec.Offset.
	RemapOffset
)

// RemapSpec is the parsed form of the --remap flag.
type RemapSpec struct {
	Kind   RemapKind
	Offset time.Duration // used when Kind == RemapOffset
}

// ParseRemapSpec parses a --remap value: "" or "none", "today", or a Go duration.
func ParseRemapSpec(s string) (RemapSpec, error) {
	switch s = strings.TrimSpace(s); s {
	case "", "none":
		return RemapSpec{Kind: RemapNone}, nil
	case "today":
		return RemapSpec{Kind: RemapToday}, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return RemapSpec{}, fmt.Errorf("invalid remap %q (want \"none\", \"today\", or a duration): %w", s, err)
	}
	return RemapSpec{Kind: RemapOffset, Offset: d}, nil
}

// ClockMode selects whether sessions share one playback clock.
type ClockMode int

const (
	// ClockShared uses one clock started at server launch (the default).
	ClockShared ClockMode = iota
	// ClockSession gives each connection its own playback clock.
	ClockSession
)

// ParseClockMode parses a --clock value: "" or "shared", or "session".
func ParseClockMode(s string) (ClockMode, error) {
	switch strings.TrimSpace(s) {
	case "", "shared":
		return ClockShared, nil
	case "session":
		return ClockSession, nil
	}
	return 0, fmt.Errorf("invalid clock %q (want \"shared\" or \"session\")", s)
}

// AtEnd selects what happens when the recorded data runs out.
type AtEnd int

const (
	// AtEndHold keeps sessions open, sending only heartbeats (the default).
	AtEndHold AtEnd = iota
	// AtEndLoop restarts the data, advancing wire timestamps by whole days per lap.
	AtEndLoop
	// AtEndClose sends a SystemMsg and closes the session.
	AtEndClose
)

// ParseAtEnd parses an --at-end value: "" or "hold", "loop", or "close".
func ParseAtEnd(s string) (AtEnd, error) {
	switch strings.TrimSpace(s) {
	case "", "hold":
		return AtEndHold, nil
	case "loop":
		return AtEndLoop, nil
	case "close":
		return AtEndClose, nil
	}
	return 0, fmt.Errorf("invalid at-end %q (want \"hold\", \"loop\", or \"close\")", s)
}

// DefaultSlowReaderLag is the default ServerConfig.SlowReaderLag.
const DefaultSlowReaderLag = 5 * time.Second

// DefaultHandshakeTimeout is the default ServerConfig.HandshakeTimeout.
const DefaultHandshakeTimeout = 30 * time.Second

// ServerConfig configures a live replay server.
type ServerConfig struct {
	Files         []string         // DBN files to replay
	ApiKey        string           // if empty, any well-formed CRAM reply is accepted
	Rate          float64          // playback speed; 0 means as fast as possible (the CLI defaults this to 1)
	Start         StartSpec        // where playback begins
	Remap         RemapSpec        // timestamp rewriting
	Clock         ClockMode        // shared or per-session clock
	AtEnd         AtEnd            // behavior when data runs out
	SlowReaderLag time.Duration    // default DefaultSlowReaderLag
	Now           func() time.Time // default time.Now; injectable for tests
	Logger        *slog.Logger     // default slog.Default()
	LsgVersion    string           // default "dbn-go-" + version.Get()

	// HandshakeTimeout bounds the wall-clock time a client has to authenticate,
	// after which its connection is closed; default DefaultHandshakeTimeout.
	HandshakeTimeout time.Duration
}

// withDefaults returns a copy of cfg with unset optional fields filled in.
// Rate is not defaulted: its default of 1 is applied by the CLI, since 0 is meaningful.
func (cfg ServerConfig) withDefaults() ServerConfig {
	if cfg.SlowReaderLag == 0 {
		cfg.SlowReaderLag = DefaultSlowReaderLag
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
