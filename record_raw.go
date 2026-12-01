// Copyright (c) 2026 Neomantra Corp
//
// Helpers for working with raw (wire-format) DBN v3 records:
// index timestamps, timestamp shifting, version upgrade and encoding.

package dbn

import (
	"encoding/binary"
	"fmt"
)

// Absolute byte offsets, including the record header, of v3-layout timestamp fields.
const (
	recordTsEventOffset         = 8
	recordTsRecvOffsetDefault   = 16 // Imbalance, Status, Stat, InstrumentDef
	recordTsRecvOffsetMarket    = 32 // Mbp0, Mbp1, Mbp10, Cmbp1, Bbo*, Cbbo*, Tcbbo
	recordTsRecvOffsetMbo       = 40
	recordStatTsRefOffset       = 24
	recordImbalanceAuctionOff   = 32
	recordSymbolMappingStartOff = 160
	recordSymbolMappingEndOff   = 168
)

// recordTsRecvOffset returns the absolute offset of `ts_recv` for the rtype,
// or -1 if the record has none.
func recordTsRecvOffset(rtype RType) int {
	switch rtype {
	case RType_Mbp0, RType_Mbp1, RType_Mbp10, RType_Cmbp1,
		RType_Bbo1S, RType_Bbo1M, RType_Cbbo1S, RType_Cbbo1M, RType_Tcbbo:
		return recordTsRecvOffsetMarket
	case RType_Mbo:
		return recordTsRecvOffsetMbo
	case RType_Imbalance, RType_Status, RType_Statistics, RType_InstrumentDef:
		return recordTsRecvOffsetDefault
	default: // OHLCV, SymbolMapping, System, Error, unknown
		return -1
	}
}

// declaredRecord cuts raw, which holds at least a record header, to the length
// that header declares, when raw is longer. A caller may pass a scratch buffer
// that extends past the record; those bytes are not part of it.
func declaredRecord(raw []byte) []byte {
	if n := 4 * int(raw[0]); n >= RHeader_Size && n < len(raw) {
		return raw[:n]
	}
	return raw
}

// RecordIndexTs returns the timestamp a raw v3-layout record is ordered by:
// `ts_recv` for rtypes that have one, otherwise the header `ts_event`.
// It returns 0 if the record is too short to hold a header.
func RecordIndexTs(raw []byte) uint64 {
	if len(raw) < RHeader_Size {
		return 0
	}
	raw = declaredRecord(raw)
	if off := recordTsRecvOffset(RType(raw[1])); off >= 0 && len(raw) >= off+8 {
		return binary.LittleEndian.Uint64(raw[off : off+8])
	}
	return binary.LittleEndian.Uint64(raw[recordTsEventOffset : recordTsEventOffset+8])
}

// shiftTsField shifts the uint64 at `off` by `offsetNs`, ignoring 0 and UNDEF_TIMESTAMP.
func shiftTsField(raw []byte, off int, offsetNs int64) {
	if off < 0 || len(raw) < off+8 {
		return
	}
	v := binary.LittleEndian.Uint64(raw[off : off+8])
	if v == 0 || v == UNDEF_TIMESTAMP {
		return
	}
	binary.LittleEndian.PutUint64(raw[off:off+8], v+uint64(offsetNs))
}

// ShiftRecordTimestamps shifts, in place, the timestamps of a raw v3-layout record by `offsetNs`:
// header `ts_event`, `ts_recv`, Stat `ts_ref`, Imbalance `auction_time`, and
// SymbolMapping `start_ts`/`end_ts`.  Fields equal to 0 or UNDEF_TIMESTAMP are left untouched.
// Other time-like fields (e.g. `ts_in_delta`, definition `expiration`/`activation`) are never shifted.
// Shifting uses unsigned wraparound arithmetic: an offset that moves a timestamp below 0 or past
// math.MaxUint64 wraps silently, so callers should keep offsets within the data's plausible range.
func ShiftRecordTimestamps(raw []byte, offsetNs int64) {
	if len(raw) < RHeader_Size {
		return
	}
	raw = declaredRecord(raw)
	rtype := RType(raw[1])
	shiftTsField(raw, recordTsEventOffset, offsetNs)
	shiftTsField(raw, recordTsRecvOffset(rtype), offsetNs)
	switch rtype {
	case RType_Statistics:
		shiftTsField(raw, recordStatTsRefOffset, offsetNs)
	case RType_Imbalance:
		shiftTsField(raw, recordImbalanceAuctionOff, offsetNs)
	case RType_SymbolMapping:
		shiftTsField(raw, recordSymbolMappingStartOff, offsetNs)
		shiftTsField(raw, recordSymbolMappingEndOff, offsetNs)
	}
}

// UpgradeRecordToV3 appends `raw`, upgraded from `version` (1, 2, or 3; 0 defaults to 3)
// to DBN v3 layout, to `dst` and returns the result.
// Only Stat, InstrumentDef, SymbolMapping, Error and System records are re-encoded
// (upgrading older versions); all others are copied as raw bytes.
func UpgradeRecordToV3(dst []byte, raw []byte, version uint8) ([]byte, error) {
	return upgradeRecordToV3(dst, raw, version, false)
}

func upgradeRecordToV3(dst []byte, raw []byte, version uint8, tsOut bool) ([]byte, error) {
	if len(raw) <= RHeader_Size {
		return dst, ErrNoRecord
	}
	recordLen := 4 * int(raw[0])
	minLen := RHeader_Size
	if tsOut {
		minLen += 8
	}
	if recordLen < minLen || len(raw) < recordLen {
		return dst, ErrMalformedRecord
	}
	if tsOut {
		recordLen -= 8
	}
	// The check above was of the bytes passed in, which may run past the
	// record. A record that is only a header holds nothing either.
	if recordLen <= RHeader_Size {
		return dst, ErrNoRecord
	}
	if version == 0 {
		version = HeaderVersion3
	}
	cstrLen := uint16(MetadataV2_SymbolCstrLen)
	if version == HeaderVersion1 {
		cstrLen = MetadataV1_SymbolCstrLen
	}
	meta := Metadata{
		VersionNum:    version,
		SymbolCstrLen: cstrLen,
	}

	switch rtype := RType(raw[1]); rtype {
	case RType_Statistics:
		msg, err := DecodeStatMsg(&meta, raw[:recordLen])
		if err != nil {
			return dst, err
		}
		msg.Header.Length = StatMsgV3_Size / 4
		return AppendRecord(dst, msg)
	case RType_InstrumentDef:
		msg, err := DecodeInstrumentDefMsg(&meta, raw, recordLen)
		if err != nil {
			return dst, err
		}
		msg.Header.Length = InstrumentDefMsgV3_Size / 4
		return AppendRecord(dst, msg)
	case RType_SymbolMapping:
		var msg SymbolMappingMsg
		if err := SymbolMappingMsgFillRaw(&msg, raw[:recordLen], meta.SymbolCstrLen); err != nil {
			return dst, err
		}
		msg.Header.Length = SymbolMappingMsgV2_Size / 4
		return AppendRecord(dst, &msg)
	case RType_Error:
		msg, err := DecodeErrorMsg(&meta, raw[:recordLen])
		if err != nil {
			return dst, err
		}
		msg.Header.Length = ErrorMsgV2_Size / 4
		return AppendRecord(dst, msg)
	case RType_System:
		msg, err := DecodeSystemMsg(&meta, raw[:recordLen])
		if err != nil {
			return dst, err
		}
		msg.Header.Length = SystemMsg_Size / 4
		return AppendRecord(dst, msg)
	default:
		start := len(dst)
		dst = append(dst, raw[:recordLen]...)
		dst[start] = byte(recordLen / 4)
		return dst, nil
	}
}

// LastRecordV3 appends the scanner's current record, in DBN v3 layout (with any
// trailing ts_out stripped when the stream metadata has TsOut != 0), to `dst`
// and returns the result.
// Only Stat, InstrumentDef, SymbolMapping, Error and System records are re-encoded
// (upgrading older versions); all others are copied as raw bytes.
func (s *DbnScanner) LastRecordV3(dst []byte) ([]byte, error) {
	if s.lastSize <= RHeader_Size {
		return dst, ErrNoRecord
	}
	var version uint8
	var tsOut bool
	if s.metadata != nil {
		version = s.metadata.VersionNum
		tsOut = s.metadata.TsOut != 0
	}
	return upgradeRecordToV3(dst, s.lastRecord[:s.lastSize], version, tsOut)
}

// AppendRecord appends the DBN wire encoding of `r` to `dst`.
// Supported are StatMsgV3, InstrumentDefMsgV3, ErrorMsgV2, SystemMsg (by value or pointer)
// and SymbolMappingMsgV2 (by value or pointer).
func AppendRecord(dst []byte, r any) ([]byte, error) {
	switch v := r.(type) {
	case *SymbolMappingMsgV2:
		return v.AppendRaw(dst), nil
	case SymbolMappingMsgV2:
		return v.AppendRaw(dst), nil
	case StatMsgV3, *StatMsgV3, InstrumentDefMsgV3, *InstrumentDefMsgV3,
		ErrorMsgV2, *ErrorMsgV2, SystemMsg, *SystemMsg:
		out, err := binary.Append(dst, binary.LittleEndian, v)
		if err != nil {
			return dst, fmt.Errorf("encoding %T: %w", r, err)
		}
		return out, nil
	default:
		return dst, fmt.Errorf("cannot encode record of type %T", r)
	}
}

// AppendRaw appends the 176-byte DBN v2/v3 wire encoding of the symbol mapping to `dst`.
// Symbols longer than the 70 bytes that fit with a null terminator are truncated.
func (r *SymbolMappingMsgV2) AppendRaw(dst []byte) []byte {
	start := len(dst)
	dst = append(dst, make([]byte, SymbolMappingMsgV2_Size)...)
	b := dst[start:]

	b[0] = r.Header.Length
	b[1] = byte(r.Header.RType)
	binary.LittleEndian.PutUint16(b[2:4], r.Header.PublisherID)
	binary.LittleEndian.PutUint32(b[4:8], r.Header.InstrumentID)
	binary.LittleEndian.PutUint64(b[8:16], r.Header.TsEvent)

	const inOff = RHeader_Size                             // 16: stype_in
	const outOff = inOff + 1 + MetadataV2_SymbolCstrLen    // 88: stype_out
	const startOff = outOff + 1 + MetadataV2_SymbolCstrLen // 160
	b[inOff] = byte(r.StypeIn)
	copy(b[inOff+1:outOff-1], r.StypeInSymbol) // leave the final byte as null terminator
	b[outOff] = byte(r.StypeOut)
	copy(b[outOff+1:startOff-1], r.StypeOutSymbol)
	binary.LittleEndian.PutUint64(b[startOff:startOff+8], r.StartTs)
	binary.LittleEndian.PutUint64(b[startOff+8:startOff+16], r.EndTs)
	return dst
}
