// Copyright (c) 2024-2025 Neomantra Corp
//
// DBN Version 1 Message Structs
//
// These structs represent the DBN version 1 binary layout.
// V1 uses 22-byte symbol strings and has different field layouts than V2.
//
// Adapted from Databento's DBN:
//   https://github.com/databento/dbn

package dbn

import (
	"encoding/binary"

	"github.com/valyala/fastjson"
)

///////////////////////////////////////////////////////////////////////////////

// ErrorMsgV1 is the DBN version Protocol Error Message
type ErrorMsgV1 struct {
	Header RHeader                  `json:"hd" csv:"hd"`   // The common header.
	Error  [ErrorMsgV1_ErrSize]byte `json:"err" csv:"err"` // The error message.
}

const ErrorMsgV1_ErrSize = 64
const ErrorMsgV1_Size = RHeader_Size + ErrorMsgV1_ErrSize

func (*ErrorMsgV1) RType() RType {
	return RType_Error
}

func (*ErrorMsgV1) RSize() uint16 {
	return ErrorMsgV1_Size
}

func (r *ErrorMsgV1) Fill_Raw(b []byte) error {
	if len(b) < ErrorMsgV1_Size {
		return unexpectedBytesError(len(b), ErrorMsgV1_Size)
	}
	err := r.Header.Fill_Raw(b[0:RHeader_Size])
	if err != nil {
		return err
	}
	body := b[RHeader_Size:] // slice of just the body
	copy(r.Error[:], body[:ErrorMsgV1_ErrSize])
	return nil
}

func (r *ErrorMsgV1) Fill_Json(val *fastjson.Value, header *RHeader) error {
	r.Header = *header
	copy(r.Error[:], val.GetStringBytes("err"))
	return nil
}

///////////////////////////////////////////////////////////////////////////////

// SymbolMappingMsgV1 is the DBN version 1 layout.
// V1 does not have StypeIn/StypeOut fields in the binary format.
type SymbolMappingMsgV1 struct {
	Header         RHeader `json:"hd" csv:"hd"`
	StypeIn        SType   `json:"stype_in" csv:"stype_in"` // Always SType_RawSymbol in V1
	StypeInSymbol  string  `json:"stype_in_symbol" csv:"stype_in_symbol"`
	StypeOut       SType   `json:"stype_out" csv:"stype_out"` // Always SType_RawSymbol in V1
	StypeOutSymbol string  `json:"stype_out_symbol" csv:"stype_out_symbol"`
	StartTs        uint64  `json:"start_ts" csv:"start_ts"`
	EndTs          uint64  `json:"end_ts" csv:"end_ts"`
}

func (*SymbolMappingMsgV1) RType() RType {
	return RType_SymbolMapping
}

// The V1 layout is: header, stype_in_symbol, stype_out_symbol, 4 bytes of padding (`_dummy`), start_ts, end_ts.
const SymbolMappingMsgV1_Size = RHeader_Size + 4 + 16 + (2 * MetadataV1_SymbolCstrLen)

func (*SymbolMappingMsgV1) RSize() uint16 {
	return SymbolMappingMsgV1_Size
}

func (r *SymbolMappingMsgV1) Fill_Raw(b []byte) error {
	rsize := r.RSize()
	if len(b) < int(rsize) {
		return unexpectedBytesError(len(b), int(rsize))
	}
	err := r.Header.Fill_Raw(b[0:RHeader_Size])
	if err != nil {
		return err
	}
	body := b[RHeader_Size:]
	// V1 has no StypeIn/StypeOut bytes, just the two symbols
	r.StypeIn = SType_RawSymbol
	r.StypeInSymbol = TrimNullBytes(body[0:MetadataV1_SymbolCstrLen])
	r.StypeOut = SType_RawSymbol
	r.StypeOutSymbol = TrimNullBytes(body[MetadataV1_SymbolCstrLen : 2*MetadataV1_SymbolCstrLen])
	pos := 2*MetadataV1_SymbolCstrLen + 4 // skip the 4-byte `_dummy` padding
	r.StartTs = binary.LittleEndian.Uint64(body[pos : pos+8])
	r.EndTs = binary.LittleEndian.Uint64(body[pos+8 : pos+16])
	return nil
}

func (r *SymbolMappingMsgV1) Fill_Json(val *fastjson.Value, header *RHeader) error {
	r.Header = *header
	r.StypeIn = SType(val.GetUint("stype_in"))
	r.StypeInSymbol = string(val.GetStringBytes("stype_in_symbol"))
	r.StypeOut = SType(val.GetUint("stype_out"))
	r.StypeOutSymbol = string(val.GetStringBytes("stype_out_symbol"))
	r.StartTs = fastjson_GetUint64Tolerant(val, "start_ts")
	r.EndTs = fastjson_GetUint64Tolerant(val, "end_ts")
	return nil
}

///////////////////////////////////////////////////////////////////////////////

// InstrumentDefMsgV1 is the DBN version 1 instrument definition (360 bytes).
//
// It differs from version 2 in its 22-byte raw symbol, and in where the strike
// price, the instrument class and the one-byte fields sit: version 1 has
// reserved bytes among them that version 2 closed up. The field order here is
// the order on the wire.
type InstrumentDefMsgV1 struct {
	Header                  RHeader                        `json:"hd" csv:"hd"`                                                 // The common header.
	TsRecv                  uint64                         `json:"ts_recv" csv:"ts_recv"`                                       // The capture-server-received timestamp expressed as the number of nanoseconds since the UNIX epoch.
	MinPriceIncrement       int64                          `json:"min_price_increment" csv:"min_price_increment"`               // The minimum constant tick for the instrument in units of 1e-9, i.e. 1/1,000,000,000 or 0.000000001.
	DisplayFactor           int64                          `json:"display_factor" csv:"display_factor"`                         // The multiplier to convert the venue's display price to the conventional price, in units of 1e-9.
	Expiration              uint64                         `json:"expiration" csv:"expiration"`                                 // The last eligible trade time expressed as a number of nanoseconds since the UNIX epoch. UNDEF_TIMESTAMP when null, such as for equities.
	Activation              uint64                         `json:"activation" csv:"activation"`                                 // The time of instrument activation expressed as a number of nanoseconds since the UNIX epoch. UNDEF_TIMESTAMP when null, such as for equities.
	HighLimitPrice          int64                          `json:"high_limit_price" csv:"high_limit_price"`                     // The allowable high limit price for the trading day in units of 1e-9.
	LowLimitPrice           int64                          `json:"low_limit_price" csv:"low_limit_price"`                       // The allowable low limit price for the trading day in units of 1e-9.
	MaxPriceVariation       int64                          `json:"max_price_variation" csv:"max_price_variation"`               // The differential value for price banding in units of 1e-9.
	TradingReferencePrice   int64                          `json:"trading_reference_price" csv:"trading_reference_price"`       // The trading session settlement price on `trading_reference_date`. Dropped in version 3.
	UnitOfMeasureQty        int64                          `json:"unit_of_measure_qty" csv:"unit_of_measure_qty"`               // The contract size for each instrument, in combination with `unit_of_measure`, in units of 1e-9.
	MinPriceIncrementAmount int64                          `json:"min_price_increment_amount" csv:"min_price_increment_amount"` // The value currently under development by the venue. Converted to units of 1e-9.
	PriceRatio              int64                          `json:"price_ratio" csv:"price_ratio"`                               // The value used for price calculation in spread and leg pricing in units of 1e-9.
	InstAttribValue         int32                          `json:"inst_attrib_value" csv:"inst_attrib_value"`                   // A bitmap of instrument eligibility attributes.
	UnderlyingID            uint32                         `json:"underlying_id" csv:"underlying_id"`                           // The `instrument_id` of the first underlying instrument.
	RawInstrumentID         uint32                         `json:"raw_instrument_id" csv:"raw_instrument_id"`                   // The instrument ID assigned by the publisher. May be the same as `instrument_id`.
	MarketDepthImplied      int32                          `json:"market_depth_implied" csv:"market_depth_implied"`             // The implied book depth on the price level data feed.
	MarketDepth             int32                          `json:"market_depth" csv:"market_depth"`                             // The (outright) book depth on the price level data feed.
	MarketSegmentID         uint32                         `json:"market_segment_id" csv:"market_segment_id"`                   // The market segment of the instrument.
	MaxTradeVol             uint32                         `json:"max_trade_vol" csv:"max_trade_vol"`                           // The maximum trading volume for the instrument.
	MinLotSize              int32                          `json:"min_lot_size" csv:"min_lot_size"`                             // The minimum order entry quantity for the instrument.
	MinLotSizeBlock         int32                          `json:"min_lot_size_block" csv:"min_lot_size_block"`                 // The minimum quantity required for a block trade of the instrument.
	MinLotSizeRoundLot      int32                          `json:"min_lot_size_round_lot" csv:"min_lot_size_round_lot"`         // The minimum quantity required for a round lot of the instrument.
	MinTradeVol             uint32                         `json:"min_trade_vol" csv:"min_trade_vol"`                           // The minimum trading volume for the instrument.
	Reserved2               [4]byte                        `json:"_reserved2" csv:"_reserved2"`                                 // Filler for alignment.
	ContractMultiplier      int32                          `json:"contract_multiplier" csv:"contract_multiplier"`               // The number of deliverables per instrument, i.e. peak days.
	DecayQuantity           int32                          `json:"decay_quantity" csv:"decay_quantity"`                         // The quantity that a contract will decay daily, after `decay_start_date` has been reached.
	OriginalContractSize    int32                          `json:"original_contract_size" csv:"original_contract_size"`         // The fixed contract value assigned to each instrument.
	Reserved3               [4]byte                        `json:"_reserved3" csv:"_reserved3"`                                 // Filler for alignment.
	TradingReferenceDate    uint16                         `json:"trading_reference_date" csv:"trading_reference_date"`         // The trading session date of `trading_reference_price`, in days since the UNIX epoch. Dropped in version 3.
	ApplID                  int16                          `json:"appl_id" csv:"appl_id"`                                       // The channel ID assigned at the venue.
	MaturityYear            uint16                         `json:"maturity_year" csv:"maturity_year"`                           // The calendar year reflected in the instrument symbol.
	DecayStartDate          uint16                         `json:"decay_start_date" csv:"decay_start_date"`                     // The date at which a contract will begin to decay.
	ChannelID               uint16                         `json:"channel_id" csv:"channel_id"`                                 // The channel ID assigned by Databento as an incrementing integer starting at zero.
	Currency                [4]byte                        `json:"currency" csv:"currency"`                                     // The currency used for price fields.
	SettlCurrency           [4]byte                        `json:"settl_currency" csv:"settl_currency"`                         // The currency used for settlement, if different from `currency`.
	Secsubtype              [6]byte                        `json:"secsubtype" csv:"secsubtype"`                                 // The strategy type of the spread.
	RawSymbol               [MetadataV1_SymbolCstrLen]byte `json:"raw_symbol" csv:"raw_symbol"`                                 // The instrument raw symbol assigned by the publisher.
	Group                   [21]byte                       `json:"group" csv:"group"`                                           // The security group code of the instrument.
	Exchange                [5]byte                        `json:"exchange" csv:"exchange"`                                     // The exchange used to identify the instrument.
	Asset                   [MetadataV1_AssetCStrLen]byte  `json:"asset" csv:"asset"`                                           // The underlying asset code (product code) of the instrument.
	Cfi                     [7]byte                        `json:"cfi" csv:"cfi"`                                               // The ISO standard instrument categorization code.
	SecurityType            [7]byte                        `json:"security_type" csv:"security_type"`                           // The security type of the instrument, e.g. FUT for future or future spread.
	UnitOfMeasure           [31]byte                       `json:"unit_of_measure" csv:"unit_of_measure"`                       // The unit of measure for the instrument's original contract size, e.g. USD or LBS.
	Underlying              [21]byte                       `json:"underlying" csv:"underlying"`                                 // The symbol of the first underlying instrument.
	StrikePriceCurrency     [4]byte                        `json:"strike_price_currency" csv:"strike_price_currency"`           // The currency of `strike_price`.
	InstrumentClass         byte                           `json:"instrument_class" csv:"instrument_class"`                     // The classification of the instrument.
	Reserved4               [2]byte                        `json:"_reserved4" csv:"_reserved4"`                                 // Filler for alignment.
	StrikePrice             int64                          `json:"strike_price" csv:"strike_price"`                             // The strike price of the option. Converted to units of 1e-9.
	Reserved5               [6]byte                        `json:"_reserved5" csv:"_reserved5"`                                 // Filler for alignment.
	MatchAlgorithm          byte                           `json:"match_algorithm" csv:"match_algorithm"`                       // The matching algorithm used for the instrument, typically **F**IFO.
	MdSecurityTradingStatus uint8                          `json:"md_security_trading_status" csv:"md_security_trading_status"` // The current trading state of the instrument. Dropped in version 3.
	MainFraction            uint8                          `json:"main_fraction" csv:"main_fraction"`                           // The price denominator of the main fraction.
	PriceDisplayFormat      uint8                          `json:"price_display_format" csv:"price_display_format"`             // The number of digits to the right of the tick mark, to display fractional prices.
	SettlPrice_type         uint8                          `json:"settl_price_type" csv:"settl_price_type"`                     // The type indicators for the settlement price, as a bitmap. Dropped in version 3.
	SubFraction             uint8                          `json:"sub_fraction" csv:"sub_fraction"`                             // The price denominator of the sub fraction.
	UnderlyingProduct       uint8                          `json:"underlying_product" csv:"underlying_product"`                 // The product complex of the instrument.
	SecurityUpdateAction    byte                           `json:"security_update_action" csv:"security_update_action"`         // Indicates if the instrument definition has been added, modified, or deleted.
	MaturityMonth           uint8                          `json:"maturity_month" csv:"maturity_month"`                         // The calendar month reflected in the instrument symbol.
	MaturityDay             uint8                          `json:"maturity_day" csv:"maturity_day"`                             // The calendar day reflected in the instrument symbol, or 0.
	MaturityWeek            uint8                          `json:"maturity_week" csv:"maturity_week"`                           // The calendar week reflected in the instrument symbol, or 0.
	UserDefinedInstrument   UserDefinedInstrument          `json:"user_defined_instrument" csv:"user_defined_instrument"`       // Indicates if the instrument is user defined: **Y**es or **N**o.
	ContractMultiplierUnit  int8                           `json:"contract_multiplier_unit" csv:"contract_multiplier_unit"`     // The type of `contract_multiplier`. Either `1` for hours, or `2` for days.
	FlowScheduleType        int8                           `json:"flow_schedule_type" csv:"flow_schedule_type"`                 // The schedule for delivering electricity.
	TickRule                uint8                          `json:"tick_rule" csv:"tick_rule"`                                   // The tick rule of the spread.
	Dummy                   [3]byte                        `json:"_dummy" csv:"_dummy"`                                         // Filler for alignment.
}

const InstrumentDefMsgV1_Size = RHeader_Size + 322 + MetadataV1_SymbolCstrLen

func (*InstrumentDefMsgV1) RType() RType {
	return RType_InstrumentDef
}

func (*InstrumentDefMsgV1) RSize() uint16 {
	return InstrumentDefMsgV1_Size
}

// Fill_Raw reads a version 1 definition. The offsets below count from the
// start of the record, header included, as InstrumentDefMsgV1 lays it out in
// Databento's dbn crate (rust/dbn/src/compat.rs).
func (r *InstrumentDefMsgV1) Fill_Raw(b []byte) error {
	if len(b) < InstrumentDefMsgV1_Size {
		return unexpectedBytesError(len(b), InstrumentDefMsgV1_Size)
	}
	if err := r.Header.Fill_Raw(b[0:RHeader_Size]); err != nil {
		return err
	}
	le := binary.LittleEndian
	r.TsRecv = le.Uint64(b[16:24])
	r.MinPriceIncrement = int64(le.Uint64(b[24:32]))
	r.DisplayFactor = int64(le.Uint64(b[32:40]))
	r.Expiration = le.Uint64(b[40:48])
	r.Activation = le.Uint64(b[48:56])
	r.HighLimitPrice = int64(le.Uint64(b[56:64]))
	r.LowLimitPrice = int64(le.Uint64(b[64:72]))
	r.MaxPriceVariation = int64(le.Uint64(b[72:80]))
	r.TradingReferencePrice = int64(le.Uint64(b[80:88]))
	r.UnitOfMeasureQty = int64(le.Uint64(b[88:96]))
	r.MinPriceIncrementAmount = int64(le.Uint64(b[96:104]))
	r.PriceRatio = int64(le.Uint64(b[104:112]))
	r.InstAttribValue = int32(le.Uint32(b[112:116]))
	r.UnderlyingID = le.Uint32(b[116:120])
	r.RawInstrumentID = le.Uint32(b[120:124])
	r.MarketDepthImplied = int32(le.Uint32(b[124:128]))
	r.MarketDepth = int32(le.Uint32(b[128:132]))
	r.MarketSegmentID = le.Uint32(b[132:136])
	r.MaxTradeVol = le.Uint32(b[136:140])
	r.MinLotSize = int32(le.Uint32(b[140:144]))
	r.MinLotSizeBlock = int32(le.Uint32(b[144:148]))
	r.MinLotSizeRoundLot = int32(le.Uint32(b[148:152]))
	r.MinTradeVol = le.Uint32(b[152:156])
	// 156:160 is reserved.
	r.ContractMultiplier = int32(le.Uint32(b[160:164]))
	r.DecayQuantity = int32(le.Uint32(b[164:168]))
	r.OriginalContractSize = int32(le.Uint32(b[168:172]))
	// 172:176 is reserved.
	r.TradingReferenceDate = le.Uint16(b[176:178])
	r.ApplID = int16(le.Uint16(b[178:180]))
	r.MaturityYear = le.Uint16(b[180:182])
	r.DecayStartDate = le.Uint16(b[182:184])
	r.ChannelID = le.Uint16(b[184:186])
	copy(r.Currency[:], b[186:190])
	copy(r.SettlCurrency[:], b[190:194])
	copy(r.Secsubtype[:], b[194:200])
	copy(r.RawSymbol[:], b[200:222])
	copy(r.Group[:], b[222:243])
	copy(r.Exchange[:], b[243:248])
	copy(r.Asset[:], b[248:255])
	copy(r.Cfi[:], b[255:262])
	copy(r.SecurityType[:], b[262:269])
	copy(r.UnitOfMeasure[:], b[269:300])
	copy(r.Underlying[:], b[300:321])
	copy(r.StrikePriceCurrency[:], b[321:325])
	r.InstrumentClass = b[325]
	// 326:328 is reserved.
	r.StrikePrice = int64(le.Uint64(b[328:336]))
	// 336:342 is reserved.
	r.MatchAlgorithm = b[342]
	r.MdSecurityTradingStatus = b[343]
	r.MainFraction = b[344]
	r.PriceDisplayFormat = b[345]
	r.SettlPrice_type = b[346]
	r.SubFraction = b[347]
	r.UnderlyingProduct = b[348]
	r.SecurityUpdateAction = b[349]
	r.MaturityMonth = b[350]
	r.MaturityDay = b[351]
	r.MaturityWeek = b[352]
	r.UserDefinedInstrument = UserDefinedInstrument(b[353])
	r.ContractMultiplierUnit = int8(b[354])
	r.FlowScheduleType = int8(b[355])
	r.TickRule = b[356]
	// 357:360 is padding.
	return nil
}

func (r *InstrumentDefMsgV1) Fill_Json(val *fastjson.Value, header *RHeader) error {
	r.Header = *header
	r.TsRecv = fastjson_GetUint64FromString(val, "ts_recv")
	r.MinPriceIncrement = fastjson_GetInt64FromString(val, "min_price_increment")
	r.DisplayFactor = fastjson_GetInt64FromString(val, "display_factor")
	r.Expiration = fastjson_GetUint64FromString(val, "expiration")
	r.Activation = fastjson_GetUint64FromString(val, "activation")
	r.HighLimitPrice = fastjson_GetInt64FromString(val, "high_limit_price")
	r.LowLimitPrice = fastjson_GetInt64FromString(val, "low_limit_price")
	r.MaxPriceVariation = fastjson_GetInt64FromString(val, "max_price_variation")
	r.TradingReferencePrice = fastjson_GetInt64FromString(val, "trading_reference_price")
	r.UnitOfMeasureQty = fastjson_GetInt64FromString(val, "unit_of_measure_qty")
	r.MinPriceIncrementAmount = fastjson_GetInt64FromString(val, "min_price_increment_amount")
	r.PriceRatio = fastjson_GetInt64FromString(val, "price_ratio")
	r.InstAttribValue = int32(val.GetInt("inst_attrib_value"))
	r.UnderlyingID = uint32(val.GetUint("underlying_id"))
	r.RawInstrumentID = uint32(val.GetUint("raw_instrument_id"))
	r.MarketDepthImplied = int32(val.GetInt("market_depth_implied"))
	r.MarketDepth = int32(val.GetInt("market_depth"))
	r.MarketSegmentID = uint32(val.GetUint("market_segment_id"))
	r.MaxTradeVol = uint32(val.GetUint("max_trade_vol"))
	r.MinLotSize = int32(val.GetInt("min_lot_size"))
	r.MinLotSizeBlock = int32(val.GetInt("min_lot_size_block"))
	r.MinLotSizeRoundLot = int32(val.GetInt("min_lot_size_round_lot"))
	r.MinTradeVol = uint32(val.GetUint("min_trade_vol"))
	r.ContractMultiplier = int32(val.GetInt("contract_multiplier"))
	r.DecayQuantity = int32(val.GetInt("decay_quantity"))
	r.OriginalContractSize = int32(val.GetInt("original_contract_size"))
	r.TradingReferenceDate = uint16(val.GetUint("trading_reference_date"))
	r.ApplID = int16(val.GetInt("appl_id"))
	r.MaturityYear = uint16(val.GetUint("maturity_year"))
	r.DecayStartDate = uint16(val.GetUint("decay_start_date"))
	r.ChannelID = uint16(val.GetUint("channel_id"))
	copy(r.Currency[:], val.GetStringBytes("currency"))
	copy(r.SettlCurrency[:], val.GetStringBytes("settl_currency"))
	copy(r.Secsubtype[:], val.GetStringBytes("secsubtype"))
	copy(r.RawSymbol[:], val.GetStringBytes("raw_symbol"))
	copy(r.Group[:], val.GetStringBytes("group"))
	copy(r.Exchange[:], val.GetStringBytes("exchange"))
	copy(r.Asset[:], val.GetStringBytes("asset"))
	copy(r.Cfi[:], val.GetStringBytes("cfi"))
	copy(r.SecurityType[:], val.GetStringBytes("security_type"))
	copy(r.UnitOfMeasure[:], val.GetStringBytes("unit_of_measure"))
	copy(r.Underlying[:], val.GetStringBytes("underlying"))
	copy(r.StrikePriceCurrency[:], val.GetStringBytes("strike_price_currency"))
	r.InstrumentClass = fastjson_GetCharTolerant(val, "instrument_class")
	r.StrikePrice = fastjson_GetInt64FromString(val, "strike_price")
	r.MatchAlgorithm = fastjson_GetCharTolerant(val, "match_algorithm")
	r.MdSecurityTradingStatus = uint8(val.GetUint("md_security_trading_status"))
	r.MainFraction = uint8(val.GetUint("main_fraction"))
	r.PriceDisplayFormat = uint8(val.GetUint("price_display_format"))
	r.SettlPrice_type = uint8(val.GetUint("settl_price_type"))
	r.SubFraction = uint8(val.GetUint("sub_fraction"))
	r.UnderlyingProduct = uint8(val.GetUint("underlying_product"))
	r.SecurityUpdateAction = fastjson_GetCharTolerant(val, "security_update_action")
	r.MaturityMonth = uint8(val.GetUint("maturity_month"))
	r.MaturityDay = uint8(val.GetUint("maturity_day"))
	r.MaturityWeek = uint8(val.GetUint("maturity_week"))
	r.UserDefinedInstrument = UserDefinedInstrument(fastjson_GetCharTolerant(val, "user_defined_instrument"))
	r.ContractMultiplierUnit = int8(val.GetUint("contract_multiplier_unit"))
	r.FlowScheduleType = int8(val.GetUint("flow_schedule_type"))
	r.TickRule = uint8(val.GetUint("tick_rule"))
	return nil
}

// instrumentDefV1ToV3 upgrades a version 1 definition to version 3: every
// field version 3 kept is carried, the raw instrument ID is widened, and the
// symbol and asset are copied into their longer fields. The leg fields are
// zero, as they are when a version 2 definition is upgraded.
func instrumentDefV1ToV3(v1 *InstrumentDefMsgV1) *InstrumentDefMsgV3 {
	v3 := InstrumentDefMsgV3{
		Header:                  v1.Header,
		TsRecv:                  v1.TsRecv,
		MinPriceIncrement:       v1.MinPriceIncrement,
		DisplayFactor:           v1.DisplayFactor,
		Expiration:              v1.Expiration,
		Activation:              v1.Activation,
		HighLimitPrice:          v1.HighLimitPrice,
		LowLimitPrice:           v1.LowLimitPrice,
		MaxPriceVariation:       v1.MaxPriceVariation,
		UnitOfMeasureQty:        v1.UnitOfMeasureQty,
		MinPriceIncrementAmount: v1.MinPriceIncrementAmount,
		PriceRatio:              v1.PriceRatio,
		StrikePrice:             v1.StrikePrice,
		RawInstrumentID:         uint64(v1.RawInstrumentID),
		InstAttribValue:         v1.InstAttribValue,
		UnderlyingID:            v1.UnderlyingID,
		MarketDepthImplied:      v1.MarketDepthImplied,
		MarketDepth:             v1.MarketDepth,
		MarketSegmentID:         v1.MarketSegmentID,
		MaxTradeVol:             v1.MaxTradeVol,
		MinLotSize:              v1.MinLotSize,
		MinLotSizeBlock:         v1.MinLotSizeBlock,
		MinLotSizeRoundLot:      v1.MinLotSizeRoundLot,
		MinTradeVol:             v1.MinTradeVol,
		ContractMultiplier:      v1.ContractMultiplier,
		DecayQuantity:           v1.DecayQuantity,
		OriginalContractSize:    v1.OriginalContractSize,
		ApplID:                  v1.ApplID,
		MaturityYear:            v1.MaturityYear,
		DecayStartDate:          v1.DecayStartDate,
		ChannelID:               v1.ChannelID,
		Currency:                v1.Currency,
		SettlCurrency:           v1.SettlCurrency,
		Secsubtype:              v1.Secsubtype,
		Group:                   v1.Group,
		Exchange:                v1.Exchange,
		Cfi:                     v1.Cfi,
		SecurityType:            v1.SecurityType,
		UnitOfMeasure:           v1.UnitOfMeasure,
		Underlying:              v1.Underlying,
		StrikePriceCurrency:     v1.StrikePriceCurrency,
		InstrumentClass:         v1.InstrumentClass,
		MatchAlgorithm:          v1.MatchAlgorithm,
		MainFraction:            v1.MainFraction,
		PriceDisplayFormat:      v1.PriceDisplayFormat,
		SubFraction:             v1.SubFraction,
		UnderlyingProduct:       v1.UnderlyingProduct,
		SecurityUpdateAction:    v1.SecurityUpdateAction,
		MaturityMonth:           v1.MaturityMonth,
		MaturityDay:             v1.MaturityDay,
		MaturityWeek:            v1.MaturityWeek,
		UserDefinedInstrument:   v1.UserDefinedInstrument,
		ContractMultiplierUnit:  v1.ContractMultiplierUnit,
		FlowScheduleType:        v1.FlowScheduleType,
		TickRule:                v1.TickRule,
	}
	// RawSymbol is 22 bytes in V1 and 71 in V3; Asset is 7 and 11.
	copy(v3.RawSymbol[:], v1.RawSymbol[:])
	copy(v3.Asset[:], v1.Asset[:])
	// The header says how long the record is, so it takes the V3 length.
	v3.Header.Length = InstrumentDefMsgV3_Size / 4
	return &v3
}
