// Copyright (c) 2026 Neomantra Corp

package file

import (
	"fmt"
	"strings"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/apache/arrow-go/v18/parquet"
	pqschema "github.com/apache/arrow-go/v18/parquet/schema"
)

// upstreamColumns is what Databento's DBN library, version 0.77, writes to
// Parquet for each record type: the columns in order, each with the kind of
// its values. It is taken from the record structs in upstream's
// rust/dbn/src/record.rs and compat.rs, in the field order its ArrowSerialize
// derive gives them (which is also the order of its CSV columns).
var upstreamColumns = map[string]string{
	"TradeMsg": "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 action:char side:char depth:u8 price:px size:u32 flags:u8 ts_in_delta:i32 sequence:u32",
	"Mbp1Msg":  "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 action:char side:char depth:u8 price:px size:u32 flags:u8 ts_in_delta:i32 sequence:u32 bid_px_00:px ask_px_00:px bid_sz_00:u32 ask_sz_00:u32 bid_ct_00:u32 ask_ct_00:u32",
	"Mbp10Msg": "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 action:char side:char depth:u8 price:px size:u32 flags:u8 ts_in_delta:i32 sequence:u32" +
		" bid_px_00:px ask_px_00:px bid_sz_00:u32 ask_sz_00:u32 bid_ct_00:u32 ask_ct_00:u32 bid_px_01:px ask_px_01:px bid_sz_01:u32 ask_sz_01:u32 bid_ct_01:u32 ask_ct_01:u32" +
		" bid_px_02:px ask_px_02:px bid_sz_02:u32 ask_sz_02:u32 bid_ct_02:u32 ask_ct_02:u32 bid_px_03:px ask_px_03:px bid_sz_03:u32 ask_sz_03:u32 bid_ct_03:u32 ask_ct_03:u32" +
		" bid_px_04:px ask_px_04:px bid_sz_04:u32 ask_sz_04:u32 bid_ct_04:u32 ask_ct_04:u32 bid_px_05:px ask_px_05:px bid_sz_05:u32 ask_sz_05:u32 bid_ct_05:u32 ask_ct_05:u32" +
		" bid_px_06:px ask_px_06:px bid_sz_06:u32 ask_sz_06:u32 bid_ct_06:u32 ask_ct_06:u32 bid_px_07:px ask_px_07:px bid_sz_07:u32 ask_sz_07:u32 bid_ct_07:u32 ask_ct_07:u32" +
		" bid_px_08:px ask_px_08:px bid_sz_08:u32 ask_sz_08:u32 bid_ct_08:u32 ask_ct_08:u32 bid_px_09:px ask_px_09:px bid_sz_09:u32 ask_sz_09:u32 bid_ct_09:u32 ask_ct_09:u32",
	"BboMsg":             "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 side:char price:px size:u32 flags:u8 sequence:u32 bid_px_00:px ask_px_00:px bid_sz_00:u32 ask_sz_00:u32 bid_ct_00:u32 ask_ct_00:u32",
	"Cmbp1Msg":           "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 action:char side:char price:px size:u32 flags:u8 ts_in_delta:i32 bid_px_00:px ask_px_00:px bid_sz_00:u32 ask_sz_00:u32 bid_pb_00:u16 ask_pb_00:u16",
	"OhlcvMsg":           "ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 open:px high:px low:px close:px volume:u64",
	"StatusMsg":          "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 action:u16 reason:u16 trading_event:u16 is_trading:char is_quoting:char is_short_sell_restricted:char",
	"ImbalanceMsg":       "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 ref_price:px auction_time:ts cont_book_clr_price:px auct_interest_clr_price:px ssr_filling_price:px ind_match_price:px upper_collar:px lower_collar:px paired_qty:u32 total_imbalance_qty:u32 market_imbalance_qty:u32 unpaired_qty:u32 auction_type:char side:char auction_status:u8 freeze_status:u8 num_extensions:u8 unpaired_side:char significant_imbalance:char",
	"StatMsg":            "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 ts_ref:ts price:px quantity:i64 sequence:u32 ts_in_delta:i32 stat_type:u16 channel_id:u16 update_action:u8 stat_flags:u8",
	"StatMsgV1":          "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 ts_ref:ts price:px quantity:i32 sequence:u32 ts_in_delta:i32 stat_type:u16 channel_id:u16 update_action:u8 stat_flags:u8",
	"MboMsg":             "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 action:char side:char price:px size:u32 channel_id:u8 order_id:u64 flags:u8 ts_in_delta:i32 sequence:u32",
	"CbboMsg":            "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 side:char price:px size:u32 flags:u8 bid_px_00:px ask_px_00:px bid_sz_00:u32 ask_sz_00:u32 bid_pb_00:u16 ask_pb_00:u16",
	"InstrumentDefMsg":   "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 raw_symbol:str security_update_action:char instrument_class:char min_price_increment:px display_factor:px expiration:ts activation:ts high_limit_price:px low_limit_price:px max_price_variation:px unit_of_measure_qty:px min_price_increment_amount:px price_ratio:px inst_attrib_value:i32 underlying_id:u32 raw_instrument_id:u64 market_depth_implied:i32 market_depth:i32 market_segment_id:u32 max_trade_vol:u32 min_lot_size:i32 min_lot_size_block:i32 min_lot_size_round_lot:i32 min_trade_vol:u32 contract_multiplier:i32 decay_quantity:i32 original_contract_size:i32 appl_id:i16 maturity_year:u16 decay_start_date:u16 channel_id:u16 currency:str settl_currency:str secsubtype:str group:str exchange:str asset:str cfi:str security_type:str unit_of_measure:str underlying:str strike_price_currency:str strike_price:px match_algorithm:char main_fraction:u8 price_display_format:u8 sub_fraction:u8 underlying_product:u8 maturity_month:u8 maturity_day:u8 maturity_week:u8 user_defined_instrument:char contract_multiplier_unit:i8 flow_schedule_type:i8 tick_rule:u8 leg_count:u16 leg_index:u16 leg_instrument_id:u32 leg_raw_symbol:str leg_instrument_class:char leg_side:char leg_price:px leg_delta:px leg_ratio_price_numerator:i32 leg_ratio_price_denominator:i32 leg_ratio_qty_numerator:i32 leg_ratio_qty_denominator:i32 leg_underlying_id:u32",
	"InstrumentDefMsgV1": "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 raw_symbol:str security_update_action:char instrument_class:char min_price_increment:px display_factor:px expiration:ts activation:ts high_limit_price:px low_limit_price:px max_price_variation:px trading_reference_price:px unit_of_measure_qty:px min_price_increment_amount:px price_ratio:px inst_attrib_value:i32 underlying_id:u32 raw_instrument_id:u32 market_depth_implied:i32 market_depth:i32 market_segment_id:u32 max_trade_vol:u32 min_lot_size:i32 min_lot_size_block:i32 min_lot_size_round_lot:i32 min_trade_vol:u32 contract_multiplier:i32 decay_quantity:i32 original_contract_size:i32 trading_reference_date:u16 appl_id:i16 maturity_year:u16 decay_start_date:u16 channel_id:u16 currency:str settl_currency:str secsubtype:str group:str exchange:str asset:str cfi:str security_type:str unit_of_measure:str underlying:str strike_price_currency:str strike_price:px match_algorithm:char md_security_trading_status:u8 main_fraction:u8 price_display_format:u8 settl_price_type:u8 sub_fraction:u8 underlying_product:u8 maturity_month:u8 maturity_day:u8 maturity_week:u8 user_defined_instrument:char contract_multiplier_unit:i8 flow_schedule_type:i8 tick_rule:u8",
	"InstrumentDefMsgV2": "ts_recv:ts ts_event:ts rtype:u8 publisher_id:u16 instrument_id:u32 raw_symbol:str security_update_action:char instrument_class:char min_price_increment:px display_factor:px expiration:ts activation:ts high_limit_price:px low_limit_price:px max_price_variation:px trading_reference_price:px unit_of_measure_qty:px min_price_increment_amount:px price_ratio:px inst_attrib_value:i32 underlying_id:u32 raw_instrument_id:u32 market_depth_implied:i32 market_depth:i32 market_segment_id:u32 max_trade_vol:u32 min_lot_size:i32 min_lot_size_block:i32 min_lot_size_round_lot:i32 min_trade_vol:u32 contract_multiplier:i32 decay_quantity:i32 original_contract_size:i32 trading_reference_date:u16 appl_id:i16 maturity_year:u16 decay_start_date:u16 channel_id:u16 currency:str settl_currency:str secsubtype:str group:str exchange:str asset:str cfi:str security_type:str unit_of_measure:str underlying:str strike_price_currency:str strike_price:px match_algorithm:char md_security_trading_status:u8 main_fraction:u8 price_display_format:u8 settl_price_type:u8 sub_fraction:u8 underlying_product:u8 maturity_month:u8 maturity_day:u8 maturity_week:u8 user_defined_instrument:char contract_multiplier_unit:i8 flow_schedule_type:i8 tick_rule:u8",
}

// upstreamRecord is the record type upstream writes for a schema in a DBN
// version, as its schema_dispatch macro has it.
func upstreamRecord(schema dbn.Schema, version uint8) string {
	switch schema {
	case dbn.Schema_Trades:
		return "TradeMsg"
	case dbn.Schema_Mbp1, dbn.Schema_Tbbo:
		return "Mbp1Msg"
	case dbn.Schema_Mbp10:
		return "Mbp10Msg"
	case dbn.Schema_Bbo1S, dbn.Schema_Bbo1M:
		return "BboMsg"
	case dbn.Schema_Cmbp1, dbn.Schema_Tcbbo:
		return "Cmbp1Msg"
	case dbn.Schema_Cbbo1S, dbn.Schema_Cbbo1M:
		return "CbboMsg"
	case dbn.Schema_Mbo:
		return "MboMsg"
	case dbn.Schema_Ohlcv1S, dbn.Schema_Ohlcv1M, dbn.Schema_Ohlcv1H, dbn.Schema_Ohlcv1D, dbn.Schema_OhlcvEod:
		return "OhlcvMsg"
	case dbn.Schema_Definition:
		switch version {
		case dbn.HeaderVersion1:
			return "InstrumentDefMsgV1"
		case dbn.HeaderVersion2:
			return "InstrumentDefMsgV2"
		}
		return "InstrumentDefMsg"
	case dbn.Schema_Status:
		return "StatusMsg"
	case dbn.Schema_Imbalance:
		return "ImbalanceMsg"
	case dbn.Schema_Statistics:
		if version < dbn.HeaderVersion3 {
			return "StatMsgV1"
		}
		return "StatMsg"
	}
	return ""
}

// parquetSchemas is every DBN schema: upstream writes Parquet for them all.
var parquetSchemas = []dbn.Schema{
	dbn.Schema_Mbo, dbn.Schema_Mbp1, dbn.Schema_Mbp10, dbn.Schema_Tbbo, dbn.Schema_Trades,
	dbn.Schema_Ohlcv1S, dbn.Schema_Ohlcv1M, dbn.Schema_Ohlcv1H, dbn.Schema_Ohlcv1D, dbn.Schema_OhlcvEod,
	dbn.Schema_Definition, dbn.Schema_Statistics, dbn.Schema_Status, dbn.Schema_Imbalance,
	dbn.Schema_Cmbp1, dbn.Schema_Cbbo1S, dbn.Schema_Cbbo1M, dbn.Schema_Tcbbo,
	dbn.Schema_Bbo1S, dbn.Schema_Bbo1M,
}

// Every schema the library knows has a converter, so that a schema added to
// the library is not left out of this list.
func TestParquetSchemasAreAllOfThem(t *testing.T) {
	listed := map[dbn.Schema]bool{}
	for _, schema := range parquetSchemas {
		listed[schema] = true
	}
	for schema := dbn.Schema(0); schema < 64; schema++ {
		if _, err := dbn.SchemaFromString(schema.String()); err != nil || schema.String() == "mixed" {
			continue // not a schema
		}
		if !listed[schema] {
			t.Errorf("schema %s is not in parquetSchemas", schema)
		}
	}
}

func describeFields(fields []field) string {
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = f.name + ":" + f.kind.String()
	}
	return strings.Join(parts, " ")
}

// The columns of every schema, in every DBN version, are upstream's.
func TestParquetColumnsAreUpstreams(t *testing.T) {
	for _, schema := range parquetSchemas {
		for version := uint8(dbn.HeaderVersion1); version <= dbn.HeaderVersion3; version++ {
			t.Run(fmt.Sprintf("%s/v%d", schema, version), func(t *testing.T) {
				src := rowSourceFor(schema, version)
				if src == nil {
					t.Fatalf("no converter")
				}
				record := upstreamRecord(schema, version)
				if src.record() != record {
					t.Errorf("record: got %s, want %s", src.record(), record)
				}
				if got, want := describeFields(src.fields()), upstreamColumns[record]; got != want {
					t.Errorf("columns:\n got  %s\n want %s", got, want)
				}
			})
		}
	}
}

// After the record's own columns come ts_out, when the stream has it, and
// then the symbol.
func TestParquetFieldsEndWithTsOutAndSymbol(t *testing.T) {
	record := rowSourceFor(dbn.Schema_Trades, dbn.HeaderVersion3).fields()

	fields := parquetFields(record, false)
	if got, want := describeFields(fields), upstreamColumns["TradeMsg"]+" symbol:symbol"; got != want {
		t.Errorf("without ts_out:\n got  %s\n want %s", got, want)
	}
	fields = parquetFields(record, true)
	if got, want := describeFields(fields), upstreamColumns["TradeMsg"]+" ts_out:ts symbol:symbol"; got != want {
		t.Errorf("with ts_out:\n got  %s\n want %s", got, want)
	}
}

// Each kind of column has the Parquet type that upstream's Arrow type has
// when arrow-rs writes it: unsigned and narrow integers are annotated, a
// timestamp is in UTC nanoseconds, and only timestamps, prices and the symbol
// can be null.
func TestParquetTypeOfEachKind(t *testing.T) {
	utcNanos := pqschema.NewTimestampLogicalType(true, pqschema.TimeUnitNanos)
	tests := []struct {
		kind     colKind
		physical parquet.Type
		logical  pqschema.LogicalType
		nullable bool
	}{
		{kindU8, parquet.Types.Int32, pqschema.NewIntLogicalType(8, false), false},
		{kindU16, parquet.Types.Int32, pqschema.NewIntLogicalType(16, false), false},
		{kindU32, parquet.Types.Int32, pqschema.NewIntLogicalType(32, false), false},
		{kindU64, parquet.Types.Int64, pqschema.NewIntLogicalType(64, false), false},
		{kindI8, parquet.Types.Int32, pqschema.NewIntLogicalType(8, true), false},
		{kindI16, parquet.Types.Int32, pqschema.NewIntLogicalType(16, true), false},
		{kindI32, parquet.Types.Int32, pqschema.NoLogicalType{}, false},
		{kindI64, parquet.Types.Int64, pqschema.NoLogicalType{}, false},
		{kindTs, parquet.Types.Int64, utcNanos, true},
		{kindPx, parquet.Types.Double, pqschema.NoLogicalType{}, true},
		{kindChar, parquet.Types.ByteArray, pqschema.StringLogicalType{}, false},
		{kindStr, parquet.Types.ByteArray, pqschema.StringLogicalType{}, false},
		{kindSymbol, parquet.Types.ByteArray, pqschema.StringLogicalType{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.kind.String(), func(t *testing.T) {
			node := parquetGroupNode([]field{{"x", tt.kind}}).Field(0).(*pqschema.PrimitiveNode)
			if got := node.PhysicalType(); got != tt.physical {
				t.Errorf("physical type: got %s, want %s", got, tt.physical)
			}
			if got := node.LogicalType(); !got.Equals(tt.logical) {
				t.Errorf("logical type: got %s, want %s", got, tt.logical)
			}
			if got := node.RepetitionType() == parquet.Repetitions.Optional; got != tt.nullable {
				t.Errorf("nullable: got %v, want %v", got, tt.nullable)
			}
		})
	}
}

// The schema a caller is given for a DBN schema is that of version 3 with a
// symbol, which is what the files of a cache hold.
func TestParquetGroupNodeForDbnSchema(t *testing.T) {
	node := ParquetGroupNodeForDbnSchema(dbn.Schema_Statistics)
	if node == nil {
		t.Fatal("no schema for statistics")
	}
	names := make([]string, node.NumFields())
	for i := range names {
		names[i] = node.Field(i).Name()
	}
	want := strings.Fields(strings.NewReplacer(":ts", "", ":px", "", ":u8", "", ":u16", "", ":u32", "", ":i32", "", ":i64", "").Replace(upstreamColumns["StatMsg"]))
	want = append(want, "symbol")
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("columns:\n got  %v\n want %v", names, want)
	}
	if q := node.Field(node.FieldIndexByName("quantity")).(*pqschema.PrimitiveNode); q.PhysicalType() != parquet.Types.Int64 {
		t.Errorf("quantity: got %s, want INT64", q.PhysicalType())
	}
	if ParquetGroupNodeForDbnSchema(dbn.Schema_Mixed) != nil {
		t.Error("a schema for mixed records")
	}
}
