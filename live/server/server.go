// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
)

// maxServerRate is the largest accepted ServerConfig.Rate.
const maxServerRate = 1e5

type serverSession interface {
	comparable
	run()
	close()
}

// sessionListener manages the TCP accept loop, active session registry, and
// shutdown lifecycle shared by Server and StreamServer.
type sessionListener[S serverSession] struct {
	closedCh chan struct{}

	mu       sync.Mutex
	closed   bool
	listener net.Listener
	sessions map[S]struct{}
	wg       sync.WaitGroup
}

func newSessionListener[S serverSession]() sessionListener[S] {
	return sessionListener[S]{
		closedCh: make(chan struct{}),
		sessions: make(map[S]struct{}),
	}
}

func (l *sessionListener[S]) serve(ln net.Listener, logger *slog.Logger, logPrefix string, makeSession func(net.Conn) S) error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	if l.listener != nil {
		l.mu.Unlock()
		_ = ln.Close()
		return errors.New("server is already serving")
	}
	l.listener = ln
	l.wg.Add(1)
	l.mu.Unlock()
	defer l.wg.Done()

	var backoff time.Duration
	for {
		conn, err := ln.Accept()
		if err != nil {
			l.mu.Lock()
			closed := l.closed
			l.mu.Unlock()
			if closed {
				return nil
			}
			// Like net/http, ride out temporary errors such as running out of file descriptors.
			if te, ok := err.(interface{ Temporary() bool }); ok && te.Temporary() {
				backoff = min(max(2*backoff, 5*time.Millisecond), time.Second)
				logger.Warn(logPrefix+" accept failed; retrying", "error", err, "delay", backoff)
				time.Sleep(backoff)
				continue
			}
			return fmt.Errorf("accept: %w", err)
		}
		backoff = 0
		if !l.startSession(conn, makeSession) {
			return nil
		}
	}
}

func (l *sessionListener[S]) startSession(conn net.Conn, makeSession func(net.Conn) S) bool {
	sess := makeSession(conn)

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = conn.Close()
		return false
	}
	l.sessions[sess] = struct{}{}
	l.wg.Add(1)
	l.mu.Unlock()

	go func() {
		defer l.wg.Done()
		defer func() {
			l.mu.Lock()
			delete(l.sessions, sess)
			l.mu.Unlock()
		}()
		sess.run()
	}()
	return true
}

// Close stops accepting, closes all sessions, and waits for their goroutines.
// It is safe to call more than once.
func (l *sessionListener[S]) Close() error {
	l.mu.Lock()
	if !l.closed {
		l.closed = true
		close(l.closedCh)
		if l.listener != nil {
			_ = l.listener.Close()
		}
		for sess := range l.sessions {
			sess.close()
		}
	}
	l.mu.Unlock()

	l.wg.Wait()
	return nil
}

// Server is a local server speaking Databento's Live LSG wire protocol,
// replaying DBN files.
type Server struct {
	sessionListener[*session]
	cfg       ServerConfig
	customNow bool
	index     *fileIndex
	clocks    map[string]*playbackClock // shared clock per dataset, started at construction

	nextSessionID atomic.Uint64
}

// NewServer indexes cfg.Files and builds a Server. It does not listen;
// pass a listener to Serve.
func NewServer(cfg ServerConfig) (*Server, error) {
	customNow := cfg.Now != nil
	cfg = cfg.withDefaults()
	if math.IsNaN(cfg.Rate) || math.IsInf(cfg.Rate, 0) || cfg.Rate < 0 || cfg.Rate > maxServerRate {
		return nil, fmt.Errorf("invalid rate %v: must be between 0 and %g", cfg.Rate, maxServerRate)
	}
	if cfg.ApiKey != "" && len(cfg.ApiKey) != dbn_live.API_KEY_LENGTH {
		return nil, fmt.Errorf("invalid API key: must be %d characters, got %d", dbn_live.API_KEY_LENGTH, len(cfg.ApiKey))
	}

	index, err := newFileIndex(cfg.Files)
	if err != nil {
		return nil, err
	}
	var mixed []string
	for _, dataset := range index.datasets() {
		for _, f := range index.files(dataset, dbn.Schema_Mixed) {
			mixed = append(mixed, f.Path)
		}
	}
	if len(mixed) > 0 {
		cfg.Logger.Warn("[Server] schema-mixed files are not yet routable; split by schema", "files", mixed)
	}

	wallOrigin := cfg.Now()
	clocks := make(map[string]*playbackClock)
	for _, dataset := range index.datasets() {
		firstTs, lastTs := index.timeline(dataset)
		clocks[dataset] = newPlaybackClock(cfg, firstTs, lastTs, wallOrigin)
	}

	return &Server{
		sessionListener: newSessionListener[*session](),
		cfg:             cfg,
		customNow:       customNow,
		index:           index,
		clocks:          clocks,
	}, nil
}

// Summary returns a one-line description of the indexed datasets, schemas and
// timelines, for logging.
func (s *Server) Summary() string {
	return s.index.summary()
}

// Serve accepts connections on ln until the Server is closed, serving each in
// its own goroutine. It takes ownership of ln and returns nil after Close.
func (s *Server) Serve(ln net.Listener) error {
	return s.serve(ln, s.cfg.Logger, "[Server]", func(conn net.Conn) *session {
		return newSession(s, conn)
	})
}
