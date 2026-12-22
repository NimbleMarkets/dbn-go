// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"errors"
	"net"
	"os"
	"sync"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// stalledConn is a connection whose peer can stop reading. While stalled, a
// Write blocks until the connection is closed, unless a write deadline is
// set, in which case it fails at once as if the deadline had passed.
type stalledConn struct {
	net.Conn // unused; satisfies the interface
	mu       sync.Mutex
	stalled  bool
	failing  error // returned by every Write when set
	deadline time.Time
	writes   int // Write calls made
	closed   chan struct{}
	once     sync.Once
}

func newStalledConn() *stalledConn { return &stalledConn{closed: make(chan struct{})} }

func (c *stalledConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.writes++
	stalled, failing, hasDeadline := c.stalled, c.failing, !c.deadline.IsZero()
	c.mu.Unlock()
	switch {
	case failing != nil:
		return 0, failing
	case !stalled:
		return len(p), nil
	case hasDeadline:
		return 0, os.ErrDeadlineExceeded
	}
	<-c.closed
	return 0, net.ErrClosed
}

func (c *stalledConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}

func (c *stalledConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
}

func (c *stalledConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *stalledConn) set(update func(*stalledConn)) {
	c.mu.Lock()
	update(c)
	c.mu.Unlock()
}

func (c *stalledConn) writeCalls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes
}

// zstdSession returns a started zstd session writing to conn, as it is once
// the metadata has been sent.
func zstdSession(conn net.Conn, auth dbn_live.AuthenticationRequestMsg) *sessionConn {
	GinkgoHelper()
	auth.Compression = dbn.Compress_ZStd
	s := newSessionConn(conn)
	s.auth = &auth
	Expect(s.initWriter(testServerDataset, syntheticT0, time.Now())).To(Succeed())
	s.done = make(chan struct{})
	s.readerDone = make(chan struct{})
	close(s.readerDone)
	return &s
}

var _ = Describe("sessionConn closeStream", func() {
	// Ending the zstd frame writes to the connection. A peer that has stopped
	// reading must not be able to hold the session open while that write waits.
	It("returns when the peer has stopped reading", func() {
		conn := newStalledConn()
		DeferCleanup(conn.Close)
		s := zstdSession(conn, dbn_live.AuthenticationRequestMsg{})
		conn.set(func(c *stalledConn) { c.stalled = true })

		closed := make(chan struct{})
		go func() {
			s.closeStream()
			close(closed)
		}()
		Eventually(closed, 2*time.Second).Should(BeClosed(), "closeStream is waiting on a write with no deadline")
	})

	// After a failed write the stream is broken mid-record. Ending the frame
	// cleanly would put a valid end marker after the partial data.
	It("writes nothing more after a failed write", func() {
		conn := newStalledConn()
		DeferCleanup(conn.Close)
		s := zstdSession(conn, dbn_live.AuthenticationRequestMsg{})

		conn.set(func(c *stalledConn) { c.failing = errors.New("connection reset") })
		Expect(s.writeSystemAt(syntheticT0, time.Now(), dbn.SystemCode_Heartbeat, "Heartbeat")).To(Succeed())
		Expect(s.flush()).ToNot(Succeed())
		before := conn.writeCalls()

		s.closeStream()
		Expect(conn.writeCalls()).To(Equal(before))
	})
})

var _ = Describe("sessionConn ts_out", func() {
	// The record length is one byte, in 4-byte words. Appending ts_out adds
	// two words, which must not wrap that byte around.
	It("refuses a record too long to append ts_out to", func() {
		conn := newStalledConn()
		DeferCleanup(conn.Close)
		s := newSessionConn(conn)
		s.auth = &dbn_live.AuthenticationRequestMsg{TsOut: true}
		Expect(s.initWriter(testServerDataset, syntheticT0, time.Now())).To(Succeed())

		record := make([]byte, 4*254)
		record[0] = 254
		Expect(s.writeRecordAt(record, time.Now())).ToNot(Succeed())

		record = make([]byte, 4*253)
		record[0] = 253
		Expect(s.writeRecordAt(record, time.Now())).To(Succeed())
	})
})
