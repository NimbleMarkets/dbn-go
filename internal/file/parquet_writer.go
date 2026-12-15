// Copyright (c) 2025 Neomantra Corp

package file

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/NimbleMarkets/dbn-go"
	pqschema "github.com/apache/arrow-go/v18/parquet/schema"
	"github.com/klauspost/compress/zstd"
)

// The Parquet files written here have the layout of those Databento's own
// tools write: the Parquet encoder of its DBN library, as its Python client's
// DBNStore.to_parquet uses it. For each schema that means
//
//   - the columns of the schema's record in upstream's order, which starts
//     with ts_recv (ts_event for a record without one), then a ts_out column
//     when the stream has one, then the symbol;
//   - timestamps as UTC nanoseconds, null when undefined;
//   - prices as 64-bit floats, null when undefined;
//   - every other column required, with a character as a one-character
//     string;
//   - Zstandard compression;
//   - the DBN metadata as JSON under the key "databento:metadata".
//
// What is not reproduced is the Arrow schema that upstream's writer also
// embeds (the "ARROW:schema" key), which repeats the Parquet schema, and the
// "pandas" key the Python client adds.

// ParquetWriterVersion identifies the Parquet layout this package writes.
// Increment it whenever the same DBN input would produce different Parquet
// output (a column added, removed, moved, retyped, or encoded differently),
// so that callers which keep the source DBN can tell their Parquet files are
// stale and rebuild them. Files written through v0.11.0 carry no version.
//
// Version 2 is upstream's layout, as described above. Version 1 had ts_event
// first and ts_recv last, every column optional, an empty symbol for an
// unmapped instrument, Snappy compression, and no metadata.
const ParquetWriterVersion = 2

// ParquetOption changes how a DBN stream is written as Parquet.
type ParquetOption func(*parquetConfig)

type parquetConfig struct {
	upgrade   bool
	batchRows int // rows buffered before they are written
	groupRows int // rows in a row group
}

// ParquetUpgradeToV3 writes the records of an older DBN version with the
// columns of version 3, and metadata that says version 3. Without it a file
// has the columns of its own version, as the Python client writes it, so that
// statistics of version 1 or 2 have a 32-bit quantity and those of version 3
// a 64-bit one. A caller that reads files of several versions as one table
// wants them alike.
func ParquetUpgradeToV3() ParquetOption {
	return func(c *parquetConfig) { c.upgrade = true }
}

func newParquetConfig(opts []ParquetOption) parquetConfig {
	var cfg parquetConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

// WriteDbnFileAsParquet converts a DBN file into a Parquet file at destFile.
func WriteDbnFileAsParquet(sourceFile string, forceZstdInput bool, destFile string, opts ...ParquetOption) error {
	dbnFile, dbnCloser, err := dbn.MakeCompressedReader(sourceFile, forceZstdInput)
	if err != nil {
		return err
	}
	defer dbnCloser.Close()

	source, err := openParquetSource(dbnFile, newParquetConfig(opts))
	if err != nil {
		return err
	}

	outfile, outfileCloser, err := dbn.MakeCompressedWriter(destFile, false)
	if err != nil {
		return fmt.Errorf("failed to create writer %w", err)
	}
	defer outfileCloser()

	return source.writeTo(outfile)
}

// WriteDbnFileToParquetWriter converts a DBN file into Parquet format written to outfile.
func WriteDbnFileToParquetWriter(sourceFile string, forceZstdInput bool, outfile io.Writer, opts ...ParquetOption) error {
	dbnFile, dbnCloser, err := dbn.MakeCompressedReader(sourceFile, forceZstdInput)
	if err != nil {
		return err
	}
	defer dbnCloser.Close()

	return writeDbnReaderAsParquet(dbnFile, outfile, newParquetConfig(opts))
}

// WriteDbnReaderToParquetWriter converts the DBN stream in dbnReader into
// Parquet format written to outfile. Set zstdInput when the stream is
// zstd-compressed.
func WriteDbnReaderToParquetWriter(dbnReader io.Reader, zstdInput bool, outfile io.Writer, opts ...ParquetOption) error {
	if zstdInput {
		zr, err := zstd.NewReader(dbnReader)
		if err != nil {
			return err
		}
		defer zr.Close()
		dbnReader = zr
	}
	return writeDbnReaderAsParquet(dbnReader, outfile, newParquetConfig(opts))
}

func writeDbnReaderAsParquet(dbnReader io.Reader, outfile io.Writer, cfg parquetConfig) error {
	source, err := openParquetSource(dbnReader, cfg)
	if err != nil {
		return err
	}
	return source.writeTo(outfile)
}

// ParquetGroupNodeForDbnSchema returns the Parquet schema of the file written
// for a DBN schema in DBN version 3, without a ts_out column, or nil when the
// DBN schema has no converter. It is the schema of every file written with
// ParquetUpgradeToV3.
func ParquetGroupNodeForDbnSchema(dbnSchema dbn.Schema) *pqschema.GroupNode {
	rows := rowSourceFor(dbnSchema, dbn.HeaderVersion3)
	if rows == nil {
		return nil
	}
	return parquetGroupNode(parquetFields(rows.fields(), false))
}

///////////////////////////////////////////////////////////////////////////////

// parquetSource is a DBN stream whose metadata has been read and that can be
// written as Parquet. Opening it first means a stream that cannot be
// converted is refused before any output is created.
type parquetSource struct {
	scanner  *dbn.DbnScanner
	metadata *dbn.Metadata
	symbols  *dbn.TsSymbolMap
	rows     rowSource
	version  uint8 // the DBN version whose columns are written
	cfg      parquetConfig
}

func openParquetSource(dbnReader io.Reader, cfg parquetConfig) (*parquetSource, error) {
	scanner := dbn.NewDbnScanner(dbnReader)
	metadata, err := scanner.Metadata()
	if err != nil {
		return nil, fmt.Errorf("failed to read metadata %w", err)
	}

	version := metadata.VersionNum
	if cfg.upgrade {
		version = dbn.HeaderVersion3
	}
	rows := rowSourceFor(metadata.Schema, version)
	if rows == nil {
		return nil, fmt.Errorf("no converter for schema %s", metadata.Schema.String())
	}

	symbols := dbn.NewTsSymbolMap()
	if err := symbols.FillFromMetadata(metadata); err != nil {
		return nil, fmt.Errorf("failed to fill symbol map: %w", err)
	}
	return &parquetSource{scanner: scanner, metadata: metadata, symbols: symbols, rows: rows, version: version, cfg: cfg}, nil
}

func (p *parquetSource) writeTo(outfile io.Writer) error {
	tsOut := p.metadata.TsOut != 0
	fields := parquetFields(p.rows.fields(), tsOut)
	sink, err := newParquetSink(outfile, fields, metadataJSON(p.metadata, p.version), p.cfg)
	if err != nil {
		return err
	}
	return errors.Join(p.writeRows(sink, tsOut), sink.Close())
}

func (p *parquetSource) writeRows(sink *parquetSink, tsOut bool) error {
	for p.scanner.Next() {
		indexTs, instrumentID, err := p.rows.appendScanned(p.scanner, sink)
		if err != nil {
			return err
		}
		if tsOut {
			// The gateway's send time is the last eight bytes of the record.
			record := p.scanner.GetLastRecord()[:p.scanner.GetLastSize()]
			sink.put(binary.LittleEndian.Uint64(record[len(record)-8:]))
		}
		sink.putSymbol(p.symbols.GetForTs(indexTs, instrumentID))
		if err := sink.endRow(); err != nil {
			return err
		}
	}
	if err := p.scanner.Error(); err != nil && err != io.EOF {
		return err
	}
	return nil
}
