// Copyright (c) 2026 Neomantra Corp

//go:build !js

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// When there is nothing to chart, the error says why: the file is empty, its
// records are of a kind that is not charted, or the filters matched none of
// them. It names a filter only when that filter was given.
func TestNothingToChartSaysWhy(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		cfg     config
		want    []string
		wantNot []string
	}{
		{
			name:    "a file with no records",
			file:    "test_data.ohlcv-1d.v3.dbn.zst",
			want:    []string{"test_data.ohlcv-1d.v3.dbn.zst", "has no records"},
			wantNot: []string{"--symbol", "--start", "--end", "matched"},
		},
		{
			name:    "records that are not charted",
			file:    "test_data.definition.v3.dbn.zst",
			want:    []string{"test_data.definition.v3.dbn.zst", "none of its 2 records", "definition"},
			wantNot: []string{"--symbol", "--start", "--end", "matched"},
		},
		{
			name:    "a symbol the file does not have",
			file:    "test_data.mbp-1.v3.dbn.zst",
			cfg:     config{Symbols: []string{"NQH1"}},
			want:    []string{"none of the 2 chartable records", "--symbol NQH1", "ESH1"},
			wantNot: []string{"--start", "--end", "--trades", "--instrument-id"},
		},
		{
			name:    "a time range the file does not cover",
			file:    "test_data.mbp-1.v3.dbn.zst",
			cfg:     config{Start: "2030-01-01", End: "2030-01-02"},
			want:    []string{"--start 2030-01-01", "--end 2030-01-02", "from 2020-12-28T13:00:00.006136329Z to 2020-12-28T13:00:00.006246513Z"},
			wantNot: []string{"--symbol", "--trades", "--instrument-id"},
		},
		{
			name:    "an instrument and trades only",
			file:    "test_data.mbp-1.v3.dbn.zst",
			cfg:     config{InstrumentIDs: []uint{7}, TradesOnly: true},
			want:    []string{"--instrument-id 7", "--trades", "ESH1"},
			wantNot: []string{"--symbol", "--start", "--end"},
		},
	}
	for _, tt := range tests {
		cfg := tt.cfg
		cfg.Format = formatFlint
		cfg.Output = filepath.Join(t.TempDir(), "chart.json")
		err := run(cfg, testDataDir+tt.file)
		if err == nil {
			t.Errorf("%s: want an error", tt.name)
			continue
		}
		for _, want := range tt.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error does not say %q: %v", tt.name, want, err)
			}
		}
		for _, wantNot := range tt.wantNot {
			if strings.Contains(err.Error(), wantNot) {
				t.Errorf("%s: error says %q, which was not given: %v", tt.name, wantNot, err)
			}
		}
	}
}
