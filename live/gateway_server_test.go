// Copyright (c) 2026 Neomantra Corp

package dbn_live

import (
	"time"

	"github.com/NimbleMarkets/dbn-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Server-side control messages", func() {
	It("round-trips greeting, challenge and auth response", func() {
		greeting := &GreetingMsg{LsgVersion: "0.1.0"}
		Expect(greeting.Encode()).To(Equal([]byte("lsg_version=0.1.0\n")))
		Expect(NewGreetingMsgFromBytes(greeting.Encode())).To(Equal(greeting))

		challenge := &ChallengeRequestMsg{Cram: "abcdef0123"}
		Expect(challenge.Encode()).To(Equal([]byte("cram=abcdef0123\n")))
		Expect(NewChallengeRequestMsgFromBytes(challenge.Encode())).To(Equal(challenge))

		ok := &AuthenticationResponseMsg{Success: "1", SessionID: "12345"}
		Expect(ok.Encode()).To(Equal([]byte("success=1|session_id=12345\n")))
		Expect(NewAuthenticationResponseMsgFromBytes(ok.Encode())).To(Equal(ok))

		bad := &AuthenticationResponseMsg{Success: "0", Error: "Authentication failed"}
		Expect(bad.Encode()).To(Equal([]byte("success=0|error=Authentication failed\n")))
		Expect(NewAuthenticationResponseMsgFromBytes(bad.Encode())).To(Equal(bad))
	})

	It("parses an official-client auth request", func() {
		msg, err := ParseAuthenticationRequestMsg([]byte("auth=abc-12345|dataset=GLBX.MDP3|encoding=dbn|compression=zstd|ts_out=1|heartbeat_interval_s=5|client=Python 0.50.0\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(msg.Auth).To(Equal("abc-12345"))
		Expect(msg.Dataset).To(Equal("GLBX.MDP3"))
		Expect(msg.Encoding).To(Equal(dbn.Encoding_Dbn))
		Expect(msg.Compression).To(Equal(dbn.Compress_ZStd))
		Expect(msg.TsOut).To(BeTrue())
		Expect(msg.PrettyPx).To(BeFalse())
		Expect(msg.PrettyTs).To(BeFalse())
		Expect(msg.HeartbeatIntervalS).To(Equal(uint32(5)))
		Expect(msg.Client).To(Equal("Python 0.50.0"))
	})

	It("applies defaults and parses optional auth request keys", func() {
		msg, err := ParseAuthenticationRequestMsg([]byte("auth=a|dataset=D\n"))
		Expect(err).ToNot(HaveOccurred())
		def := NewAuthenticationRequestMsg()
		Expect(msg.Encoding).To(Equal(def.Encoding))
		Expect(msg.Client).To(Equal(def.Client))
		Expect(msg.Compression).To(Equal(dbn.Compress_None))
		Expect(msg.HeartbeatIntervalS).To(BeZero())

		msg, err = ParseAuthenticationRequestMsg([]byte("auth=a|dataset=D|encoding=json|pretty_px=1|pretty_ts=1|slow_reader_behavior=skip\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(msg.Encoding).To(Equal(dbn.Encoding_Json))
		Expect(msg.PrettyPx).To(BeTrue())
		Expect(msg.PrettyTs).To(BeTrue())
		Expect(msg.SlowReaderBehavior).To(Equal(dbn.SlowReaderBehavior_Skip))
	})

	It("rejects auth request missing dataset", func() {
		_, err := ParseAuthenticationRequestMsg([]byte("auth=abc-12345|encoding=dbn\n"))
		Expect(err).To(HaveOccurred())
		_, err = ParseAuthenticationRequestMsg([]byte("dataset=GLBX.MDP3\n"))
		Expect(err).To(HaveOccurred())
	})

	It("rejects malformed auth request values", func() {
		for _, s := range []string{
			"auth=a|dataset=D|encoding=bogus\n",
			"auth=a|dataset=D|compression=gzip\n",
			"auth=a|dataset=D|slow_reader_behavior=nope\n",
			"auth=a|dataset=D|ts_out=yes\n",
			"auth=a|dataset=D|heartbeat_interval_s=abc\n",
		} {
			_, err := ParseAuthenticationRequestMsg([]byte(s))
			Expect(err).To(HaveOccurred(), s)
		}
	})

	It("round-trips subscription with id and is_last=0", func() {
		start := time.Unix(0, 1700000000123456789)
		in := &SubscriptionRequestMsg{
			Schema:   "mbp-1",
			StypeIn:  dbn.SType_RawSymbol,
			Symbols:  []string{"ESH1", "ESM1"},
			Start:    start,
			Snapshot: true,
			ID:       7,
			Partial:  true,
		}
		out, err := ParseSubscriptionRequestMsg(in.Encode())
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Schema).To(Equal("mbp-1"))
		Expect(out.StypeIn).To(Equal(dbn.SType_RawSymbol))
		Expect(out.Symbols).To(Equal([]string{"ESH1", "ESM1"}))
		Expect(out.Start.Equal(start)).To(BeTrue())
		Expect(out.Snapshot).To(BeTrue())
		Expect(out.ID).To(Equal(uint32(7)))
		Expect(out.Partial).To(BeTrue())
		Expect(string(in.Encode())).To(ContainSubstring("|id=7"))
		Expect(string(in.Encode())).To(ContainSubstring("|is_last=0"))
	})

	It("parses subscription defaults and rejects missing keys", func() {
		out, err := ParseSubscriptionRequestMsg([]byte("schema=mbp-1|stype_in=raw_symbol|start=|symbols=ESH1\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Start.IsZero()).To(BeTrue())
		Expect(out.Partial).To(BeFalse())
		Expect(out.ID).To(BeZero())

		out, err = ParseSubscriptionRequestMsg([]byte("schema=mbp-1|stype_in=raw_symbol|symbols=ESH1|is_last=1\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Partial).To(BeFalse())

		for _, s := range []string{
			"stype_in=raw_symbol|symbols=ESH1\n",
			"schema=mbp-1|symbols=ESH1\n",
			"schema=mbp-1|stype_in=raw_symbol\n",
			"schema=mbp-1|stype_in=bogus|symbols=ESH1\n",
			"schema=mbp-1|stype_in=raw_symbol|start=abc|symbols=ESH1\n",
			"schema=mbp-1|stype_in=raw_symbol|symbols=ESH1|is_last=2\n",
		} {
			_, err := ParseSubscriptionRequestMsg([]byte(s))
			Expect(err).To(HaveOccurred(), s)
		}
	})

	It("existing client subscription encoding is unchanged", func() {
		msg := &SubscriptionRequestMsg{
			Schema:  "mbp-1",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		}
		Expect(string(msg.Encode())).To(Equal("schema=mbp-1|stype_in=raw_symbol|symbols=ESH1\n"))
	})

	It("parses session start", func() {
		msg, err := ParseSessionStartMsg((&SessionStartMsg{StartSession: "0"}).Encode())
		Expect(err).ToNot(HaveOccurred())
		Expect(msg.StartSession).To(Equal("0"))
		_, err = ParseSessionStartMsg([]byte("foo=bar\n"))
		Expect(err).To(HaveOccurred())
	})

	It("parses a bare start_session", func() {
		for _, in := range []string{"start_session\n", "start_session", "start_session=\n", "start_session=0|x=y\n"} {
			msg, err := ParseSessionStartMsg([]byte(in))
			Expect(err).ToNot(HaveOccurred(), in)
			Expect(msg).ToNot(BeNil())
		}
		_, err := ParseSessionStartMsg([]byte("start_sessions\n"))
		Expect(err).To(HaveOccurred())
	})

	It("accepts true/false booleans case-insensitively", func() {
		a, err := ParseAuthenticationRequestMsg([]byte("auth=a|dataset=D|ts_out=true|pretty_px=FALSE\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(a.TsOut).To(BeTrue())
		Expect(a.PrettyPx).To(BeFalse())
		s, err := ParseSubscriptionRequestMsg([]byte("schema=mbp-1|stype_in=raw_symbol|snapshot=False|is_last=False|symbols=A\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Snapshot).To(BeFalse())
		Expect(s.Partial).To(BeTrue())
	})

	It("rejects empty symbols and drops empty symbol entries", func() {
		_, err := ParseSubscriptionRequestMsg([]byte("schema=mbp-1|stype_in=raw_symbol|symbols=\n"))
		Expect(err).To(HaveOccurred())
		_, err = ParseSubscriptionRequestMsg([]byte("schema=mbp-1|stype_in=raw_symbol|symbols=,,\n"))
		Expect(err).To(HaveOccurred())
		out, err := ParseSubscriptionRequestMsg([]byte("schema=mbp-1|stype_in=raw_symbol|symbols=A,,B\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Symbols).To(Equal([]string{"A", "B"}))
	})

	It("tolerates CRLF line endings", func() {
		msg, err := ParseAuthenticationRequestMsg([]byte("auth=a|dataset=D|ts_out=1\r\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(msg.Dataset).To(Equal("D"))
		Expect(msg.TsOut).To(BeTrue())

		sub, err := ParseSubscriptionRequestMsg([]byte("schema=mbp-1|stype_in=raw_symbol|symbols=ESH1,NQH1\r\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(sub.Symbols).To(Equal([]string{"ESH1", "NQH1"}))

		start, err := ParseSessionStartMsg([]byte("start_session\r\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(start.StartSession).To(BeEmpty())
	})

	It("defaults slow_reader_behavior to warn", func() {
		msg, err := ParseAuthenticationRequestMsg([]byte("auth=a|dataset=D\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(msg.SlowReaderBehavior).To(Equal(dbn.SlowReaderBehavior_Warn))
		Expect(string(msg.Encode())).ToNot(ContainSubstring("slow_reader_behavior"))
	})

	It("keeps an auth response error on one line and one field", func() {
		bad := &AuthenticationResponseMsg{Success: "0", Error: "bad|key\r\nsuccess=1"}
		Expect(string(bad.Encode())).To(Equal("success=0|error=bad key  success=1\n"))
		Expect(NewAuthenticationResponseMsgFromBytes(bad.Encode()).Success).To(Equal("0"))
	})

	It("VerifyCramReply accepts generateCramReply output and rejects a wrong key", func() {
		apiKey := "db-0123456789abcdefghijklmnopqrs"
		Expect(apiKey).To(HaveLen(API_KEY_LENGTH))
		reply := generateCramReply(apiKey, "challenge")
		Expect(VerifyCramReply(apiKey, "challenge", reply)).To(BeTrue())
		Expect(VerifyCramReply("db-0123456789abcdefghijklmnopqrt", "challenge", reply)).To(BeFalse())
		Expect(VerifyCramReply(apiKey, "other", reply)).To(BeFalse())
		Expect(VerifyCramReply("short", "challenge", reply)).To(BeFalse())
		Expect(VerifyCramReply(apiKey, "challenge", "")).To(BeFalse())
	})

	It("round-trips unsubscription with and without is_last=0", func() {
		in := &UnsubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_Parent,
			Symbols: []string{"ES.FUT", "NQ.FUT"},
			Partial: true,
		}
		out, err := ParseUnsubscriptionRequestMsg(in.Encode())
		Expect(err).ToNot(HaveOccurred())
		Expect(out).To(Equal(in))

		final := &UnsubscriptionRequestMsg{
			Schema:  "mbp-1",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		}
		outFinal, err := ParseUnsubscriptionRequestMsg(final.Encode())
		Expect(err).ToNot(HaveOccurred())
		Expect(outFinal).To(Equal(final))
	})

	It("rejects unsubscribe lines in ParseSubscriptionRequestMsg and malformed unsubscriptions", func() {
		_, err := ParseSubscriptionRequestMsg([]byte("unsubscribe|schema=trades|stype_in=raw_symbol|symbols=ESH1\n"))
		Expect(err).To(HaveOccurred())

		out, err := ParseUnsubscriptionRequestMsg([]byte("unsubscribe|schema=trades|stype_in=raw_symbol|symbols=A,,B|is_last=true\r\n"))
		Expect(err).ToNot(HaveOccurred())
		Expect(out.Symbols).To(Equal([]string{"A", "B"}))
		Expect(out.Partial).To(BeFalse())

		for _, s := range []string{
			"schema=trades|stype_in=raw_symbol|symbols=ESH1\n",
			"unsubscribe\n",
			"unsubscribe|stype_in=raw_symbol|symbols=ESH1\n",
			"unsubscribe|schema=trades|symbols=ESH1\n",
			"unsubscribe|schema=trades|stype_in=raw_symbol\n",
			"unsubscribe|schema=trades|stype_in=raw_symbol|symbols=,,\n",
			"unsubscribe|schema=trades|stype_in=bogus|symbols=ESH1\n",
			"unsubscribe|schema=trades|stype_in=raw_symbol|symbols=ESH1|is_last=2\n",
		} {
			_, err := ParseUnsubscriptionRequestMsg([]byte(s))
			Expect(err).To(HaveOccurred(), s)
		}
	})
})
