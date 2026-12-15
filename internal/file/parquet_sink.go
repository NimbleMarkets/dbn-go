// Copyright (c) 2026 Neomantra Corp

package file

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"unicode/utf8"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	pqfile "github.com/apache/arrow-go/v18/parquet/file"
	"github.com/apache/arrow-go/v18/parquet/metadata"
	pqschema "github.com/apache/arrow-go/v18/parquet/schema"
)

// colKind is the kind of values a Parquet column holds. Each is one of the
// Arrow types upstream gives a record's field, and has the Parquet type that
// arrow-rs writes that Arrow type as.
type colKind uint8

const (
	kindU8     colKind = iota // unsigned 8-bit, in an annotated INT32
	kindU16                   // unsigned 16-bit, in an annotated INT32
	kindU32                   // unsigned 32-bit, in an annotated INT32
	kindU64                   // unsigned 64-bit, in an annotated INT64
	kindI8                    // signed 8-bit, in an annotated INT32
	kindI16                   // signed 16-bit, in an annotated INT32
	kindI32                   // INT32
	kindI64                   // INT64
	kindTs                    // UTC nanoseconds since the epoch; null when above the largest signed value
	kindPx                    // a fixed-point price as a DOUBLE; null when undefined
	kindChar                  // one ASCII character as a string; empty for a zero or non-ASCII byte
	kindStr                   // a fixed-length, zero-terminated string
	kindSymbol                // the record's symbol; null when it has none
)

var colKindNames = [...]string{"u8", "u16", "u32", "u64", "i8", "i16", "i32", "i64", "ts", "px", "char", "str", "symbol"}

func (k colKind) String() string { return colKindNames[k] }

// nullable reports whether a column of the kind can hold a null.
func (k colKind) nullable() bool {
	return k == kindTs || k == kindPx || k == kindSymbol
}

// field is one column of a Parquet file: its name and kind.
type field struct {
	name string
	kind colKind
}

// parquetFields returns the columns of a file for a record's columns: the
// record's, then ts_out when the stream has it, then the symbol.
func parquetFields(record []field, tsOut bool) []field {
	fields := append([]field(nil), record...)
	if tsOut {
		fields = append(fields, field{"ts_out", kindTs})
	}
	return append(fields, field{"symbol", kindSymbol})
}

// parquetGroupNode returns the Parquet schema of fields.
func parquetGroupNode(fields []field) *pqschema.GroupNode {
	nodes := make(pqschema.FieldList, len(fields))
	for i, f := range fields {
		repetition := parquet.Repetitions.Required
		if f.kind.nullable() {
			repetition = parquet.Repetitions.Optional
		}
		var logical pqschema.LogicalType = pqschema.NoLogicalType{}
		physical := parquet.Types.Int32
		switch f.kind {
		case kindU8:
			logical = pqschema.NewIntLogicalType(8, false)
		case kindU16:
			logical = pqschema.NewIntLogicalType(16, false)
		case kindU32:
			logical = pqschema.NewIntLogicalType(32, false)
		case kindU64:
			physical, logical = parquet.Types.Int64, pqschema.NewIntLogicalType(64, false)
		case kindI8:
			logical = pqschema.NewIntLogicalType(8, true)
		case kindI16:
			logical = pqschema.NewIntLogicalType(16, true)
		case kindI32:
		case kindI64:
			physical = parquet.Types.Int64
		case kindTs:
			physical, logical = parquet.Types.Int64, pqschema.NewTimestampLogicalType(true, pqschema.TimeUnitNanos)
		case kindPx:
			physical = parquet.Types.Double
		case kindChar, kindStr, kindSymbol:
			physical, logical = parquet.Types.ByteArray, pqschema.StringLogicalType{}
		}
		nodes[i] = pqschema.MustPrimitive(pqschema.NewPrimitiveNodeLogical(f.name, repetition, logical, physical, 0, -1))
	}
	return pqschema.MustGroup(pqschema.NewGroupNode("schema", parquet.Repetitions.Required, nodes, -1))
}

const (
	// Upstream writes its rows in batches of this many, into row groups of up
	// to that many (the default of arrow-rs).
	defaultParquetBatchRows = 65_536
	defaultParquetGroupRows = 1_048_576

	// metadataKey is the key upstream stores the DBN metadata under, as JSON.
	metadataKey = "databento:metadata"

	// parquetZstdLevel is the level upstream compresses at, Zstandard's default.
	parquetZstdLevel = 3
)

// charBytes is the value of a character column for each byte: the byte for an
// ASCII character, and nothing for zero and for a byte that is not ASCII.
var charBytes = func() (table [256]parquet.ByteArray) {
	for b := range table {
		table[b] = parquet.ByteArray{}
		if b != 0 && b < utf8.RuneSelf {
			table[b] = parquet.ByteArray{byte(b)}
		}
	}
	return table
}()

// colBuffer holds the values of one column that are waiting to be written.
// Only the slice of the column's physical type is used. A nullable column has
// a definition level for each row and a value for each row that is not null.
type colBuffer struct {
	i32  []int32
	i64  []int64
	f64  []float64
	strs []parquet.ByteArray
	defs []int16
}

// parquetSink writes rows to a Parquet file. A row is given a column at a
// time, in the order of the fields, and ended with endRow.
type parquetSink struct {
	writer *pqfile.Writer
	group  pqfile.BufferedRowGroupWriter // the open row group, or nil
	fields []field
	cols   []colBuffer
	next   int // the column the next value belongs to

	rows      int // rows buffered
	groupRows int // rows written to the open row group
	batchSize int
	groupSize int

	symbols map[string]parquet.ByteArray
}

// newParquetSink starts a Parquet file of fields on out. A metadataJSON that
// is not empty is stored in the file under upstream's key.
func newParquetSink(out io.Writer, fields []field, metadataJSON string, cfg parquetConfig) (*parquetSink, error) {
	props := parquet.NewWriterProperties(
		parquet.WithVersion(parquet.V2_LATEST),
		parquet.WithCompression(compress.Codecs.Zstd),
		parquet.WithCompressionLevel(parquetZstdLevel))

	// Arrow closes sinks implementing io.Closer. The caller owns out.
	options := []pqfile.WriteOption{pqfile.WithWriterProps(props)}
	if metadataJSON != "" {
		kv := metadata.NewKeyValueMetadata()
		if err := kv.Append(metadataKey, metadataJSON); err != nil {
			return nil, err
		}
		options = append(options, pqfile.WithWriteMetadata(kv))
	}
	writer, err := pqfile.NewParquetWriterWithError(struct{ io.Writer }{out}, parquetGroupNode(fields), options...)
	if err != nil {
		return nil, err
	}

	sink := &parquetSink{
		writer:    writer,
		fields:    fields,
		cols:      make([]colBuffer, len(fields)),
		batchSize: cfg.batchRows,
		groupSize: cfg.groupRows,
		symbols:   map[string]parquet.ByteArray{},
	}
	if sink.batchSize <= 0 {
		sink.batchSize = defaultParquetBatchRows
	}
	if sink.groupSize <= 0 {
		sink.groupSize = defaultParquetGroupRows
	}
	return sink, nil
}

// put gives the next column of the row its value, as the bits of an unsigned
// 64-bit integer: a narrower or signed integer converted to it, a timestamp,
// a price, or a character.
func (s *parquetSink) put(v uint64) {
	col := &s.cols[s.next]
	switch s.fields[s.next].kind {
	case kindU8, kindU16, kindU32, kindI8, kindI16, kindI32:
		col.i32 = append(col.i32, int32(v))
	case kindU64, kindI64:
		col.i64 = append(col.i64, int64(v))
	case kindTs:
		if v > math.MaxInt64 {
			col.defs = append(col.defs, 0)
		} else {
			col.defs = append(col.defs, 1)
			col.i64 = append(col.i64, int64(v))
		}
	case kindPx:
		if int64(v) == dbn.UNDEF_PRICE {
			col.defs = append(col.defs, 0)
		} else {
			col.defs = append(col.defs, 1)
			col.f64 = append(col.f64, dbn.Fixed9ToFloat64(int64(v)))
		}
	case kindChar:
		col.strs = append(col.strs, charBytes[byte(v)])
	default:
		panic(fmt.Sprintf("parquet column %s is a %s, not a number", s.fields[s.next].name, s.fields[s.next].kind))
	}
	s.next++
}

// putString gives the next column of the row the string in a fixed-length,
// zero-terminated field. As upstream has it, a field with no terminator, or
// one that is not UTF-8, is an empty string.
func (s *parquetSink) putString(fixed []byte) {
	if s.fields[s.next].kind != kindStr {
		panic(fmt.Sprintf("parquet column %s is a %s, not a string", s.fields[s.next].name, s.fields[s.next].kind))
	}
	value := parquet.ByteArray{}
	if end := bytes.IndexByte(fixed, 0); end > 0 && utf8.Valid(fixed[:end]) {
		value = bytes.Clone(fixed[:end]) // the caller reuses its record
	}
	s.cols[s.next].strs = append(s.cols[s.next].strs, value)
	s.next++
}

// putSymbol gives the next column of the row, which is the symbol column, the
// record's symbol. An empty symbol means the record has none, and is a null.
func (s *parquetSink) putSymbol(symbol string) {
	if s.fields[s.next].kind != kindSymbol {
		panic(fmt.Sprintf("parquet column %s is a %s, not the symbol", s.fields[s.next].name, s.fields[s.next].kind))
	}
	col := &s.cols[s.next]
	if symbol == "" {
		col.defs = append(col.defs, 0)
	} else {
		value, ok := s.symbols[symbol]
		if !ok {
			value = parquet.ByteArray(symbol)
			s.symbols[symbol] = value
		}
		col.defs = append(col.defs, 1)
		col.strs = append(col.strs, value)
	}
	s.next++
}

// endRow ends the row whose columns have been given, and writes the buffered
// rows when there is a batch of them.
func (s *parquetSink) endRow() error {
	if s.next != len(s.fields) {
		return fmt.Errorf("parquet row has %d of %d columns", s.next, len(s.fields))
	}
	s.next = 0
	s.rows++
	if s.rows >= s.batchSize || s.groupRows+s.rows >= s.groupSize {
		return s.flush()
	}
	return nil
}

// flush writes the buffered rows to the open row group, and closes the row
// group when it is full.
func (s *parquetSink) flush() error {
	if s.rows == 0 {
		return nil
	}
	if s.group == nil {
		group, err := s.writer.AppendBufferedRowGroupChecked()
		if err != nil {
			return fmt.Errorf("failed to append row group: %w", err)
		}
		s.group = group
	}
	for i := range s.cols {
		if err := s.writeColumn(i); err != nil {
			return fmt.Errorf("failed writing parquet column %s: %w", s.fields[i].name, err)
		}
	}
	s.groupRows += s.rows
	s.rows = 0
	if s.groupRows >= s.groupSize {
		return s.closeGroup()
	}
	return nil
}

func (s *parquetSink) writeColumn(i int) error {
	col := &s.cols[i]
	writer, err := s.group.Column(i)
	if err != nil {
		return err
	}
	// A required column has no definition levels.
	var defs []int16
	if s.fields[i].kind.nullable() {
		defs = col.defs
	}
	switch writer := writer.(type) {
	case *pqfile.Int32ColumnChunkWriter:
		_, err = writer.WriteBatch(col.i32, defs, nil)
	case *pqfile.Int64ColumnChunkWriter:
		_, err = writer.WriteBatch(col.i64, defs, nil)
	case *pqfile.Float64ColumnChunkWriter:
		_, err = writer.WriteBatch(col.f64, defs, nil)
	case *pqfile.ByteArrayColumnChunkWriter:
		_, err = writer.WriteBatch(col.strs, defs, nil)
	default:
		err = fmt.Errorf("unexpected writer type %T", writer)
	}
	col.i32, col.i64, col.f64, col.defs = col.i32[:0], col.i64[:0], col.f64[:0], col.defs[:0]
	clear(col.strs) // let go of the strings
	col.strs = col.strs[:0]
	return err
}

func (s *parquetSink) closeGroup() error {
	if s.group == nil {
		return nil
	}
	err := s.group.Close()
	s.group, s.groupRows = nil, 0
	return err
}

// Close writes the rows still buffered and ends the file. It does not close
// the writer the sink was given.
func (s *parquetSink) Close() error {
	return errors.Join(s.flush(), s.closeGroup(), s.writer.Close())
}
