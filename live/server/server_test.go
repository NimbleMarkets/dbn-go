// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"bufio"
	"bytes"
	"io"
	"log/slog"
	"math"
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const testServerFile = "../../tests/data/test_data.mbp-1.v3.dbn.zst"
const testServerDataset = "GLBX.MDP3"

// startTestServer starts a Server on an ephemeral loopback port and returns
// its address and a function that stops it.
func startTestServer(cfg ServerConfig) (addr *net.TCPAddr, stop func()) {
	GinkgoHelper()
	if len(cfg.Files) == 0 {
		cfg.Files = []string{testServerFile}
	}
	srv, err := NewServer(cfg)
	Expect(err).ToNot(HaveOccurred())

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).ToNot(HaveOccurred())

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	return ln.Addr().(*net.TCPAddr), func() {
		Expect(srv.Close()).To(Succeed())
		Eventually(serveErr, 2*time.Second).Should(Receive(BeNil()))
	}
}

func newTestClient(addr *net.TCPAddr, dataset string, encoding dbn.Encoding) *dbn_live.LiveClient {
	GinkgoHelper()
	client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
		ApiKey:   strings.Repeat("a", dbn_live.API_KEY_LENGTH),
		Dataset:  dataset,
		Gateway:  "127.0.0.1",
		Port:     uint16(addr.Port),
		Encoding: encoding,
	})
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(func() { _ = client.Stop() })
	return client
}

// dialAuthenticated connects to addr and authenticates with a well-formed CRAM
// reply, returning the connection and a reader positioned after the auth response.
func dialAuthenticated(addr *net.TCPAddr) (net.Conn, *bufio.Reader) {
	GinkgoHelper()
	conn, err := net.Dial("tcp", addr.String())
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(conn.Close)
	r := bufio.NewReader(conn)
	for range 2 { // greeting, challenge
		_, err = r.ReadBytes('\n')
		Expect(err).ToNot(HaveOccurred())
	}
	auth := generateCramReply(strings.Repeat("k", dbn_live.API_KEY_LENGTH), "anything")
	_, err = conn.Write([]byte("auth=" + auth + "|dataset=" + testServerDataset + "\n"))
	Expect(err).ToNot(HaveOccurred())
	line, err := r.ReadBytes('\n')
	Expect(err).ToNot(HaveOccurred())
	Expect(dbn_live.NewAuthenticationResponseMsgFromBytes(line).Success).To(Equal("1"))
	return conn, r
}

// temporaryError is a net.Error that reports itself as temporary.
type temporaryError struct{}

func (temporaryError) Error() string   { return "temporary failure" }
func (temporaryError) Timeout() bool   { return false }
func (temporaryError) Temporary() bool { return true }

// flakyListener fails its first `failures` Accept calls with a temporary error.
type flakyListener struct {
	net.Listener
	failures int
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.failures > 0 {
		l.failures--
		return nil, temporaryError{}
	}
	return l.Listener.Accept()
}

var _ = Describe("Server", func() {
	Context("NewServer", func() {
		It("rejects invalid rates", func() {
			for _, rate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, 1e5 + 1} {
				_, err := NewServer(ServerConfig{Files: []string{testServerFile}, Rate: rate})
				Expect(err).To(HaveOccurred(), "rate %v", rate)
			}
			for _, rate := range []float64{0, 1, 1e5} {
				_, err := NewServer(ServerConfig{Files: []string{testServerFile}, Rate: rate})
				Expect(err).ToNot(HaveOccurred(), "rate %v", rate)
			}
		})

		It("summarizes the indexed datasets, schemas and timelines", func() {
			srv, err := NewServer(ServerConfig{Files: []string{testServerFile}, Rate: 1})
			Expect(err).ToNot(HaveOccurred())
			Expect(srv.Summary()).To(MatchRegexp(`^GLBX\.MDP3 \[mbp-1\] 1 file\(s\) \d{4}-\d\d-\d\dT[\d:]+Z\.\.\d{4}-\d\d-\d\dT[\d:]+Z$`))
		})

		It("rejects an API key of the wrong length", func() {
			_, err := NewServer(ServerConfig{Files: []string{testServerFile}, Rate: 1, ApiKey: "foo"})
			Expect(err).To(MatchError(ContainSubstring("invalid API key")))
			_, err = NewServer(ServerConfig{Files: []string{testServerFile}, Rate: 1, ApiKey: strings.Repeat("a", dbn_live.API_KEY_LENGTH)})
			Expect(err).ToNot(HaveOccurred())
		})

		It("warns about schema-mixed files and mentions them for a schema with no data", func() {
			path := writeSyntheticFile(GinkgoT(), filepath.Join(GinkgoT().TempDir(), "mixed.dbn"), dbn.Schema_Mixed, nil, nil,
				[]uint64{syntheticT0})
			var logs bytes.Buffer
			addr, stop := startTestServer(ServerConfig{Files: []string{path}, Rate: 0, AtEnd: AtEndClose,
				Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			DeferCleanup(stop)
			Expect(logs.String()).To(ContainSubstring("level=WARN"))
			Expect(logs.String()).To(ContainSubstring("schema-mixed files are not yet routable; split by schema"))
			Expect(logs.String()).To(ContainSubstring(path))

			conn, r := dialManual(addr, "")
			_, err := conn.Write([]byte("schema=trades|stype_in=raw_symbol|symbols=ESH1\nstart_session\n"))
			Expect(err).ToNot(HaveOccurred())
			recs := readRecords(dbn.NewDbnScanner(r), -1)
			Expect(recs).ToNot(BeEmpty())
			Expect(dbn.TrimNullBytes(errorMsgOf(recs[0]).Error[:])).To(Equal(
				"No data for schema trades in dataset GLBX.MDP3 (its schema-mixed files are not yet routable; split them by schema)"))
		})

		It("fails when no files match", func() {
			_, err := NewServer(ServerConfig{Files: []string{"../../tests/data/does-not-exist-*.dbn"}})
			Expect(err).To(HaveOccurred())
		})
	})

	Context("authentication", func() {
		It("authenticates any key when ApiKey is unset", func() {
			addr, stop := startTestServer(ServerConfig{Rate: 1})
			defer stop()

			client := newTestClient(addr, testServerDataset, dbn.Encoding_Dbn)
			sessionID, err := client.Authenticate(strings.Repeat("a", dbn_live.API_KEY_LENGTH))
			Expect(err).ToNot(HaveOccurred())
			Expect(sessionID).To(Equal("1"))
			Expect(client.GetLsgVersion()).ToNot(BeEmpty())

			client2 := newTestClient(addr, testServerDataset, dbn.Encoding_Dbn)
			sessionID2, err := client2.Authenticate(strings.Repeat("b", dbn_live.API_KEY_LENGTH))
			Expect(err).ToNot(HaveOccurred())
			Expect(sessionID2).To(Equal("2"))
		})

		It("accepts the right key and rejects a wrong key when ApiKey is set", func() {
			goodKey := strings.Repeat("g", dbn_live.API_KEY_LENGTH)
			addr, stop := startTestServer(ServerConfig{Rate: 1, ApiKey: goodKey})
			defer stop()

			good := newTestClient(addr, testServerDataset, dbn.Encoding_Dbn)
			sessionID, err := good.Authenticate(goodKey)
			Expect(err).ToNot(HaveOccurred())
			Expect(sessionID).ToNot(BeEmpty())

			bad := newTestClient(addr, testServerDataset, dbn.Encoding_Dbn)
			_, err = bad.Authenticate(strings.Repeat("w", dbn_live.API_KEY_LENGTH))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("Authentication failed."))
		})

		It("rejects an unknown dataset", func() {
			addr, stop := startTestServer(ServerConfig{Rate: 1})
			defer stop()

			client := newTestClient(addr, "XNAS.ITCH", dbn.Encoding_Dbn)
			_, err := client.Authenticate(strings.Repeat("a", dbn_live.API_KEY_LENGTH))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("Unknown dataset XNAS.ITCH."))
		})

		It("rejects json encoding", func() {
			addr, stop := startTestServer(ServerConfig{Rate: 1})
			defer stop()

			client := newTestClient(addr, testServerDataset, dbn.Encoding_Json)
			_, err := client.Authenticate(strings.Repeat("a", dbn_live.API_KEY_LENGTH))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("Unsupported encoding json; dbn-go-live-server supports dbn only."))
		})

		It("requires a well-formed CRAM reply when ApiKey is unset", func() {
			addr, stop := startTestServer(ServerConfig{Rate: 1})
			defer stop()

			attempt := func(auth string) *dbn_live.AuthenticationResponseMsg {
				conn, err := net.Dial("tcp", addr.String())
				Expect(err).ToNot(HaveOccurred())
				defer conn.Close()
				r := bufio.NewReader(conn)
				_, err = r.ReadBytes('\n') // greeting
				Expect(err).ToNot(HaveOccurred())
				_, err = r.ReadBytes('\n') // challenge
				Expect(err).ToNot(HaveOccurred())
				_, err = conn.Write([]byte("auth=" + auth + "|dataset=" + testServerDataset + "\n"))
				Expect(err).ToNot(HaveOccurred())
				line, err := r.ReadBytes('\n')
				Expect(err).ToNot(HaveOccurred())
				resp := dbn_live.NewAuthenticationResponseMsgFromBytes(line)
				Expect(resp).ToNot(BeNil())
				if resp.Success == "0" {
					_, err = r.ReadBytes('\n')
					Expect(err).To(Equal(io.EOF)) // connection closed
				}
				return resp
			}

			resp := attempt("garbage")
			Expect(resp.Success).To(Equal("0"))
			Expect(resp.Error).To(Equal("Authentication failed."))

			// Right length but uppercase hex, and wrong bucket length.
			Expect(attempt(strings.Repeat("A", 64) + "-abcde").Success).To(Equal("0"))
			Expect(attempt(strings.Repeat("a", 64) + "-abcd").Success).To(Equal("0"))
			Expect(attempt(strings.Repeat("a", 64) + "_abcde").Success).To(Equal("0"))

			wellFormed := generateCramReply(strings.Repeat("k", dbn_live.API_KEY_LENGTH), "anything")
			Expect(attempt(wellFormed).Success).To(Equal("1"))
		})

		It("rejects an unparsable auth request", func() {
			addr, stop := startTestServer(ServerConfig{Rate: 1})
			defer stop()

			conn, err := net.Dial("tcp", addr.String())
			Expect(err).ToNot(HaveOccurred())
			defer conn.Close()
			r := bufio.NewReader(conn)
			greeting, err := r.ReadBytes('\n')
			Expect(err).ToNot(HaveOccurred())
			Expect(dbn_live.NewGreetingMsgFromBytes(greeting)).ToNot(BeNil())
			challenge, err := r.ReadBytes('\n')
			Expect(err).ToNot(HaveOccurred())
			Expect(dbn_live.NewChallengeRequestMsgFromBytes(challenge).Cram).To(MatchRegexp(`^[A-Za-z0-9]{32}$`))

			_, err = conn.Write([]byte("hello=world\n"))
			Expect(err).ToNot(HaveOccurred())
			line, err := r.ReadBytes('\n')
			Expect(err).ToNot(HaveOccurred())
			resp := dbn_live.NewAuthenticationResponseMsgFromBytes(line)
			Expect(resp).ToNot(BeNil())
			Expect(resp.Success).To(Equal("0"))
			_, err = r.ReadBytes('\n')
			Expect(err).To(HaveOccurred()) // EOF
		})
	})

	Context("connections", func() {
		It("closes a connection that does not authenticate in time", func() {
			addr, stop := startTestServer(ServerConfig{Rate: 1, HandshakeTimeout: 100 * time.Millisecond})
			defer stop()

			conn, err := net.Dial("tcp", addr.String())
			Expect(err).ToNot(HaveOccurred())
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			r := bufio.NewReader(conn)
			for err == nil { // greeting and challenge, then EOF once the deadline passes
				_, err = r.ReadBytes('\n')
			}
			Expect(err).To(Equal(io.EOF))
		})

		It("keeps the deadline off an authenticated session", func() {
			addr, stop := startTestServer(ServerConfig{Rate: 1, HandshakeTimeout: 100 * time.Millisecond})
			defer stop()

			conn, _ := dialAuthenticated(addr)
			time.Sleep(300 * time.Millisecond)
			_, err := conn.Write([]byte("schema=mbp-1|stype_in=raw_symbol|symbols=ESH1\n"))
			Expect(err).ToNot(HaveOccurred())
			_, err = conn.Write([]byte("start_session\n"))
			Expect(err).ToNot(HaveOccurred())
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			magic := make([]byte, 3)
			_, err = io.ReadFull(conn, magic)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(magic)).To(Equal("DBN"))
		})

		It("retries temporary accept errors", func() {
			srv, err := NewServer(ServerConfig{Files: []string{testServerFile}, Rate: 1})
			Expect(err).ToNot(HaveOccurred())
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			Expect(err).ToNot(HaveOccurred())
			serveErr := make(chan error, 1)
			go func() { serveErr <- srv.Serve(&flakyListener{Listener: ln, failures: 3}) }()

			dialAuthenticated(ln.Addr().(*net.TCPAddr))
			Expect(srv.Close()).To(Succeed())
			Eventually(serveErr, 2*time.Second).Should(Receive(BeNil()))
		})
	})

	Context("Close", func() {
		It("returns with no clients and may be called twice", func() {
			srv, err := NewServer(ServerConfig{Files: []string{testServerFile}, Rate: 1})
			Expect(err).ToNot(HaveOccurred())
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			Expect(err).ToNot(HaveOccurred())
			serveErr := make(chan error, 1)
			go func() { serveErr <- srv.Serve(ln) }()

			Expect(srv.Close()).To(Succeed())
			Eventually(serveErr, 2*time.Second).Should(Receive(BeNil()))
			Expect(srv.Close()).To(Succeed())
		})

		It("unblocks and disconnects authenticated and unauthenticated sessions", func() {
			srv, err := NewServer(ServerConfig{Files: []string{testServerFile}, Rate: 1})
			Expect(err).ToNot(HaveOccurred())
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			Expect(err).ToNot(HaveOccurred())
			addr := ln.Addr().(*net.TCPAddr)
			serveErr := make(chan error, 1)
			go func() { serveErr <- srv.Serve(ln) }()

			authed, authedReader := dialAuthenticated(addr)

			// A connection that never sends its auth request.
			idle, err := net.Dial("tcp", addr.String())
			Expect(err).ToNot(HaveOccurred())
			defer idle.Close()
			idleReader := bufio.NewReader(idle)
			_, err = idleReader.ReadBytes('\n') // greeting
			Expect(err).ToNot(HaveOccurred())

			closed := make(chan error, 1)
			go func() { closed <- srv.Close() }()
			Eventually(closed, 2*time.Second).Should(Receive(BeNil()))

			Eventually(serveErr, 2*time.Second).Should(Receive(BeNil()))

			_ = idle.SetReadDeadline(time.Now().Add(2 * time.Second))
			for err == nil { // drain the challenge, then expect EOF
				_, err = idleReader.ReadBytes('\n')
			}
			Expect(err).To(Equal(io.EOF))

			_ = authed.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, err = authedReader.ReadByte()
			Expect(err).To(Equal(io.EOF))
		})

		It("closes the listener when Serve is called after Close", func() {
			srv, err := NewServer(ServerConfig{Files: []string{testServerFile}, Rate: 1})
			Expect(err).ToNot(HaveOccurred())
			Expect(srv.Close()).To(Succeed())
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			Expect(err).ToNot(HaveOccurred())
			Expect(srv.Serve(ln)).To(Succeed())
			_, err = ln.Accept()
			Expect(err).To(HaveOccurred())
		})
	})
})
