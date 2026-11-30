// Copyright (c) 2026 Neomantra Corp

package file

import (
	"testing"

	pqschema "github.com/apache/arrow-go/v18/parquet/schema"
)

// Every record's sequence number is a uint32. A narrower Parquet type makes
// readers wrap or reject sequence numbers above its range.
func TestParquetSequenceColumnsAreUint32(t *testing.T) {
	want := pqschema.NewIntLogicalType(32, false)
	for name, node := range map[string]*pqschema.GroupNode{
		"trades":     ParquetGroupNode_Mbp0Msg(),
		"mbp-1":      ParquetGroupNode_Mbp1Msg(),
		"mbp-10":     ParquetGroupNode_Mbp10Msg(),
		"bbo":        ParquetGroupNode_BboMsg(),
		"cmbp-1":     ParquetGroupNode_Cmbp1Msg(),
		"statistics": ParquetGroupNode_StatMsg(),
		"status":     ParquetGroupNode_StatusMsg(),
		"imbalance":  ParquetGroupNode_ImbalanceMsg(),
	} {
		i := node.FieldIndexByName("sequence")
		if i < 0 {
			continue // the schema has no sequence column
		}
		if got := node.Field(i).LogicalType(); !got.Equals(want) {
			t.Errorf("%s: sequence column is %s, want %s", name, got, want)
		}
	}
}
