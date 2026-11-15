// Copyright (c) 2024 Neomantra Corp

package dbn_live

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/version"
)

// validateControlValue returns an error if value contains a character that
// would delimit a field ('|') or a message ('\r', '\n') in the gateway line protocol.
func validateControlValue(name string, value string) error {
	if strings.ContainsAny(value, "|\r\n") {
		return fmt.Errorf("field %s must not contain '|' or newline", name)
	}
	return nil
}

// Returns a string key/value map from a Databento control message
// The format is: "k1=v1|k2=v2|k3=v3\n"
func parseControlMessage(b []byte) map[string]string {
	m := make(map[string]string)
	b = bytes.TrimRight(b, "\r\n") // tolerate CRLF line endings
	if len(b) == 0 {
		return m
	}
	kvs := bytes.Split(b, []byte{'|'})
	for _, kv := range kvs {
		equals := bytes.IndexByte(kv, '=')
		if equals == -1 {
			continue
		}
		k := string(kv[:equals])
		v := string(kv[equals+1:])
		m[k] = v
	}
	return m
}

// GreetingMsg is a greeting message sent by the gateway upon connection.
type GreetingMsg struct {
	LsgVersion string // key: lsg_version
}

// NewGreetingMsgFromBytes parses a control message and returns a GreetingMsg
// Returns nil if required fields are missing.
func NewGreetingMsgFromBytes(b []byte) *GreetingMsg {
	m := parseControlMessage(b)
	version, ok := m["lsg_version"]
	if !ok {
		return nil // required
	}
	return &GreetingMsg{LsgVersion: version}
}

// Encode converts GreetingMsg to its line protocol representation.
func (m *GreetingMsg) Encode() []byte {
	return fmt.Appendf(nil, "lsg_version=%s\n", m.LsgVersion)
}

// ChallengeRequestMsg is sent by the gateway upon connection.
type ChallengeRequestMsg struct {
	Cram string // key: cram
}

// NewChallengeRequestMsgFromBytes parses a control message and returns a ChallengeRequestMsg
// Returns nil if required fields are missing.
func NewChallengeRequestMsgFromBytes(b []byte) *ChallengeRequestMsg {
	m := parseControlMessage(b)
	cram, ok := m["cram"]
	if !ok {
		return nil // required
	}
	return &ChallengeRequestMsg{Cram: cram}
}

// Encode converts ChallengeRequestMsg to its line protocol representation.
func (m *ChallengeRequestMsg) Encode() []byte {
	return fmt.Appendf(nil, "cram=%s\n", m.Cram)
}

// AuthenticationResponseMsg is an authentication response is sent by the gateway after a valid
// authentication request is sent to the gateway.
// https://databento.com/docs/api-reference-live/gateway-control-messages/authentication-response
type AuthenticationResponseMsg struct {
	Success   string // key: success
	Error     string // key: error
	SessionID string // key: session_id
}

// NewAuthenticationResponseMsgFromBytes parses a control message and returns a AuthenticationResponseMsg
// Returns nil if required fields are missing.
func NewAuthenticationResponseMsgFromBytes(b []byte) *AuthenticationResponseMsg {
	m := parseControlMessage(b)
	success, ok := m["success"]
	if !ok {
		return nil // required
	}
	return &AuthenticationResponseMsg{
		Success:   success,
		Error:     m["error"],
		SessionID: m["session_id"],
	}
}

// controlValueReplacer blanks the characters that would end a control message
// value or line early.
var controlValueReplacer = strings.NewReplacer("|", " ", "\n", " ", "\r", " ")

// Encode converts AuthenticationResponseMsg to its line protocol representation.
// A Success of "1" yields a session_id; anything else yields an error.
// Any '|', '\n' or '\r' in the values is replaced by a space.
func (m *AuthenticationResponseMsg) Encode() []byte {
	if m.Success == "1" {
		return fmt.Appendf(nil, "success=1|session_id=%s\n", controlValueReplacer.Replace(m.SessionID))
	}
	return fmt.Appendf(nil, "success=0|error=%s\n", controlValueReplacer.Replace(m.Error))
}

// AuthenticationRequestMsg is an authentication request is sent to the gateway after a challenge response is received.
// This is required to authenticate a user.
// https://databento.com/docs/api-reference-live/client-control-messages/authentication-request
type AuthenticationRequestMsg struct {
	Auth               string                 // key: auth, required
	Dataset            string                 // key: dataset, required
	Client             string                 // key: client
	Encoding           dbn.Encoding           // key: encoding
	Compression        dbn.Compression        // key: compression
	TsOut              bool                   // key: ts_out
	PrettyPx           bool                   // key: pretty_px
	PrettyTs           bool                   // key: pretty_ts
	HeartbeatIntervalS uint32                 // key: heartbeat_interval_s (in seconds); 0 means use server default
	SlowReaderBehavior dbn.SlowReaderBehavior // key: slow_reader_behavior, default "warn"
}

// NewAuthenticationRequestMsg parses a control message and returns a AuthenticationRequestMsg
// Returns nil if required fields are missing.
func NewAuthenticationRequestMsg() AuthenticationRequestMsg {
	return AuthenticationRequestMsg{
		Encoding:           dbn.Encoding_Dbn,
		Client:             "dbn-go_" + version.Get(),
		SlowReaderBehavior: defaultGatewaySlowReaderBehavior,
	}
}

const defaultGatewayEncoding = dbn.Encoding_Dbn
const defaultGatewayCompression = dbn.Compress_None
const defaultGatewaySlowReaderBehavior = dbn.SlowReaderBehavior_Warn

// Encode converts AuthenticationRequestMsg to its line protocol representation.
func (m *AuthenticationRequestMsg) Encode() []byte {
	b := fmt.Appendf(nil, "auth=%s|dataset=%s|client=%s",
		m.Auth, m.Dataset, m.Client)
	if m.Encoding != defaultGatewayEncoding {
		if str := m.Encoding.String(); str != "" {
			b = fmt.Appendf(b, "|encoding=%s", str)
		}
	}
	if m.Compression != defaultGatewayCompression {
		if str := m.Compression.String(); str != "" {
			b = fmt.Appendf(b, "|compression=%s", str)
		}
	}
	if m.TsOut {
		b = fmt.Appendf(b, "|ts_out=1")
	}
	if m.PrettyPx {
		b = fmt.Appendf(b, "|pretty_px=1")
	}
	if m.PrettyTs {
		b = fmt.Appendf(b, "|pretty_ts=1")
	}
	if m.HeartbeatIntervalS != 0 {
		b = fmt.Appendf(b, "|heartbeat_interval_s=%d", m.HeartbeatIntervalS)
	}
	if m.SlowReaderBehavior != defaultGatewaySlowReaderBehavior {
		if str := m.SlowReaderBehavior.String(); str != "" {
			b = fmt.Appendf(b, "|slow_reader_behavior=%s", str)
		}
	}
	b = append(b, '\n')
	return b
}

// ParseAuthenticationRequestMsg parses a client's authentication request.
// The "auth" and "dataset" keys are required; absent optional keys take the
// same defaults as NewAuthenticationRequestMsg.
func ParseAuthenticationRequestMsg(b []byte) (*AuthenticationRequestMsg, error) {
	m := parseControlMessage(b)
	msg := NewAuthenticationRequestMsg()

	var ok bool
	if msg.Auth, ok = m["auth"]; !ok {
		return nil, errors.New("authentication request missing required key: auth")
	}
	if msg.Dataset, ok = m["dataset"]; !ok {
		return nil, errors.New("authentication request missing required key: dataset")
	}
	if v, ok := m["client"]; ok {
		msg.Client = v
	}

	var err error
	if v, ok := m["encoding"]; ok {
		if msg.Encoding, err = dbn.EncodingFromString(v); err != nil {
			return nil, err
		}
	}
	if v, ok := m["compression"]; ok {
		if msg.Compression, err = dbn.CompressionFromString(v); err != nil {
			return nil, err
		}
	}
	if v, ok := m["slow_reader_behavior"]; ok {
		if msg.SlowReaderBehavior, err = dbn.SlowReaderBehaviorFromString(v); err != nil {
			return nil, err
		}
	}
	for _, f := range []struct {
		key string
		dst *bool
	}{
		{"ts_out", &msg.TsOut},
		{"pretty_px", &msg.PrettyPx},
		{"pretty_ts", &msg.PrettyTs},
	} {
		if v, ok := m[f.key]; ok {
			if *f.dst, err = parseControlBool(f.key, v); err != nil {
				return nil, err
			}
		}
	}
	if v, ok := m["heartbeat_interval_s"]; ok {
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid heartbeat_interval_s '%s': %w", v, err)
		}
		msg.HeartbeatIntervalS = uint32(n)
	}
	return &msg, nil
}

// parseControlBool parses a control message boolean: "0" or "1",
// also tolerating "true" or "false" in any case.
func parseControlBool(key, v string) (bool, error) {
	switch strings.ToLower(v) {
	case "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("invalid %s '%s': must be 0 or 1", key, v)
	}
}

// A subscription request is sent to the gateway upon request from the client.
type SubscriptionRequestMsg struct {
	Schema   string    // key: schema
	StypeIn  dbn.SType // key: stype_in
	Symbols  []string  // key: symbols (comma separated)
	Start    time.Time // key: start (nanoseconds since epoch)
	Snapshot bool      // key: snapshot (int)
	ID       uint32    // key: id, optional; encoded only when nonzero
	Partial  bool      // inverse of key is_last; encoded as "is_last=0" only when true
}

// Encode converts SubscriptionRequestMsg to its line protocol representation.
func (m *SubscriptionRequestMsg) Encode() []byte {
	b := fmt.Appendf(nil, "schema=%s|stype_in=%s", m.Schema, m.StypeIn.String())

	if !m.Start.IsZero() {
		b = fmt.Appendf(b, "|start=%d", m.Start.UnixNano())
	}
	if m.Snapshot {
		b = append(b, "|snapshot=1"...)
	}
	if m.ID != 0 {
		b = fmt.Appendf(b, "|id=%d", m.ID)
	}
	if m.Partial {
		b = append(b, "|is_last=0"...)
	}

	b = append(b, "|symbols="...)
	isFirst := true
	for _, symbol := range m.Symbols {
		if !isFirst {
			b = append(b, ',')
		}
		b = append(b, symbol...)
		isFirst = false
	}
	b = append(b, '\n')
	return b
}

// parseSubCommon extracts the shared schema, stype_in, symbols, and is_last
// fields from a subscription or unsubscription control message map.
func parseSubCommon(m map[string]string, kind string) (schema string, stypeIn dbn.SType, symbols []string, partial bool, err error) {
	var ok bool
	if schema, ok = m["schema"]; !ok {
		return "", 0, nil, false, fmt.Errorf("%s request missing required key: schema", kind)
	}
	stypeStr, ok := m["stype_in"]
	if !ok {
		return "", 0, nil, false, fmt.Errorf("%s request missing required key: stype_in", kind)
	}
	if stypeIn, err = dbn.STypeFromString(stypeStr); err != nil {
		return "", 0, nil, false, err
	}
	symStr, ok := m["symbols"]
	if !ok {
		return "", 0, nil, false, fmt.Errorf("%s request missing required key: symbols", kind)
	}
	for _, sym := range strings.Split(symStr, ",") {
		if sym != "" {
			symbols = append(symbols, sym)
		}
	}
	if len(symbols) == 0 {
		return "", 0, nil, false, fmt.Errorf("%s request has empty symbols", kind)
	}
	if v, ok := m["is_last"]; ok {
		isLast, err := parseControlBool("is_last", v)
		if err != nil {
			return "", 0, nil, false, err
		}
		partial = !isLast
	}
	return schema, stypeIn, symbols, partial, nil
}

// ParseSubscriptionRequestMsg parses a client's subscription request.
// The "schema", "stype_in" and "symbols" keys are required.
// "start" is nanoseconds since the epoch, or empty or absent.
func ParseSubscriptionRequestMsg(b []byte) (*SubscriptionRequestMsg, error) {
	first, _, _ := bytes.Cut(bytes.TrimRight(b, "\r\n"), []byte{'|'})
	if bytes.IndexByte(first, '=') == -1 {
		return nil, errors.New("subscription request missing required key: schema")
	}
	m := parseControlMessage(b)
	schema, stypeIn, symbols, partial, err := parseSubCommon(m, "subscription")
	if err != nil {
		return nil, err
	}
	msg := &SubscriptionRequestMsg{
		Schema:  schema,
		StypeIn: stypeIn,
		Symbols: symbols,
		Partial: partial,
	}

	if v := m["start"]; v != "" {
		ns, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid start '%s': %w", v, err)
		}
		msg.Start = time.Unix(0, ns).UTC()
	}
	if v, ok := m["snapshot"]; ok {
		if msg.Snapshot, err = parseControlBool("snapshot", v); err != nil {
			return nil, err
		}
	}
	if v, ok := m["id"]; ok {
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid id '%s': %w", v, err)
		}
		msg.ID = uint32(n)
	}
	return msg, nil
}

// MaxSymbolsPerControlMessage is the most symbols LiveClient puts in one
// control message; longer lists are split across messages. It matches the
// chunk size used by Databento's Rust and C++ clients.
const MaxSymbolsPerControlMessage = 500

// An unsubscription request is sent to the gateway upon request from the client.
// It removes Symbols from the session's subscriptions for Schema.
//
// The symbols don't need to match an earlier subscription: any subset of the
// subscribed symbols can be removed, and the symbol ALL_SYMBOLS removes every
// symbol subscribed with the schema. Other schemas are unaffected.
//
// StypeIn must be SType_RawSymbol, SType_Parent, or SType_InstrumentId, and
// compatible with how the symbols were subscribed: symbols subscribed by raw
// symbol, instrument ID, or continuous contract are removed by raw symbol or
// instrument ID, and symbols subscribed by parent only by parent.
// https://databento.com/docs/api-live/client/unsubscribe
type UnsubscriptionRequestMsg struct {
	Schema  string    // key: schema
	StypeIn dbn.SType // key: stype_in
	Symbols []string  // key: symbols (comma separated)
	Partial bool      // inverse of key is_last; encoded as "is_last=0" only when true
}

// Encode converts UnsubscriptionRequestMsg to its line protocol representation.
func (m *UnsubscriptionRequestMsg) Encode() []byte {
	b := fmt.Appendf(nil, "unsubscribe|schema=%s|stype_in=%s", m.Schema, m.StypeIn.String())

	b = append(b, "|symbols="...)
	isFirst := true
	for _, symbol := range m.Symbols {
		if !isFirst {
			b = append(b, ',')
		}
		b = append(b, symbol...)
		isFirst = false
	}
	if m.Partial {
		b = append(b, "|is_last=0"...)
	}
	b = append(b, '\n')
	return b
}

// ParseUnsubscriptionRequestMsg parses a client's unsubscription request.
// The line must begin with "unsubscribe|" and include "schema", "stype_in", and "symbols".
func ParseUnsubscriptionRequestMsg(b []byte) (*UnsubscriptionRequestMsg, error) {
	line := bytes.TrimRight(b, "\r\n")
	first, rest, hasRest := bytes.Cut(line, []byte{'|'})
	if string(first) != "unsubscribe" || !hasRest {
		return nil, errors.New("unsubscription request missing leading unsubscribe verb")
	}
	m := parseControlMessage(rest)
	schema, stypeIn, symbols, partial, err := parseSubCommon(m, "unsubscription")
	if err != nil {
		return nil, err
	}
	return &UnsubscriptionRequestMsg{
		Schema:  schema,
		StypeIn: stypeIn,
		Symbols: symbols,
		Partial: partial,
	}, nil
}

// A session start message is sent to the gateway upon request from the client.
type SessionStartMsg struct {
	StartSession string // key: start_session
}

// Encode converts SessionStartMsg to its line protocol representation.
func (m *SessionStartMsg) Encode() []byte {
	return fmt.Appendf(nil, "start_session=%s\n", m.StartSession)
}

// ParseSessionStartMsg parses a client's session start message.
// The line must begin with the "start_session" key, with or without a value.
func ParseSessionStartMsg(b []byte) (*SessionStartMsg, error) {
	line := strings.TrimRight(string(b), "\r\n")
	first, _, _ := strings.Cut(line, "|")
	key, value, _ := strings.Cut(first, "=")
	if key != "start_session" {
		return nil, errors.New("session start missing required key: start_session")
	}
	return &SessionStartMsg{StartSession: value}, nil
}

// VerifyCramReply reports whether reply is the correct CRAM response to
// challenge for apiKey. It is false for malformed API keys.
func VerifyCramReply(apiKey, challenge, reply string) bool {
	if len(apiKey) != API_KEY_LENGTH {
		return false
	}
	expected := generateCramReply(apiKey, challenge)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(reply)) == 1
}
