// Copyright (c) 2025 Neomantra Corp

package file

import (
	"errors"
	"fmt"
	"io"

	"github.com/NimbleMarkets/dbn-go"
	dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	pqfile "github.com/apache/arrow-go/v18/parquet/file"
	pqschema "github.com/apache/arrow-go/v18/parquet/schema"
)

func WritePublishersAsParquet(publishers []dbn_hist.PublisherDetail, forceZstdInput bool, destFile string) error {
	// Prepare file for writing
	outfile, outfileCloser, err := dbn.MakeCompressedWriter(destFile, false)
	if err != nil {
		return fmt.Errorf("failed to create writer %w", err)
	}
	defer outfileCloser()

	// Prepare parquet writer
	pwProperties := parquet.NewWriterProperties(
		parquet.WithVersion(parquet.V2_LATEST),
		parquet.WithCompression(compress.Codecs.Snappy))
	pqGroupNode := ParquetGroupNode_Publisher()
	// Arrow closes sinks implementing io.Closer. The caller owns outfile.
	pw, err := pqfile.NewParquetWriterWithError(struct{ io.Writer }{outfile}, pqGroupNode, pqfile.WithWriterProps(pwProperties))
	if err != nil {
		return err
	}

	// Write the publishers
	rgw, err := pw.AppendBufferedRowGroupChecked()
	if err != nil {
		return fmt.Errorf("failed to append publisher row group: %w", err)
	}
	var errWrite error
	for _, publisher := range publishers {
		if err := ParquetWriteRow_Publisher(rgw, &publisher); err != nil {
			errWrite = fmt.Errorf("failed to write publisher row %w", err)
			break
		}
	}

	// Flush and close the parquet writer
	errClose := rgw.Close()
	return errors.Join(errWrite, errClose, pw.Close())
}

// ParquetGroupNode_Publisher returns the Parquet Schema's Group Node for DBN Publishers.
//
// int32 field_id=-1 publisher_id (Int(bitWidth=16, isSigned=false));
// byte_array field_id=-1 dataset (String);
// byte_array field_id=-1 venue (String);
// optional byte_array field_id=-1 description (String);
func ParquetGroupNode_Publisher() *pqschema.GroupNode {
	return pqschema.MustGroup(pqschema.NewGroupNode("publisher", parquet.Repetitions.Required, pqschema.FieldList{
		pqschema.MustPrimitive(pqschema.NewPrimitiveNodeLogical("publisher_id", parquet.Repetitions.Required, pqschema.NewIntLogicalType(16, false), parquet.Types.Int32, 0, -1)),
		pqschema.MustPrimitive(pqschema.NewPrimitiveNodeConverted("dataset", parquet.Repetitions.Required, parquet.Types.ByteArray, pqschema.ConvertedTypes.UTF8, 0, 0, 0, -1)),
		pqschema.MustPrimitive(pqschema.NewPrimitiveNodeConverted("venue", parquet.Repetitions.Required, parquet.Types.ByteArray, pqschema.ConvertedTypes.UTF8, 0, 0, 0, -1)),
		pqschema.MustPrimitive(pqschema.NewPrimitiveNodeConverted("description", parquet.Repetitions.Optional, parquet.Types.ByteArray, pqschema.ConvertedTypes.UTF8, 0, 0, 0, -1)),
	}, -1))
}

// ParquetWriteRow_Publisher writes a single publisherDetail to the given RowGroupWriter.
func ParquetWriteRow_Publisher(rgw pqfile.BufferedRowGroupWriter, publisher *dbn_hist.PublisherDetail) error {
	if err := writeInt32Column(rgw, 0, int32(publisher.PublisherID)); err != nil {
		return err
	}
	if err := writeByteArrayColumn(rgw, 1, parquet.ByteArray(publisher.Dataset)); err != nil {
		return err
	}
	if err := writeByteArrayColumn(rgw, 2, parquet.ByteArray(publisher.Venue)); err != nil {
		return err
	}
	if err := writeByteArrayColumn(rgw, 3, parquet.ByteArray(publisher.Description)); err != nil {
		return err
	}
	return nil
}

func writeInt32Column(rgw pqfile.BufferedRowGroupWriter, idx int, value int32) error {
	cw, err := rgw.Column(idx)
	if err != nil {
		return fmt.Errorf("failed to get column %d: %w", idx, err)
	}
	writer, ok := cw.(*pqfile.Int32ColumnChunkWriter)
	if !ok {
		return fmt.Errorf("column %d has unexpected writer type %T", idx, cw)
	}
	if _, err := writer.WriteBatch([]int32{value}, []int16{1}, nil); err != nil {
		return fmt.Errorf("failed writing int32 column %d: %w", idx, err)
	}
	return nil
}

func writeByteArrayColumn(rgw pqfile.BufferedRowGroupWriter, idx int, value parquet.ByteArray) error {
	cw, err := rgw.Column(idx)
	if err != nil {
		return fmt.Errorf("failed to get column %d: %w", idx, err)
	}
	writer, ok := cw.(*pqfile.ByteArrayColumnChunkWriter)
	if !ok {
		return fmt.Errorf("column %d has unexpected writer type %T", idx, cw)
	}
	if _, err := writer.WriteBatch([]parquet.ByteArray{value}, []int16{1}, nil); err != nil {
		return fmt.Errorf("failed writing byte-array column %d: %w", idx, err)
	}
	return nil
}
