// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// v1Definition is an instrument definition record in the DBN version 1 layout,
// with a different value in every field and in every reserved gap. The offsets
// are those of InstrumentDefMsgV1 in databento/dbn v0.76.0
// (rust/dbn/src/compat.rs), written out here so that the test does not share
// them with the decoder.
func v1Definition() []byte {
	rec := make([]byte, 360)
	le := binary.LittleEndian
	rec[0], rec[1] = 360/4, 0x13 // length in 4-byte units; rtype of a definition
	le.PutUint16(rec[2:], 95)    // publisher_id
	le.PutUint32(rec[4:], 7290)  // instrument_id
	le.PutUint64(rec[8:], 1001)  // ts_event
	// ts_recv ... price_ratio; the ninth, at 80, is trading_reference_price.
	for i, at := range []int{16, 24, 32, 40, 48, 56, 64, 72, 80, 88, 96, 104} {
		le.PutUint64(rec[at:], uint64(2000+i))
	}
	// inst_attrib_value ... original_contract_size; 156 and 172 are reserved.
	for i, at := range []int{112, 116, 120, 124, 128, 132, 136, 140, 144, 148, 152, 156, 160, 164, 168, 172} {
		le.PutUint32(rec[at:], uint32(3000+i))
	}
	// trading_reference_date, appl_id, maturity_year, decay_start_date, channel_id.
	for i, at := range []int{176, 178, 180, 182, 184} {
		le.PutUint16(rec[at:], uint16(4000+i))
	}
	copy(rec[186:], "USD")                   // currency
	copy(rec[190:], "EUR")                   // settl_currency
	copy(rec[194:], "SUB")                   // secsubtype
	copy(rec[200:], "NDAQ  261218C00090000") // raw_symbol
	copy(rec[222:], "GROUP")                 // group
	copy(rec[243:], "XNAS")                  // exchange
	copy(rec[248:], "NDAQ")                  // asset
	copy(rec[255:], "OCASPS")                // cfi
	copy(rec[262:], "OOF")                   // security_type
	copy(rec[269:], "SHARES")                // unit_of_measure
	copy(rec[300:], "NDAQ.U")                // underlying
	copy(rec[321:], "CAD")                   // strike_price_currency
	rec[325] = 'C'                           // instrument_class
	rec[326], rec[327] = 0xEE, 0xEE          // reserved
	le.PutUint64(rec[328:], 90_000_000_000)  // strike_price
	for i := 336; i < 342; i++ {
		rec[i] = 0xEE // reserved
	}
	// match_algorithm ... tick_rule; 343 is md_security_trading_status and 346 is settl_price_type.
	for i := 342; i <= 356; i++ {
		rec[i] = byte(i - 300)
	}
	rec[357], rec[358], rec[359] = 0xEE, 0xEE, 0xEE // padding
	return rec
}

// v1DefinitionAsV3 is what v1Definition holds, as a version 3 definition: every
// field version 3 kept, nothing in the fields it added for the legs of a
// strategy, and a header that gives the length of a version 3 record. The
// values written at trading_reference_price (2008), trading_reference_date
// (4000), md_security_trading_status (43) and settl_price_type (46), which
// version 3 dropped, and those in the reserved gaps, appear nowhere.
func v1DefinitionAsV3() dbn.InstrumentDefMsgV3 {
	want := dbn.InstrumentDefMsgV3{
		Header:                  dbn.RHeader{Length: 130, RType: dbn.RType_InstrumentDef, PublisherID: 95, InstrumentID: 7290, TsEvent: 1001},
		TsRecv:                  2000,
		MinPriceIncrement:       2001,
		DisplayFactor:           2002,
		Expiration:              2003,
		Activation:              2004,
		HighLimitPrice:          2005,
		LowLimitPrice:           2006,
		MaxPriceVariation:       2007,
		UnitOfMeasureQty:        2009,
		MinPriceIncrementAmount: 2010,
		PriceRatio:              2011,
		InstAttribValue:         3000,
		UnderlyingID:            3001,
		RawInstrumentID:         3002,
		MarketDepthImplied:      3003,
		MarketDepth:             3004,
		MarketSegmentID:         3005,
		MaxTradeVol:             3006,
		MinLotSize:              3007,
		MinLotSizeBlock:         3008,
		MinLotSizeRoundLot:      3009,
		MinTradeVol:             3010,
		ContractMultiplier:      3012,
		DecayQuantity:           3013,
		OriginalContractSize:    3014,
		ApplID:                  4001,
		MaturityYear:            4002,
		DecayStartDate:          4003,
		ChannelID:               4004,
		InstrumentClass:         'C',
		StrikePrice:             90_000_000_000,
		MatchAlgorithm:          42,
		MainFraction:            44,
		PriceDisplayFormat:      45,
		SubFraction:             47,
		UnderlyingProduct:       48,
		SecurityUpdateAction:    49,
		MaturityMonth:           50,
		MaturityDay:             51,
		MaturityWeek:            52,
		UserDefinedInstrument:   53,
		ContractMultiplierUnit:  54,
		FlowScheduleType:        55,
		TickRule:                56,
	}
	copy(want.Currency[:], "USD")
	copy(want.SettlCurrency[:], "EUR")
	copy(want.Secsubtype[:], "SUB")
	copy(want.RawSymbol[:], "NDAQ  261218C00090000")
	copy(want.Group[:], "GROUP")
	copy(want.Exchange[:], "XNAS")
	copy(want.Asset[:], "NDAQ")
	copy(want.Cfi[:], "OCASPS")
	copy(want.SecurityType[:], "OOF")
	copy(want.UnitOfMeasure[:], "SHARES")
	copy(want.Underlying[:], "NDAQ.U")
	copy(want.StrikePriceCurrency[:], "CAD")
	return want
}

// expectDefinition reports every field in which got differs from want.
func expectDefinition(t *testing.T, got, want dbn.InstrumentDefMsgV3) {
	t.Helper()
	g, w := reflect.ValueOf(got), reflect.ValueOf(want)
	for i := 0; i < g.NumField(); i++ {
		if !reflect.DeepEqual(g.Field(i).Interface(), w.Field(i).Interface()) {
			t.Errorf("%s is %v, want %v", g.Type().Field(i).Name, g.Field(i).Interface(), w.Field(i).Interface())
		}
	}
}

// v1Stream is a DBN version 1 stream holding the records given.
func v1Stream(t *testing.T, tsOut uint8, records ...[]byte) *dbn.DbnScanner {
	t.Helper()
	var stream bytes.Buffer
	meta := dbn.Metadata{
		VersionNum: dbn.HeaderVersion1, Dataset: "TEST.DATA", Schema: dbn.Schema_Definition,
		StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId, TsOut: tsOut,
	}
	if err := meta.Write(&stream); err != nil {
		t.Fatal(err)
	}
	for _, rec := range records {
		stream.Write(rec)
	}
	return dbn.NewDbnScanner(&stream)
}

func TestDecodeInstrumentDefMsgUpgradesVersion1(t *testing.T) {
	rec := v1Definition()
	got, err := dbn.DecodeInstrumentDefMsg(&dbn.Metadata{VersionNum: dbn.HeaderVersion1}, rec, len(rec))
	if err != nil {
		t.Fatal(err)
	}
	expectDefinition(t, *got, v1DefinitionAsV3())
}

func TestUpgradeRecordToV3UpgradesVersion1Definition(t *testing.T) {
	out, err := dbn.UpgradeRecordToV3([]byte{0xAA}, v1Definition(), dbn.HeaderVersion1)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1+520 || out[0] != 0xAA {
		t.Fatalf("appended %d bytes after the one given, want 520", len(out)-1)
	}
	var got dbn.InstrumentDefMsgV3
	if err := got.Fill_Raw(out[1:]); err != nil {
		t.Fatal(err)
	}
	expectDefinition(t, got, v1DefinitionAsV3())
}

func TestScannerUpgradesVersion1Definition(t *testing.T) {
	// With ts_out, each record is followed by the 8 bytes of its send time,
	// which its length counts and a version 3 record of LastRecordV3 leaves out.
	withTsOut := append(v1Definition(), 1, 2, 3, 4, 5, 6, 7, 8)
	withTsOut[0] = (360 + 8) / 4

	for name, scanner := range map[string]*dbn.DbnScanner{
		"plain":       v1Stream(t, 0, v1Definition()),
		"with ts_out": v1Stream(t, 1, withTsOut),
	} {
		t.Run(name, func(t *testing.T) {
			if !scanner.Next() {
				t.Fatalf("no record: %v", scanner.Error())
			}

			decoded, err := scanner.DecodeInstrumentDefMsg()
			if err != nil {
				t.Fatalf("DecodeInstrumentDefMsg: %v", err)
			}
			expectDefinition(t, *decoded, v1DefinitionAsV3())

			visitor := &capturingVisitor{}
			if err := scanner.Visit(visitor); err != nil {
				t.Fatalf("Visit: %v", err)
			}
			if len(visitor.Defs) != 1 {
				t.Fatalf("Visit gave %d definitions, want 1", len(visitor.Defs))
			}
			expectDefinition(t, visitor.Defs[0], v1DefinitionAsV3())

			out, err := scanner.LastRecordV3(nil)
			if err != nil {
				t.Fatalf("LastRecordV3: %v", err)
			}
			if len(out) != 520 {
				t.Fatalf("LastRecordV3 gave %d bytes, want 520", len(out))
			}
			var got dbn.InstrumentDefMsgV3
			if err := got.Fill_Raw(out); err != nil {
				t.Fatal(err)
			}
			expectDefinition(t, got, v1DefinitionAsV3())
		})
	}
}

// The version 1 struct keeps the four fields version 3 dropped, for a caller
// that wants them.
func TestInstrumentDefMsgV1KeepsFieldsVersion3Dropped(t *testing.T) {
	scanner := v1Stream(t, 0, v1Definition())
	if !scanner.Next() {
		t.Fatalf("no record: %v", scanner.Error())
	}
	def, err := dbn.DbnScannerDecode[dbn.InstrumentDefMsgV1](scanner)
	if err != nil {
		t.Fatal(err)
	}
	if def.TradingReferencePrice != 2008 || def.TradingReferenceDate != 4000 ||
		def.MdSecurityTradingStatus != 43 || def.SettlPrice_type != 46 {
		t.Errorf("trading reference price %d, date %d, status %d, settlement price type %d; want 2008, 4000, 43, 46",
			def.TradingReferencePrice, def.TradingReferenceDate, def.MdSecurityTradingStatus, def.SettlPrice_type)
	}
	if def.RawInstrumentID != 3002 || dbn.TrimNullBytes(def.RawSymbol[:]) != "NDAQ  261218C00090000" {
		t.Errorf("raw instrument %d, symbol %q", def.RawInstrumentID, dbn.TrimNullBytes(def.RawSymbol[:]))
	}
}

// Databento's sample files hold the same two definitions in each DBN version.
// Read as version 3, the version 1 file must give what the version 2 file
// gives, and what the version 3 file holds apart from the leg prices, which a
// version 3 file marks undefined and an upgrade here leaves zero.
func TestVersion1DefinitionFileMatchesLaterVersions(t *testing.T) {
	read := func(name string) []dbn.InstrumentDefMsg {
		t.Helper()
		reader, closer, err := dbn.MakeCompressedReader("./tests/data/"+name, false)
		if err != nil {
			t.Fatal(err)
		}
		defer closer.Close()
		visitor := &capturingVisitor{}
		if err := visitAll(dbn.NewDbnScanner(reader), visitor); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return visitor.Defs
	}
	v1 := read("test_data.definition.v1.dbn.zst")
	v2 := read("test_data.definition.v2.dbn.zst")
	v3 := read("test_data.definition.v3.dbn.zst")
	if len(v1) != 2 || len(v2) != 2 || len(v3) != 2 {
		t.Fatalf("read %d, %d and %d definitions; want 2 of each", len(v1), len(v2), len(v3))
	}
	for i := range v1 {
		expectDefinition(t, v1[i], v2[i])

		native := v3[i]
		if native.LegPrice != dbn.UNDEF_PRICE || native.LegDelta != dbn.UNDEF_PRICE {
			t.Fatalf("the version 3 file's leg price and delta are %d and %d, not undefined", native.LegPrice, native.LegDelta)
		}
		native.LegPrice, native.LegDelta, native.LegSide = 0, 0, 0
		expectDefinition(t, v1[i], native)
	}
}

func TestVersion1DefinitionThatIsNotOne(t *testing.T) {
	v1 := &dbn.Metadata{VersionNum: dbn.HeaderVersion1}
	rec := v1Definition()

	t.Run("fewer bytes than the layout", func(t *testing.T) {
		if _, err := dbn.DecodeInstrumentDefMsg(v1, rec[:200], 200); err == nil {
			t.Error("no error")
		}
	})
	t.Run("a size beyond the bytes given", func(t *testing.T) {
		if _, err := dbn.DecodeInstrumentDefMsg(v1, rec[:200], 360); err == nil {
			t.Error("no error")
		}
		if _, err := dbn.DecodeInstrumentDefMsg(v1, rec, -1); err == nil {
			t.Error("no error for a negative size")
		}
	})
	t.Run("a header that declares fewer bytes", func(t *testing.T) {
		short := append([]byte(nil), rec...)
		short[0] = 200 / 4
		if _, err := dbn.UpgradeRecordToV3(nil, short, dbn.HeaderVersion1); err == nil {
			t.Error("no error")
		}
	})
	t.Run("a header that declares more bytes than there are", func(t *testing.T) {
		if _, err := dbn.UpgradeRecordToV3(nil, rec[:200], dbn.HeaderVersion1); !errors.Is(err, dbn.ErrMalformedRecord) {
			t.Errorf("error is %v, want ErrMalformedRecord", err)
		}
	})
	t.Run("a trade", func(t *testing.T) {
		trade := make([]byte, 48)
		trade[0], trade[1] = 48/4, byte(dbn.RType_Mbp0)
		scanner := v1Stream(t, 0, trade)
		if !scanner.Next() {
			t.Fatalf("no record: %v", scanner.Error())
		}
		if _, err := scanner.DecodeInstrumentDefMsg(); err == nil {
			t.Error("no error")
		}
	})
	t.Run("a definition cut off by the end of the stream", func(t *testing.T) {
		scanner := v1Stream(t, 0, rec[:200])
		if scanner.Next() {
			if _, err := scanner.DecodeInstrumentDefMsg(); err == nil {
				t.Error("no error")
			}
		}
	})
}

// A record that is only a header holds nothing to upgrade. Whether it is
// refused must not depend on what follows it in the buffer it was passed in.
func TestUpgradeRecordToV3RefusesHeaderOnlyRecord(t *testing.T) {
	header := make([]byte, 16)
	header[0], header[1] = 16/4, byte(dbn.RType_Mbp0)

	for name, raw := range map[string][]byte{
		"alone":                  header,
		"with bytes after it":    append(bytes.Clone(header), 1, 2, 3, 4),
		"with a record after it": append(bytes.Clone(header), v1Definition()...),
	} {
		t.Run(name, func(t *testing.T) {
			out, err := dbn.UpgradeRecordToV3(nil, raw, dbn.HeaderVersion3)
			if !errors.Is(err, dbn.ErrNoRecord) {
				t.Errorf("error is %v, want ErrNoRecord", err)
			}
			if len(out) != 0 {
				t.Errorf("appended %d bytes", len(out))
			}
		})
	}

	// The same holds when all that follows the header is its ts_out.
	withTsOut := append(bytes.Clone(header), 1, 2, 3, 4, 5, 6, 7, 8)
	withTsOut[0] = 24 / 4
	scanner := v1Stream(t, 1, withTsOut)
	if !scanner.Next() {
		t.Fatalf("no record: %v", scanner.Error())
	}
	if out, err := scanner.LastRecordV3(nil); !errors.Is(err, dbn.ErrNoRecord) || len(out) != 0 {
		t.Errorf("LastRecordV3 of a header and its ts_out gave %d bytes and error %v, want ErrNoRecord", len(out), err)
	}
}
