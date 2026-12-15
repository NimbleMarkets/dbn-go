// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"encoding/binary"
	"testing"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// statV2Record returns the 64 bytes of a statistics record in the layout of
// DBN versions 1 and 2, whose quantity is 32 bits.
func statV2Record(quantity int32) []byte {
	raw := make([]byte, dbn.StatMsgV2_Size)
	raw[0] = dbn.StatMsgV2_Size / 4
	raw[1] = byte(dbn.RType_Statistics)
	binary.LittleEndian.PutUint32(raw[dbn.RHeader_Size+24:], uint32(quantity))
	return raw
}

// A statistic with no quantity says so with the largest value its quantity
// holds, which is a different number in the 32 bits of DBN versions 1 and 2
// than in the 64 bits of version 3. Upgrading the record upgrades that value,
// as upstream does: left as it was, it reads as a quantity of 2147483647.
func TestUpgradedStatisticKeepsItsQuantityUndefined(t *testing.T) {
	for _, tt := range []struct {
		name     string
		quantity int32
		want     int64
	}{
		{"undefined", dbn.StatMsgV2_UNDEF_STAT_QUANTITY, dbn.StatMsgV3_UNDEF_STAT_QUANTITY},
		{"one below undefined", dbn.StatMsgV2_UNDEF_STAT_QUANTITY - 1, int64(dbn.StatMsgV2_UNDEF_STAT_QUANTITY) - 1},
		{"positive", 12345, 12345},
		{"zero", 0, 0},
		{"negative", -7, -7},
	} {
		for _, version := range []uint8{dbn.HeaderVersion1, dbn.HeaderVersion2} {
			raw := statV2Record(tt.quantity)

			msg, err := dbn.DecodeStatMsg(&dbn.Metadata{VersionNum: version}, raw)
			if err != nil {
				t.Fatalf("%s, version %d: DecodeStatMsg: %v", tt.name, version, err)
			}
			if msg.Quantity != tt.want {
				t.Errorf("%s, version %d: DecodeStatMsg gave quantity %d, want %d", tt.name, version, msg.Quantity, tt.want)
			}

			upgraded, err := dbn.UpgradeRecordToV3(nil, raw, version)
			if err != nil {
				t.Fatalf("%s, version %d: UpgradeRecordToV3: %v", tt.name, version, err)
			}
			if got := int64(binary.LittleEndian.Uint64(upgraded[dbn.RHeader_Size+24:])); got != tt.want {
				t.Errorf("%s, version %d: UpgradeRecordToV3 gave quantity %d, want %d", tt.name, version, got, tt.want)
			}
		}
	}
}

// The statistics samples of versions 1 and 2 have no quantity in either
// record, and say so in version 3's terms once read.
func TestStatisticsSamplesOfOlderVersionsHaveNoQuantity(t *testing.T) {
	for _, file := range []string{"test_data.statistics.v1.dbn.zst", "test_data.statistics.v2.dbn.zst"} {
		reader, closer, err := dbn.MakeCompressedReader("./tests/data/"+file, false)
		if err != nil {
			t.Fatal(err)
		}
		scanner := dbn.NewDbnScanner(reader)
		records := 0
		for scanner.Next() {
			msg, err := scanner.DecodeStatMsg()
			if err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			records++
			if msg.Quantity != dbn.StatMsgV3_UNDEF_STAT_QUANTITY {
				t.Errorf("%s: quantity %d, want the undefined quantity of version 3", file, msg.Quantity)
			}
		}
		closer.Close()
		if records == 0 {
			t.Errorf("%s gave no records", file)
		}
	}
}
