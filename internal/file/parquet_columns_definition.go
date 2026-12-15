// Copyright (c) 2026 Neomantra Corp

package file

import (
	"bytes"

	"github.com/NimbleMarkets/dbn-go"
)

// Instrument definitions changed in each DBN version. Versions 1 and 2 have
// the same fields, with a longer symbol in version 2. Version 3 dropped four
// of them (the trading reference price and date, the trading status and the
// settlement price type), widened the raw instrument ID, and added the legs
// of a multi-leg instrument. A file keeps the columns of its version, unless
// it is written upgraded.

// definitionTable is definitions in DBN version 3. It also reads those of
// older versions, upgraded.
var definitionTable = &recordTable[dbn.InstrumentDefMsgV3]{
	name:    "InstrumentDefMsg",
	header:  func(r *dbn.InstrumentDefMsgV3) *dbn.RHeader { return &r.Header },
	indexTs: func(r *dbn.InstrumentDefMsgV3) uint64 { return r.TsRecv },
	decode: func(scanner *dbn.DbnScanner) (*dbn.InstrumentDefMsgV3, error) {
		return scanner.DecodeInstrumentDefMsg()
	},
	columns: definitionColumns(),
}

// definitionV2Table is definitions in DBN version 2.
var definitionV2Table = &recordTable[dbn.InstrumentDefMsgV2]{
	name:    "InstrumentDefMsgV2",
	header:  func(r *dbn.InstrumentDefMsgV2) *dbn.RHeader { return &r.Header },
	indexTs: func(r *dbn.InstrumentDefMsgV2) uint64 { return r.TsRecv },
	decode:  dbn.DbnScannerDecode[dbn.InstrumentDefMsgV2],
	columns: definitionV2Columns(),
}

// definitionV1Table is definitions in DBN version 1, which have the columns
// of version 2. A record is read in its own layout and its fields are moved
// to version 2's.
var definitionV1Table = &recordTable[dbn.InstrumentDefMsgV2]{
	name:    "InstrumentDefMsgV1",
	header:  definitionV2Table.header,
	indexTs: definitionV2Table.indexTs,
	decode: func(scanner *dbn.DbnScanner) (*dbn.InstrumentDefMsgV2, error) {
		v1, err := dbn.DbnScannerDecode[dbn.InstrumentDefMsgV1](scanner)
		if err != nil {
			return nil, err
		}
		return definitionV1AsV2(v1), nil
	},
	columns: definitionV2Table.columns,
}

// copyCString copies the zero-terminated string in src to dst, which is at
// least as long. A src with no terminator is not a string, and is left out so
// that a longer dst does not make it one.
func copyCString(dst, src []byte) {
	if bytes.IndexByte(src, 0) >= 0 {
		copy(dst, src)
	}
}

func definitionColumns() []column[dbn.InstrumentDefMsgV3] {
	type R = dbn.InstrumentDefMsgV3
	return joinColumns(
		[]column[R]{
			colTs("ts_recv", func(r *R) uint64 { return r.TsRecv }),
		},
		headerColumns(func(r *R) *dbn.RHeader { return &r.Header }),
		[]column[R]{
			colStr("raw_symbol", func(r *R) []byte { return r.RawSymbol[:] }),
			colChar("security_update_action", func(r *R) byte { return r.SecurityUpdateAction }),
			colChar("instrument_class", func(r *R) byte { return r.InstrumentClass }),
			colPx("min_price_increment", func(r *R) int64 { return r.MinPriceIncrement }),
			colPx("display_factor", func(r *R) int64 { return r.DisplayFactor }),
			colTs("expiration", func(r *R) uint64 { return r.Expiration }),
			colTs("activation", func(r *R) uint64 { return r.Activation }),
			colPx("high_limit_price", func(r *R) int64 { return r.HighLimitPrice }),
			colPx("low_limit_price", func(r *R) int64 { return r.LowLimitPrice }),
			colPx("max_price_variation", func(r *R) int64 { return r.MaxPriceVariation }),
			colPx("unit_of_measure_qty", func(r *R) int64 { return r.UnitOfMeasureQty }),
			colPx("min_price_increment_amount", func(r *R) int64 { return r.MinPriceIncrementAmount }),
			colPx("price_ratio", func(r *R) int64 { return r.PriceRatio }),
			colI32("inst_attrib_value", func(r *R) int32 { return r.InstAttribValue }),
			colU32("underlying_id", func(r *R) uint32 { return r.UnderlyingID }),
			colU64("raw_instrument_id", func(r *R) uint64 { return r.RawInstrumentID }),
			colI32("market_depth_implied", func(r *R) int32 { return r.MarketDepthImplied }),
			colI32("market_depth", func(r *R) int32 { return r.MarketDepth }),
			colU32("market_segment_id", func(r *R) uint32 { return r.MarketSegmentID }),
			colU32("max_trade_vol", func(r *R) uint32 { return r.MaxTradeVol }),
			colI32("min_lot_size", func(r *R) int32 { return r.MinLotSize }),
			colI32("min_lot_size_block", func(r *R) int32 { return r.MinLotSizeBlock }),
			colI32("min_lot_size_round_lot", func(r *R) int32 { return r.MinLotSizeRoundLot }),
			colU32("min_trade_vol", func(r *R) uint32 { return r.MinTradeVol }),
			colI32("contract_multiplier", func(r *R) int32 { return r.ContractMultiplier }),
			colI32("decay_quantity", func(r *R) int32 { return r.DecayQuantity }),
			colI32("original_contract_size", func(r *R) int32 { return r.OriginalContractSize }),
			colI16("appl_id", func(r *R) int16 { return r.ApplID }),
			colU16("maturity_year", func(r *R) uint16 { return r.MaturityYear }),
			colU16("decay_start_date", func(r *R) uint16 { return r.DecayStartDate }),
			colU16("channel_id", func(r *R) uint16 { return r.ChannelID }),
			colStr("currency", func(r *R) []byte { return r.Currency[:] }),
			colStr("settl_currency", func(r *R) []byte { return r.SettlCurrency[:] }),
			colStr("secsubtype", func(r *R) []byte { return r.Secsubtype[:] }),
			colStr("group", func(r *R) []byte { return r.Group[:] }),
			colStr("exchange", func(r *R) []byte { return r.Exchange[:] }),
			colStr("asset", func(r *R) []byte { return r.Asset[:] }),
			colStr("cfi", func(r *R) []byte { return r.Cfi[:] }),
			colStr("security_type", func(r *R) []byte { return r.SecurityType[:] }),
			colStr("unit_of_measure", func(r *R) []byte { return r.UnitOfMeasure[:] }),
			colStr("underlying", func(r *R) []byte { return r.Underlying[:] }),
			colStr("strike_price_currency", func(r *R) []byte { return r.StrikePriceCurrency[:] }),
			colPx("strike_price", func(r *R) int64 { return r.StrikePrice }),
			colChar("match_algorithm", func(r *R) byte { return r.MatchAlgorithm }),
			colU8("main_fraction", func(r *R) uint8 { return r.MainFraction }),
			colU8("price_display_format", func(r *R) uint8 { return r.PriceDisplayFormat }),
			colU8("sub_fraction", func(r *R) uint8 { return r.SubFraction }),
			colU8("underlying_product", func(r *R) uint8 { return r.UnderlyingProduct }),
			colU8("maturity_month", func(r *R) uint8 { return r.MaturityMonth }),
			colU8("maturity_day", func(r *R) uint8 { return r.MaturityDay }),
			colU8("maturity_week", func(r *R) uint8 { return r.MaturityWeek }),
			colChar("user_defined_instrument", func(r *R) byte { return byte(r.UserDefinedInstrument) }),
			colI8("contract_multiplier_unit", func(r *R) int8 { return r.ContractMultiplierUnit }),
			colI8("flow_schedule_type", func(r *R) int8 { return r.FlowScheduleType }),
			colU8("tick_rule", func(r *R) uint8 { return r.TickRule }),
			colU16("leg_count", func(r *R) uint16 { return r.LegCount }),
			colU16("leg_index", func(r *R) uint16 { return r.LegIndex }),
			colU32("leg_instrument_id", func(r *R) uint32 { return r.LegInstrumentID }),
			colStr("leg_raw_symbol", func(r *R) []byte { return r.LegRawSymbol[:] }),
			colChar("leg_instrument_class", func(r *R) byte { return r.LegInstrumentClass }),
			colChar("leg_side", func(r *R) byte { return r.LegSide }),
			colPx("leg_price", func(r *R) int64 { return r.LegPrice }),
			colPx("leg_delta", func(r *R) int64 { return r.LegDelta }),
			colI32("leg_ratio_price_numerator", func(r *R) int32 { return r.LegRatioPriceNumerator }),
			colI32("leg_ratio_price_denominator", func(r *R) int32 { return r.LegRatioPriceDenominator }),
			colI32("leg_ratio_qty_numerator", func(r *R) int32 { return r.LegRatioQtyNumerator }),
			colI32("leg_ratio_qty_denominator", func(r *R) int32 { return r.LegRatioQtyDenominator }),
			colU32("leg_underlying_id", func(r *R) uint32 { return r.LegUnderlyingID }),
		},
	)
}

func definitionV2Columns() []column[dbn.InstrumentDefMsgV2] {
	type R = dbn.InstrumentDefMsgV2
	return joinColumns(
		[]column[R]{
			colTs("ts_recv", func(r *R) uint64 { return r.TsRecv }),
		},
		headerColumns(func(r *R) *dbn.RHeader { return &r.Header }),
		[]column[R]{
			colStr("raw_symbol", func(r *R) []byte { return r.RawSymbol[:] }),
			colChar("security_update_action", func(r *R) byte { return r.SecurityUpdateAction }),
			colChar("instrument_class", func(r *R) byte { return r.InstrumentClass }),
			colPx("min_price_increment", func(r *R) int64 { return r.MinPriceIncrement }),
			colPx("display_factor", func(r *R) int64 { return r.DisplayFactor }),
			colTs("expiration", func(r *R) uint64 { return r.Expiration }),
			colTs("activation", func(r *R) uint64 { return r.Activation }),
			colPx("high_limit_price", func(r *R) int64 { return r.HighLimitPrice }),
			colPx("low_limit_price", func(r *R) int64 { return r.LowLimitPrice }),
			colPx("max_price_variation", func(r *R) int64 { return r.MaxPriceVariation }),
			colPx("trading_reference_price", func(r *R) int64 { return r.TradingReferencePrice }),
			colPx("unit_of_measure_qty", func(r *R) int64 { return r.UnitOfMeasureQty }),
			colPx("min_price_increment_amount", func(r *R) int64 { return r.MinPriceIncrementAmount }),
			colPx("price_ratio", func(r *R) int64 { return r.PriceRatio }),
			colI32("inst_attrib_value", func(r *R) int32 { return r.InstAttribValue }),
			colU32("underlying_id", func(r *R) uint32 { return r.UnderlyingID }),
			colU32("raw_instrument_id", func(r *R) uint32 { return r.RawInstrumentID }),
			colI32("market_depth_implied", func(r *R) int32 { return r.MarketDepthImplied }),
			colI32("market_depth", func(r *R) int32 { return r.MarketDepth }),
			colU32("market_segment_id", func(r *R) uint32 { return r.MarketSegmentID }),
			colU32("max_trade_vol", func(r *R) uint32 { return r.MaxTradeVol }),
			colI32("min_lot_size", func(r *R) int32 { return r.MinLotSize }),
			colI32("min_lot_size_block", func(r *R) int32 { return r.MinLotSizeBlock }),
			colI32("min_lot_size_round_lot", func(r *R) int32 { return r.MinLotSizeRoundLot }),
			colU32("min_trade_vol", func(r *R) uint32 { return r.MinTradeVol }),
			colI32("contract_multiplier", func(r *R) int32 { return r.ContractMultiplier }),
			colI32("decay_quantity", func(r *R) int32 { return r.DecayQuantity }),
			colI32("original_contract_size", func(r *R) int32 { return r.OriginalContractSize }),
			colU16("trading_reference_date", func(r *R) uint16 { return r.TradingReferenceDate }),
			colI16("appl_id", func(r *R) int16 { return r.ApplID }),
			colU16("maturity_year", func(r *R) uint16 { return r.MaturityYear }),
			colU16("decay_start_date", func(r *R) uint16 { return r.DecayStartDate }),
			colU16("channel_id", func(r *R) uint16 { return r.ChannelID }),
			colStr("currency", func(r *R) []byte { return r.Currency[:] }),
			colStr("settl_currency", func(r *R) []byte { return r.SettlCurrency[:] }),
			colStr("secsubtype", func(r *R) []byte { return r.Secsubtype[:] }),
			colStr("group", func(r *R) []byte { return r.Group[:] }),
			colStr("exchange", func(r *R) []byte { return r.Exchange[:] }),
			colStr("asset", func(r *R) []byte { return r.Asset[:] }),
			colStr("cfi", func(r *R) []byte { return r.Cfi[:] }),
			colStr("security_type", func(r *R) []byte { return r.SecurityType[:] }),
			colStr("unit_of_measure", func(r *R) []byte { return r.UnitOfMeasure[:] }),
			colStr("underlying", func(r *R) []byte { return r.Underlying[:] }),
			colStr("strike_price_currency", func(r *R) []byte { return r.StrikePriceCurrency[:] }),
			colPx("strike_price", func(r *R) int64 { return r.StrikePrice }),
			colChar("match_algorithm", func(r *R) byte { return r.MatchAlgorithm }),
			colU8("md_security_trading_status", func(r *R) uint8 { return r.MdSecurityTradingStatus }),
			colU8("main_fraction", func(r *R) uint8 { return r.MainFraction }),
			colU8("price_display_format", func(r *R) uint8 { return r.PriceDisplayFormat }),
			colU8("settl_price_type", func(r *R) uint8 { return r.SettlPrice_type }),
			colU8("sub_fraction", func(r *R) uint8 { return r.SubFraction }),
			colU8("underlying_product", func(r *R) uint8 { return r.UnderlyingProduct }),
			colU8("maturity_month", func(r *R) uint8 { return r.MaturityMonth }),
			colU8("maturity_day", func(r *R) uint8 { return r.MaturityDay }),
			colU8("maturity_week", func(r *R) uint8 { return r.MaturityWeek }),
			colChar("user_defined_instrument", func(r *R) byte { return byte(r.UserDefinedInstrument) }),
			colI8("contract_multiplier_unit", func(r *R) int8 { return r.ContractMultiplierUnit }),
			colI8("flow_schedule_type", func(r *R) int8 { return r.FlowScheduleType }),
			colU8("tick_rule", func(r *R) uint8 { return r.TickRule }),
		},
	)
}

func definitionV1AsV2(v1 *dbn.InstrumentDefMsgV1) *dbn.InstrumentDefMsgV2 {
	v2 := &dbn.InstrumentDefMsgV2{Header: v1.Header}
	v2.TsRecv = v1.TsRecv
	v2.MinPriceIncrement = v1.MinPriceIncrement
	v2.DisplayFactor = v1.DisplayFactor
	v2.Expiration = v1.Expiration
	v2.Activation = v1.Activation
	v2.HighLimitPrice = v1.HighLimitPrice
	v2.LowLimitPrice = v1.LowLimitPrice
	v2.MaxPriceVariation = v1.MaxPriceVariation
	v2.TradingReferencePrice = v1.TradingReferencePrice
	v2.UnitOfMeasureQty = v1.UnitOfMeasureQty
	v2.MinPriceIncrementAmount = v1.MinPriceIncrementAmount
	v2.PriceRatio = v1.PriceRatio
	v2.StrikePrice = v1.StrikePrice
	v2.InstAttribValue = v1.InstAttribValue
	v2.UnderlyingID = v1.UnderlyingID
	v2.RawInstrumentID = v1.RawInstrumentID
	v2.MarketDepthImplied = v1.MarketDepthImplied
	v2.MarketDepth = v1.MarketDepth
	v2.MarketSegmentID = v1.MarketSegmentID
	v2.MaxTradeVol = v1.MaxTradeVol
	v2.MinLotSize = v1.MinLotSize
	v2.MinLotSizeBlock = v1.MinLotSizeBlock
	v2.MinLotSizeRoundLot = v1.MinLotSizeRoundLot
	v2.MinTradeVol = v1.MinTradeVol
	v2.ContractMultiplier = v1.ContractMultiplier
	v2.DecayQuantity = v1.DecayQuantity
	v2.OriginalContractSize = v1.OriginalContractSize
	v2.TradingReferenceDate = v1.TradingReferenceDate
	v2.ApplID = v1.ApplID
	v2.MaturityYear = v1.MaturityYear
	v2.DecayStartDate = v1.DecayStartDate
	v2.ChannelID = v1.ChannelID
	copyCString(v2.Currency[:], v1.Currency[:])
	copyCString(v2.SettlCurrency[:], v1.SettlCurrency[:])
	copyCString(v2.Secsubtype[:], v1.Secsubtype[:])
	copyCString(v2.RawSymbol[:], v1.RawSymbol[:])
	copyCString(v2.Group[:], v1.Group[:])
	copyCString(v2.Exchange[:], v1.Exchange[:])
	copyCString(v2.Asset[:], v1.Asset[:])
	copyCString(v2.Cfi[:], v1.Cfi[:])
	copyCString(v2.SecurityType[:], v1.SecurityType[:])
	copyCString(v2.UnitOfMeasure[:], v1.UnitOfMeasure[:])
	copyCString(v2.Underlying[:], v1.Underlying[:])
	copyCString(v2.StrikePriceCurrency[:], v1.StrikePriceCurrency[:])
	v2.InstrumentClass = v1.InstrumentClass
	v2.MatchAlgorithm = v1.MatchAlgorithm
	v2.MdSecurityTradingStatus = v1.MdSecurityTradingStatus
	v2.MainFraction = v1.MainFraction
	v2.PriceDisplayFormat = v1.PriceDisplayFormat
	v2.SettlPrice_type = v1.SettlPrice_type
	v2.SubFraction = v1.SubFraction
	v2.UnderlyingProduct = v1.UnderlyingProduct
	v2.SecurityUpdateAction = v1.SecurityUpdateAction
	v2.MaturityMonth = v1.MaturityMonth
	v2.MaturityDay = v1.MaturityDay
	v2.MaturityWeek = v1.MaturityWeek
	v2.UserDefinedInstrument = v1.UserDefinedInstrument
	v2.ContractMultiplierUnit = v1.ContractMultiplierUnit
	v2.FlowScheduleType = v1.FlowScheduleType
	v2.TickRule = v1.TickRule
	return v2
}
