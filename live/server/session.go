// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	"github.com/klauspost/compress/zstd"
)

// subscriptionSchema parses the schema of a subscribe or unsubscribe request.
// "mixed" describes a file that holds several schemas; it is not a schema a
// client can subscribe to.
func subscriptionSchema(name string) (dbn.Schema, error) {
	schema, err := dbn.SchemaFromString(name)
	if err != nil {
		return schema, err
	}
	if schema == dbn.Schema_Mixed {
		return schema, fmt.Errorf("schema %q cannot be subscribed to; name the schema of the records", name)
	}
	return schema, nil
}

// maxControlLineLength bounds a client control message line.
const maxControlLineLength = 1 << 20

// sessionWriteTimeout bounds how long a socket write or flush may block on a stalled peer.
const sessionWriteTimeout = 30 * time.Second

const challengeLength = 32
const challengeAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// sessionConn owns one client TCP connection and its shared handshake,
// control-message reader, and DBN record writer state for both Server and StreamServer.
type sessionConn struct {
	conn       net.Conn
	reader     *bufio.Reader
	remoteAddr string

	id   string
	auth *dbn_live.AuthenticationRequestMsg // set once authenticated

	heartbeat  time.Duration // heartbeat interval
	out        *bufio.Writer // buffered output, over zw when compressing
	zw         *zstd.Encoder // nil unless compression is zstd
	dirty      bool          // buffered data is waiting to be flushed
	lastWrite  time.Time     // when a record was last written
	ctlBuf     []byte        // encoding scratch for gateway records
	tsOutBuf   []byte        // scratch for records with ts_out appended
	control    chan controlItem
	done       chan struct{}
	readerDone chan struct{}
}

func newSessionConn(conn net.Conn) sessionConn {
	return sessionConn{
		conn:       conn,
		reader:     bufio.NewReaderSize(conn, 4096),
		remoteAddr: conn.RemoteAddr().String(),
	}
}

// close closes the connection, unblocking any pending read or write.
// It is safe to call from any goroutine and more than once.
func (s *sessionConn) close() {
	_ = s.conn.Close()
}

// handshakeClient performs greeting, challenge and authentication within timeout.
// On failure it has already sent the failure response, if any; the caller closes the connection.
func (s *sessionConn) handshakeClient(lsgVersion, apiKey string, timeout time.Duration, nextID *atomic.Uint64, acceptDataset func(string) bool) error {
	if err := s.conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	defer func() { _ = s.conn.SetDeadline(time.Time{}) }()

	cram, err := newChallenge()
	if err != nil {
		return err
	}
	greeting := (&dbn_live.GreetingMsg{LsgVersion: lsgVersion}).Encode()
	challenge := (&dbn_live.ChallengeRequestMsg{Cram: cram}).Encode()
	if _, err := s.conn.Write(append(greeting, challenge...)); err != nil {
		return fmt.Errorf("write greeting: %w", err)
	}

	line, err := s.readLine()
	if err != nil {
		return fmt.Errorf("read auth request: %w", err)
	}
	req, err := dbn_live.ParseAuthenticationRequestMsg(line)
	if err != nil {
		return s.failAuth(fmt.Sprintf("Invalid authentication request: %v.", err))
	}

	if apiKey != "" {
		if !dbn_live.VerifyCramReply(apiKey, cram, req.Auth) {
			return s.failAuth("Authentication failed.")
		}
	} else if !isWellFormedCramReply(req.Auth) {
		return s.failAuth("Authentication failed.")
	}
	if !acceptDataset(req.Dataset) {
		return s.failAuth(fmt.Sprintf("Unknown dataset %s.", req.Dataset))
	}
	if req.Encoding != dbn.Encoding_Dbn {
		return s.failAuth(fmt.Sprintf("Unsupported encoding %s; dbn-go-live-server supports dbn only.", req.Encoding.String()))
	}

	s.id = strconv.FormatUint(nextID.Add(1), 10)
	s.auth = req
	resp := (&dbn_live.AuthenticationResponseMsg{Success: "1", SessionID: s.id}).Encode()
	if _, err := s.conn.Write(resp); err != nil {
		return fmt.Errorf("write auth response: %w", err)
	}
	return nil
}

// failAuth sends a failure response and returns an error describing it.
func (s *sessionConn) failAuth(msg string) error {
	resp := (&dbn_live.AuthenticationResponseMsg{Success: "0", Error: msg}).Encode()
	if _, err := s.conn.Write(resp); err != nil {
		return fmt.Errorf("write auth failure %q: %w", msg, err)
	}
	return errors.New(msg)
}

// readLine reads one newline-terminated control message, including the newline.
func (s *sessionConn) readLine() ([]byte, error) {
	var line []byte
	for {
		chunk, err := s.reader.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxControlLineLength {
			return nil, errors.New("control message too long")
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return nil, err
		}
		return line, nil
	}
}

// awaitStartSession reads and assembles control messages until start_session,
// then starts the background control reader goroutine for mid-session messages.
// It returns ok=false if the connection ends before start_session.
func (s *sessionConn) awaitStartSession() (queued []controlItem, ok bool) {
	var asm subscriptionAssembler
	for {
		line, err := s.readLine()
		if err != nil {
			return nil, false
		}
		item, ready := asm.parse(line)
		if !ready {
			continue
		}
		if item.start {
			if sub := asm.take(); sub != nil {
				queued = append(queued, controlItem{sub: sub})
			}
			if unsub := asm.takeUnsub(); unsub != nil {
				queued = append(queued, controlItem{unsub: unsub})
			}
			break
		}
		queued = append(queued, item)
	}

	s.done = make(chan struct{})
	s.control = make(chan controlItem)
	s.readerDone = make(chan struct{})
	go s.readControl(asm)
	return queued, true
}

// readControl reads control messages after start_session and hands them to the
// stream loop. It closes s.readerDone when the connection's read side ends,
// which ends the session: a client that half-closes its side of the
// connection is treated as gone, since no live client keeps reading after
// it stops being able to send.
func (s *sessionConn) readControl(asm subscriptionAssembler) {
	defer close(s.readerDone)
	for {
		line, err := s.readLine()
		if err != nil {
			return
		}
		item, ok := asm.parse(line)
		if !ok {
			continue
		}
		select {
		case s.control <- item:
		case <-s.done:
			return
		}
	}
}

// closeStream closes the zstd frame (if any), signals the control reader to stop,
// closes the connection, and waits for the control reader goroutine to exit.
func (s *sessionConn) closeStream() {
	if s.zw != nil {
		// Ending the zstd frame writes to the connection. Bound that write, so
		// a peer that has stopped reading cannot hold the session open.
		_ = s.conn.SetWriteDeadline(time.Now().Add(sessionWriteTimeout))
		_ = s.zw.Close()
	}
	close(s.done)
	s.close() // unblock the reader goroutine
	<-s.readerDone
}

// initWriter sets up the heartbeat interval, optional zstd encoder, and buffered
// writer, then writes and flushes the DBN v3 metadata header.
func (s *sessionConn) initWriter(dataset string, startTs uint64, now time.Time) error {
	s.heartbeat = defaultHeartbeatInterval
	if s.auth.HeartbeatIntervalS != 0 {
		s.heartbeat = time.Duration(s.auth.HeartbeatIntervalS) * time.Second
	}

	var out io.Writer = s.conn
	if s.auth.Compression == dbn.Compress_ZStd {
		zw, err := zstd.NewWriter(s.conn, zstd.WithEncoderConcurrency(1))
		if err != nil {
			return fmt.Errorf("zstd encoder: %w", err)
		}
		s.zw = zw
		out = zw
	}
	s.out = bufio.NewWriterSize(out, sessionWriteBufferSize)

	meta := dbn.Metadata{
		VersionNum:    dbn.HeaderVersion3,
		Schema:        dbn.Schema_Mixed,
		Start:         startTs,
		End:           dbn.UNDEF_TIMESTAMP,
		StypeIn:       dbn.SType(255),
		StypeOut:      dbn.SType_InstrumentId,
		SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
		Dataset:       dataset,
	}
	if s.auth.TsOut {
		meta.TsOut = 1
	}
	if err := meta.Write(s.out); err != nil {
		return fmt.Errorf("write metadata: %w", err)
	}
	s.dirty = true
	s.lastWrite = now
	return s.flush()
}

func encodeSystemRecord(dst []byte, tsEvent uint64, code dbn.SystemCode, msg string) []byte {
	m := dbn.NewSystemMsg()
	m.Header.TsEvent = tsEvent
	copy(m.Message[:len(m.Message)-1], msg)
	m.Code = code
	raw, _ := dbn.AppendRecord(dst, &m)
	return raw
}

func encodeErrorRecord(dst []byte, tsEvent uint64, code dbn.ErrorCode, msg string) []byte {
	m := dbn.NewErrorMsgV2()
	m.Header.TsEvent = tsEvent
	copy(m.Error[:len(m.Error)-1], msg)
	m.Code = code
	m.IsLast = 1
	raw, _ := dbn.AppendRecord(dst, &m)
	return raw
}

func (s *sessionConn) writeSystemAt(tsEvent uint64, now time.Time, code dbn.SystemCode, msg string) error {
	s.ctlBuf = encodeSystemRecord(s.ctlBuf[:0], tsEvent, code, msg)
	return s.writeRecordAt(s.ctlBuf, now)
}

func (s *sessionConn) writeErrorAt(tsEvent uint64, now time.Time, code dbn.ErrorCode, msg string) error {
	s.ctlBuf = encodeErrorRecord(s.ctlBuf[:0], tsEvent, code, msg)
	return s.writeRecordAt(s.ctlBuf, now)
}

func (s *sessionConn) writeControlRecordAt(r any, now time.Time) error {
	raw, err := dbn.AppendRecord(s.ctlBuf[:0], r)
	if err != nil {
		return err
	}
	s.ctlBuf = raw
	return s.writeRecordAt(raw, now)
}

func (s *sessionConn) writeRecordAt(raw []byte, now time.Time) error {
	if s.auth.TsOut {
		// The length is one byte, in 4-byte words; adding two must not wrap it.
		if len(raw) == 0 || raw[0] > math.MaxUint8-2 {
			return fmt.Errorf("write record: %w: too long to append ts_out", dbn.ErrMalformedRecord)
		}
		buf := append(s.tsOutBuf[:0], raw...)
		buf[0] += 2 // 8 bytes, in 4-byte words
		buf = binary.LittleEndian.AppendUint64(buf, uint64(now.UnixNano()))
		s.tsOutBuf = buf
		raw = buf
	}
	if s.out.Available() < len(raw) {
		_ = s.conn.SetWriteDeadline(time.Now().Add(sessionWriteTimeout))
		defer func() { _ = s.conn.SetWriteDeadline(time.Time{}) }()
	}
	if _, err := s.out.Write(raw); err != nil {
		return fmt.Errorf("write record: %w", err)
	}
	s.dirty = true
	s.lastWrite = now
	return nil
}

// flush pushes buffered output, through the zstd encoder if any, to the connection.
func (s *sessionConn) flush() error {
	if !s.dirty && s.out.Buffered() == 0 {
		return nil
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(sessionWriteTimeout))
	defer func() { _ = s.conn.SetWriteDeadline(time.Time{}) }()
	if err := s.out.Flush(); err != nil {
		return fmt.Errorf("flush: %w", err)
	}
	if s.zw != nil {
		if err := s.zw.Flush(); err != nil {
			return fmt.Errorf("flush zstd: %w", err)
		}
	}
	s.dirty = false
	return nil
}

// session owns one client connection to Server, from handshake through teardown.
type session struct {
	sessionConn
	srv *Server

	// Streaming state, set up at start_session and owned by the session goroutine.
	clock         *playbackClock
	merger        *dbn.TemporalMerger
	sources       []*fileSource           // every source added, closed at session end
	subs          []subscriptionSources   // accepted subscriptions, re-added on each lap
	lap           int                     // current AtEndLoop lap
	joinLap       int                     // AtEndLoop lap the session joined on
	lapRecords    int                     // records taken from the merge in the current lap
	joinWire      uint64                  // wire time at which the session joined playback
	streamStart   time.Time               // wall time after the most recent source-init scan completed
	needsInitScan bool                    // true when newly added sources have not yet been scanned by PeekTs
	streamedAll   map[dbn.Schema]bool     // schemas with an active ALL_SYMBOLS subscription
	streamed      map[streamKey][]tsRange // recorded-time intervals already being sent per (schema, id)
	excluded      map[streamKey][]tsRange // recorded-time intervals unsubscribed while ALL_SYMBOLS is active
	replays       []*replaySub            // replay subscriptions not yet caught up
	lagging       bool                    // in a slow-reader lag episode
}

func newSession(srv *Server, conn net.Conn) *session {
	return &session{
		sessionConn: newSessionConn(conn),
		srv:         srv,
	}
}

// run serves the session until the client disconnects or the server closes it.
func (s *session) run() {
	defer s.close()
	log := s.srv.cfg.Logger

	if err := s.handshake(); err != nil {
		log.Debug("[Server] handshake failed", "remote", s.remoteAddr, "error", err)
		return
	}
	log.Debug("[Server] session authenticated", "remote", s.remoteAddr, "session_id", s.id, "dataset", s.auth.Dataset)

	s.serveControl()
}

// handshake performs greeting, challenge and authentication, within
// HandshakeTimeout of wall-clock time.
func (s *session) handshake() error {
	cfg := s.srv.cfg
	return s.handshakeClient(cfg.LsgVersion, cfg.ApiKey, cfg.HandshakeTimeout, &s.srv.nextSessionID, func(ds string) bool {
		_, ok := s.srv.clocks[ds]
		return ok
	})
}

// isWellFormedCramReply reports whether reply has the shape of a CRAM reply:
// a 64-character lowercase hex SHA-256 digest, '-', then a bucket ID of
// BUCKET_ID_LENGTH characters.
func isWellFormedCramReply(reply string) bool {
	const hexLen = 64
	if len(reply) != hexLen+1+dbn_live.BUCKET_ID_LENGTH || reply[hexLen] != '-' {
		return false
	}
	for i := 0; i < hexLen; i++ {
		c := reply[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// newChallenge returns a random alphanumeric CRAM challenge.
func newChallenge() (string, error) {
	// Rejection sampling keeps the alphabet uniform.
	const limit = 256 - 256%len(challengeAlphabet)
	out := make([]byte, 0, challengeLength)
	buf := make([]byte, challengeLength*2)
	for len(out) < challengeLength {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate challenge: %w", err)
		}
		for _, b := range buf {
			if int(b) < limit && len(out) < challengeLength {
				out = append(out, challengeAlphabet[int(b)%len(challengeAlphabet)])
			}
		}
	}
	return string(out), nil
}
