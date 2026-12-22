// Copyright (c) 2026 Neomantra Corp

package main

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
)

// A download that is only part of what was asked is kept, and the user is
// told. So is one the API warned about and then refused.
func TestDownloadRangeSaysWhatTheAPISaid(t *testing.T) {
	const warning = "no data for part of the range asked for"
	refused := errors.New("HTTP 422")
	for _, tt := range []struct {
		name     string
		info     dbn_hist.ResponseInfo
		err      error
		wantFile string
		wantLog  string // "" when nothing is to be logged
	}{
		{"partial", dbn_hist.ResponseInfo{Partial: true, Warnings: []string{warning}}, nil, "DBN bytes", warning},
		{"partial, with no reason given", dbn_hist.ResponseInfo{Partial: true}, nil, "DBN bytes", "206 Partial Content"},
		{"refused, with a warning", dbn_hist.ResponseInfo{Warnings: []string{warning}}, refused, "", warning},
		{"complete", dbn_hist.ResponseInfo{}, nil, "DBN bytes", ""},
	} {
		var logged bytes.Buffer
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
		path := filepath.Join(t.TempDir(), "out.dbn.zst")
		err := downloadRange(path, io.Discard, func(w io.Writer) (int64, dbn_hist.ResponseInfo, error) {
			if tt.err != nil {
				return 0, tt.info, tt.err
			}
			n, err := io.WriteString(w, "DBN bytes")
			return int64(n), tt.info, err
		})
		slog.SetDefault(old)

		if !errors.Is(err, tt.err) {
			t.Errorf("%s: got error %v, want %v", tt.name, err, tt.err)
		}
		if got, _ := os.ReadFile(path); string(got) != tt.wantFile {
			t.Errorf("%s: the file holds %q, want %q", tt.name, got, tt.wantFile)
		}
		if tt.wantLog == "" && logged.Len() != 0 {
			t.Errorf("%s: logged %q, want nothing", tt.name, logged.String())
		}
		if !strings.Contains(logged.String(), tt.wantLog) {
			t.Errorf("%s: the log lacks %q: %q", tt.name, tt.wantLog, logged.String())
		}
	}
}

func TestStreamRangeWritesTheFileOnlyWhenItIsWhole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.dbn.zst")
	if err := os.WriteFile(path, []byte("an earlier download"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A download that fails part way leaves the earlier file as it was, and
	// nothing else behind.
	err := streamRangeTo(path, io.Discard, func(w io.Writer) error {
		if _, err := w.Write([]byte("half a resp")); err != nil {
			return err
		}
		return errors.New("the connection dropped")
	})
	if err == nil {
		t.Fatal("a failed download returned no error")
	}
	if got, _ := os.ReadFile(path); string(got) != "an earlier download" {
		t.Errorf("after a failed download the file holds %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("a failed download left %d files in the directory", len(entries))
	}

	// One that succeeds replaces it.
	if err := streamRangeTo(path, io.Discard, func(w io.Writer) error {
		_, err := w.Write([]byte("the whole response"))
		return err
	}); err != nil {
		t.Fatalf("streamRangeTo: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "the whole response" {
		t.Errorf("the file holds %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("a download left %d files in the directory", len(entries))
	}
}

func TestStreamRangeToStandardOutput(t *testing.T) {
	var stdout bytes.Buffer
	if err := streamRangeTo("-", &stdout, func(w io.Writer) error {
		_, err := w.Write([]byte("the whole response"))
		return err
	}); err != nil {
		t.Fatalf("streamRangeTo: %v", err)
	}
	if stdout.String() != "the whole response" {
		t.Errorf("standard output got %q", stdout.String())
	}
}

func TestStreamRangeFailsBeforeFetchingWhenItCannotWrite(t *testing.T) {
	fetched := false
	err := streamRangeTo(filepath.Join(t.TempDir(), "no", "such", "dir", "out.dbn"), io.Discard, func(io.Writer) error {
		fetched = true
		return nil
	})
	// The request is what costs money: it must not be made for a file that
	// cannot be written.
	if err == nil || fetched {
		t.Fatalf("error %v, fetched %v", err, fetched)
	}
}
