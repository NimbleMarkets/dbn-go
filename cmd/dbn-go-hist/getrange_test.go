// Copyright (c) 2026 Neomantra Corp

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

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
