// Copyright (c) 2026 Neomantra Corp

package file

import (
	"fmt"
	"slices"

	"github.com/NimbleMarkets/dbn-go"
)

// The tables in this file say, for each DBN record type, which columns its
// Parquet file has and where each comes from in the record. The columns and
// their order are upstream's: those its Parquet encoder writes for the record
// type, which are the fields of the record struct in rust/dbn/src/record.rs
// (compat.rs for the records of older DBN versions) in their encode order.
// TestParquetColumnsAreUpstreams holds the tables to upstream's lists.

// column is one column of a record type R: its name and kind, and how to read
// its value from a record. A string column has str; every other has num.
type column[R any] struct {
	field
	num func(*R) uint64
	str func(*R) []byte
}

func colU8[R any](name string, get func(*R) uint8) column[R] {
	return column[R]{field: field{name, kindU8}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

func colU16[R any](name string, get func(*R) uint16) column[R] {
	return column[R]{field: field{name, kindU16}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

func colU32[R any](name string, get func(*R) uint32) column[R] {
	return column[R]{field: field{name, kindU32}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

func colU64[R any](name string, get func(*R) uint64) column[R] {
	return column[R]{field: field{name, kindU64}, num: get}
}

func colI8[R any](name string, get func(*R) int8) column[R] {
	return column[R]{field: field{name, kindI8}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

func colI16[R any](name string, get func(*R) int16) column[R] {
	return column[R]{field: field{name, kindI16}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

func colI32[R any](name string, get func(*R) int32) column[R] {
	return column[R]{field: field{name, kindI32}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

func colI64[R any](name string, get func(*R) int64) column[R] {
	return column[R]{field: field{name, kindI64}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

func colTs[R any](name string, get func(*R) uint64) column[R] {
	return column[R]{field: field{name, kindTs}, num: get}
}

func colPx[R any](name string, get func(*R) int64) column[R] {
	return column[R]{field: field{name, kindPx}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

func colChar[R any](name string, get func(*R) byte) column[R] {
	return column[R]{field: field{name, kindChar}, num: func(r *R) uint64 { return uint64(get(r)) }}
}

// colStr is a column of a fixed-length, zero-terminated string. get returns
// the whole field.
func colStr[R any](name string, get func(*R) []byte) column[R] {
	return column[R]{field: field{name, kindStr}, str: get}
}

// headerColumns are the columns of the header every record begins with.
func headerColumns[R any](header func(*R) *dbn.RHeader) []column[R] {
	return []column[R]{
		colTs("ts_event", func(r *R) uint64 { return header(r).TsEvent }),
		colU8("rtype", func(r *R) uint8 { return uint8(header(r).RType) }),
		colU16("publisher_id", func(r *R) uint16 { return header(r).PublisherID }),
		colU32("instrument_id", func(r *R) uint32 { return header(r).InstrumentID }),
	}
}

// levelColumns are the columns of one price level, named with its index.
func levelColumns[R any](index int, level func(*R) *dbn.BidAskPair) []column[R] {
	name := func(base string) string { return fmt.Sprintf("%s_%02d", base, index) }
	return []column[R]{
		colPx(name("bid_px"), func(r *R) int64 { return level(r).BidPx }),
		colPx(name("ask_px"), func(r *R) int64 { return level(r).AskPx }),
		colU32(name("bid_sz"), func(r *R) uint32 { return level(r).BidSz }),
		colU32(name("ask_sz"), func(r *R) uint32 { return level(r).AskSz }),
		colU32(name("bid_ct"), func(r *R) uint32 { return level(r).BidCt }),
		colU32(name("ask_ct"), func(r *R) uint32 { return level(r).AskCt }),
	}
}

// consolidatedLevelColumns are the columns of the one price level of a
// consolidated record, which has each side's publisher in place of its count.
func consolidatedLevelColumns[R any](level func(*R) *dbn.ConsolidatedBidAskPair) []column[R] {
	return []column[R]{
		colPx("bid_px_00", func(r *R) int64 { return level(r).BidPx }),
		colPx("ask_px_00", func(r *R) int64 { return level(r).AskPx }),
		colU32("bid_sz_00", func(r *R) uint32 { return level(r).BidSz }),
		colU32("ask_sz_00", func(r *R) uint32 { return level(r).AskSz }),
		colU16("bid_pb_00", func(r *R) uint16 { return level(r).BidPb }),
		colU16("ask_pb_00", func(r *R) uint16 { return level(r).AskPb }),
	}
}

func joinColumns[R any](parts ...[]column[R]) []column[R] {
	var columns []column[R]
	for _, part := range parts {
		columns = append(columns, part...)
	}
	return columns
}

///////////////////////////////////////////////////////////////////////////////

// recordTable is how records of type R are written: their columns, and how
// one is decoded from a DBN stream.
type recordTable[R any] struct {
	name    string                            // upstream's name for the record type
	columns []column[R]                       // in the order they are written
	header  func(*R) *dbn.RHeader             // the record's header
	indexTs func(*R) uint64                   // the time a record is filed under: ts_recv, or ts_event for a record without it
	decode  func(*dbn.DbnScanner) (*R, error) // decodes the scanner's current record
}

// rowSource is a recordTable of any record type.
type rowSource interface {
	// record returns upstream's name for the record type.
	record() string
	// fields returns the record's columns.
	fields() []field
	// appendScanned decodes the scanner's current record and gives the sink
	// its columns. It returns what the record's symbol is looked up by.
	appendScanned(scanner *dbn.DbnScanner, sink *parquetSink) (indexTs uint64, instrumentID uint32, err error)
}

func (t *recordTable[R]) record() string { return t.name }

func (t *recordTable[R]) fields() []field {
	fields := make([]field, len(t.columns))
	for i, column := range t.columns {
		fields[i] = column.field
	}
	return fields
}

func (t *recordTable[R]) appendScanned(scanner *dbn.DbnScanner, sink *parquetSink) (uint64, uint32, error) {
	record, err := t.decode(scanner)
	if err != nil {
		return 0, 0, err
	}
	indexTs, instrumentID := t.appendRecord(record, sink)
	return indexTs, instrumentID, nil
}

// appendRecord gives the sink the columns of record. It returns what the
// record's symbol is looked up by.
func (t *recordTable[R]) appendRecord(record *R, sink *parquetSink) (indexTs uint64, instrumentID uint32) {
	for i := range t.columns {
		if column := &t.columns[i]; column.str != nil {
			sink.putString(column.str(record))
		} else {
			sink.put(column.num(record))
		}
	}
	return t.indexTs(record), t.header(record).InstrumentID
}

// rowSourceFor returns how the records of a schema are written in a DBN
// version, or nil when the schema has no converter. The version matters to a
// schema whose record changed between versions.
func rowSourceFor(schema dbn.Schema, version uint8) rowSource {
	switch schema {
	case dbn.Schema_Mbo:
		return mboTable
	case dbn.Schema_Trades:
		return tradeTable
	case dbn.Schema_Mbp1, dbn.Schema_Tbbo:
		return mbp1Table
	case dbn.Schema_Mbp10:
		return mbp10Table
	case dbn.Schema_Bbo1S, dbn.Schema_Bbo1M:
		return bboTable
	case dbn.Schema_Cmbp1, dbn.Schema_Tcbbo:
		return cmbp1Table
	case dbn.Schema_Cbbo1S, dbn.Schema_Cbbo1M:
		return cbboTable
	case dbn.Schema_Ohlcv1S, dbn.Schema_Ohlcv1M, dbn.Schema_Ohlcv1H, dbn.Schema_Ohlcv1D, dbn.Schema_OhlcvEod:
		return ohlcvTable
	case dbn.Schema_Status:
		return statusTable
	case dbn.Schema_Imbalance:
		return imbalanceTable
	case dbn.Schema_Statistics:
		if version < dbn.HeaderVersion3 {
			return statV1Table
		}
		return statTable
	case dbn.Schema_Definition:
		switch version {
		case dbn.HeaderVersion1:
			return definitionV1Table
		case dbn.HeaderVersion2:
			return definitionV2Table
		}
		return definitionTable
	default:
		return nil
	}
}

// decodeConsolidated returns a decoder of the scanner's current record as a
// consolidated record, which must have one of rtypes. The library reads the
// four consolidated record types with one struct, so the generic decoder
// takes only the first of them.
func decodeConsolidated(rtypes ...dbn.RType) func(*dbn.DbnScanner) (*dbn.Cmbp1Msg, error) {
	return func(scanner *dbn.DbnScanner) (*dbn.Cmbp1Msg, error) {
		header, err := scanner.GetLastHeader()
		if err != nil {
			return nil, err
		}
		if !slices.Contains(rtypes, header.RType) {
			return nil, fmt.Errorf("expected a record of type %v, but found %s", rtypes, header.RType)
		}
		raw := scanner.GetLastRecord()
		if size := scanner.GetLastSize(); size < len(raw) {
			raw = raw[:size]
		}
		record := &dbn.Cmbp1Msg{}
		if err := record.Fill_Raw(raw); err != nil {
			return nil, err
		}
		return record, nil
	}
}

///////////////////////////////////////////////////////////////////////////////

var mboTable = func() *recordTable[dbn.MboMsg] {
	type R = dbn.MboMsg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "MboMsg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  dbn.DbnScannerDecode[R],
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colChar("action", func(r *R) byte { return r.Action }),
				colChar("side", func(r *R) byte { return r.Side }),
				colPx("price", func(r *R) int64 { return r.Price }),
				colU32("size", func(r *R) uint32 { return r.Size }),
				colU8("channel_id", func(r *R) uint8 { return r.ChannelID }),
				colU64("order_id", func(r *R) uint64 { return r.OrderID }),
				colU8("flags", func(r *R) uint8 { return r.Flags }),
				colI32("ts_in_delta", func(r *R) int32 { return r.TsInDelta }),
				colU32("sequence", func(r *R) uint32 { return r.Sequence }),
			},
		),
	}
}()

var tradeTable = func() *recordTable[dbn.Mbp0Msg] {
	type R = dbn.Mbp0Msg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "TradeMsg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  dbn.DbnScannerDecode[R],
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colChar("action", func(r *R) byte { return r.Action }),
				colChar("side", func(r *R) byte { return r.Side }),
				colU8("depth", func(r *R) uint8 { return r.Depth }),
				colPx("price", func(r *R) int64 { return r.Price }),
				colU32("size", func(r *R) uint32 { return r.Size }),
				colU8("flags", func(r *R) uint8 { return r.Flags }),
				colI32("ts_in_delta", func(r *R) int32 { return r.TsInDelta }),
				colU32("sequence", func(r *R) uint32 { return r.Sequence }),
			},
		),
	}
}()

var mbp1Table = func() *recordTable[dbn.Mbp1Msg] {
	type R = dbn.Mbp1Msg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "Mbp1Msg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  dbn.DbnScannerDecode[R],
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colChar("action", func(r *R) byte { return r.Action }),
				colChar("side", func(r *R) byte { return r.Side }),
				colU8("depth", func(r *R) uint8 { return r.Depth }),
				colPx("price", func(r *R) int64 { return r.Price }),
				colU32("size", func(r *R) uint32 { return r.Size }),
				colU8("flags", func(r *R) uint8 { return r.Flags }),
				colI32("ts_in_delta", func(r *R) int32 { return r.TsInDelta }),
				colU32("sequence", func(r *R) uint32 { return r.Sequence }),
			},
			levelColumns(0, func(r *R) *dbn.BidAskPair { return &r.Level }),
		),
	}
}()

var mbp10Table = func() *recordTable[dbn.Mbp10Msg] {
	type R = dbn.Mbp10Msg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	columns := joinColumns(
		[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
		headerColumns(header),
		[]column[R]{
			colChar("action", func(r *R) byte { return r.Action }),
			colChar("side", func(r *R) byte { return r.Side }),
			colU8("depth", func(r *R) uint8 { return r.Depth }),
			colPx("price", func(r *R) int64 { return r.Price }),
			colU32("size", func(r *R) uint32 { return r.Size }),
			colU8("flags", func(r *R) uint8 { return r.Flags }),
			colI32("ts_in_delta", func(r *R) int32 { return r.TsInDelta }),
			colU32("sequence", func(r *R) uint32 { return r.Sequence }),
		},
	)
	for i := range len(R{}.Levels) {
		columns = append(columns, levelColumns(i, func(r *R) *dbn.BidAskPair { return &r.Levels[i] })...)
	}
	return &recordTable[R]{
		name:    "Mbp10Msg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  dbn.DbnScannerDecode[R],
		columns: columns,
	}
}()

var bboTable = func() *recordTable[dbn.BboMsg] {
	type R = dbn.BboMsg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "BboMsg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  dbn.DbnScannerDecode[R],
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colChar("side", func(r *R) byte { return r.Side }),
				colPx("price", func(r *R) int64 { return r.Price }),
				colU32("size", func(r *R) uint32 { return r.Size }),
				colU8("flags", func(r *R) uint8 { return r.Flags }),
				colU32("sequence", func(r *R) uint32 { return r.Sequence }),
			},
			levelColumns(0, func(r *R) *dbn.BidAskPair { return &r.Level }),
		),
	}
}()

var cmbp1Table = func() *recordTable[dbn.Cmbp1Msg] {
	type R = dbn.Cmbp1Msg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "Cmbp1Msg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  decodeConsolidated(dbn.RType_Cmbp1, dbn.RType_Tcbbo),
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colChar("action", func(r *R) byte { return r.Action }),
				colChar("side", func(r *R) byte { return r.Side }),
				colPx("price", func(r *R) int64 { return r.Price }),
				colU32("size", func(r *R) uint32 { return r.Size }),
				colU8("flags", func(r *R) uint8 { return r.Flags }),
				colI32("ts_in_delta", func(r *R) int32 { return r.TsInDelta }),
			},
			consolidatedLevelColumns(func(r *R) *dbn.ConsolidatedBidAskPair { return &r.Level }),
		),
	}
}()

// cbboTable is the consolidated best bid and offer sampled at an interval
// (cbbo-1s, cbbo-1m). Its record has no action and no ts_in_delta: those
// bytes of the layout it shares with cmbp-1 are reserved.
var cbboTable = func() *recordTable[dbn.Cmbp1Msg] {
	type R = dbn.Cmbp1Msg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "CbboMsg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  decodeConsolidated(dbn.RType_Cbbo1S, dbn.RType_Cbbo1M),
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colChar("side", func(r *R) byte { return r.Side }),
				colPx("price", func(r *R) int64 { return r.Price }),
				colU32("size", func(r *R) uint32 { return r.Size }),
				colU8("flags", func(r *R) uint8 { return r.Flags }),
			},
			consolidatedLevelColumns(func(r *R) *dbn.ConsolidatedBidAskPair { return &r.Level }),
		),
	}
}()

var ohlcvTable = func() *recordTable[dbn.OhlcvMsg] {
	type R = dbn.OhlcvMsg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "OhlcvMsg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.Header.TsEvent },
		decode:  dbn.DbnScannerDecode[R],
		columns: joinColumns(
			headerColumns(header),
			[]column[R]{
				colPx("open", func(r *R) int64 { return r.Open }),
				colPx("high", func(r *R) int64 { return r.High }),
				colPx("low", func(r *R) int64 { return r.Low }),
				colPx("close", func(r *R) int64 { return r.Close }),
				colU64("volume", func(r *R) uint64 { return r.Volume }),
			},
		),
	}
}()

var statusTable = func() *recordTable[dbn.StatusMsg] {
	type R = dbn.StatusMsg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "StatusMsg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  dbn.DbnScannerDecode[R],
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colU16("action", func(r *R) uint16 { return r.Action }),
				colU16("reason", func(r *R) uint16 { return r.Reason }),
				colU16("trading_event", func(r *R) uint16 { return r.TradingEvent }),
				colChar("is_trading", func(r *R) byte { return r.IsTrading }),
				colChar("is_quoting", func(r *R) byte { return r.IsQuoting }),
				colChar("is_short_sell_restricted", func(r *R) byte { return r.IsShortSellRestricted }),
			},
		),
	}
}()

var imbalanceTable = func() *recordTable[dbn.ImbalanceMsg] {
	type R = dbn.ImbalanceMsg
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "ImbalanceMsg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  dbn.DbnScannerDecode[R],
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colPx("ref_price", func(r *R) int64 { return r.RefPrice }),
				colTs("auction_time", func(r *R) uint64 { return r.AuctionTime }),
				colPx("cont_book_clr_price", func(r *R) int64 { return r.ContBookClrPrice }),
				colPx("auct_interest_clr_price", func(r *R) int64 { return r.AuctInterestClrPrice }),
				colPx("ssr_filling_price", func(r *R) int64 { return r.SsrFillingPrice }),
				colPx("ind_match_price", func(r *R) int64 { return r.IndMatchPrice }),
				colPx("upper_collar", func(r *R) int64 { return r.UpperCollar }),
				colPx("lower_collar", func(r *R) int64 { return r.LowerCollar }),
				colU32("paired_qty", func(r *R) uint32 { return r.PairedQty }),
				colU32("total_imbalance_qty", func(r *R) uint32 { return r.TotalImbalanceQty }),
				colU32("market_imbalance_qty", func(r *R) uint32 { return r.MarketImbalanceQty }),
				// Unsigned upstream, and on the wire.
				colU32("unpaired_qty", func(r *R) uint32 { return uint32(r.UnpairedQty) }),
				colChar("auction_type", func(r *R) byte { return r.AuctionType }),
				colChar("side", func(r *R) byte { return r.Side }),
				colU8("auction_status", func(r *R) uint8 { return r.AuctionStatus }),
				colU8("freeze_status", func(r *R) uint8 { return r.FreezeStatus }),
				colU8("num_extensions", func(r *R) uint8 { return r.NumExtensions }),
				colChar("unpaired_side", func(r *R) byte { return r.UnpairedSide }),
				colChar("significant_imbalance", func(r *R) byte { return r.SignificantImbalance }),
			},
		),
	}
}()

// statTable is statistics in DBN version 3, whose quantity is 64 bits. It
// also reads the records of older versions, upgraded.
var statTable = func() *recordTable[dbn.StatMsgV3] {
	type R = dbn.StatMsgV3
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "StatMsg",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  func(scanner *dbn.DbnScanner) (*R, error) { return scanner.DecodeStatMsg() },
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colTs("ts_ref", func(r *R) uint64 { return r.TsRef }),
				colPx("price", func(r *R) int64 { return r.Price }),
				colI64("quantity", func(r *R) int64 { return r.Quantity }),
				colU32("sequence", func(r *R) uint32 { return r.Sequence }),
				colI32("ts_in_delta", func(r *R) int32 { return r.TsInDelta }),
				colU16("stat_type", func(r *R) uint16 { return r.StatType }),
				colU16("channel_id", func(r *R) uint16 { return r.ChannelID }),
				colU8("update_action", func(r *R) uint8 { return r.UpdateAction }),
				colU8("stat_flags", func(r *R) uint8 { return r.StatFlags }),
			},
		),
	}
}()

// statV1Table is statistics in DBN versions 1 and 2, which share a layout
// whose quantity is 32 bits.
var statV1Table = func() *recordTable[dbn.StatMsgV2] {
	type R = dbn.StatMsgV2
	header := func(r *R) *dbn.RHeader { return &r.Header }
	return &recordTable[R]{
		name:    "StatMsgV1",
		header:  header,
		indexTs: func(r *R) uint64 { return r.TsRecv },
		decode:  dbn.DbnScannerDecode[R],
		columns: joinColumns(
			[]column[R]{colTs("ts_recv", func(r *R) uint64 { return r.TsRecv })},
			headerColumns(header),
			[]column[R]{
				colTs("ts_ref", func(r *R) uint64 { return r.TsRef }),
				colPx("price", func(r *R) int64 { return r.Price }),
				colI32("quantity", func(r *R) int32 { return r.Quantity }),
				colU32("sequence", func(r *R) uint32 { return r.Sequence }),
				colI32("ts_in_delta", func(r *R) int32 { return r.TsInDelta }),
				colU16("stat_type", func(r *R) uint16 { return r.StatType }),
				colU16("channel_id", func(r *R) uint16 { return r.ChannelID }),
				colU8("update_action", func(r *R) uint8 { return r.UpdateAction }),
				colU8("stat_flags", func(r *R) uint8 { return r.StatFlags }),
			},
		),
	}
}()
