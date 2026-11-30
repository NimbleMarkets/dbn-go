// Copyright (c) 2026 Neomantra Corp

//go:build !windows

package file

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
)

// A symlink that is already in the output tree must not send a write outside
// the destination directory.
func TestSplitFileDoesNotFollowSymlinksOutOfDestDir(t *testing.T) {
	source := writeSplitSource(t, "TEST.DATA", []string{"TEST"}, 1)

	// Split once to learn the output file's path under the destination.
	probe := t.TempDir()
	if err := SplitFile(source, probe, false, false); err != nil {
		t.Fatalf("SplitFile: %v", err)
	}
	files := regularFiles(t, probe)
	if len(files) != 1 {
		t.Fatalf("got %d output files %v, want 1", len(files), files)
	}
	outputRel := files[0]

	t.Run("dataset directory", func(t *testing.T) {
		dest, outside := t.TempDir(), t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dest, "TEST.DATA")); err != nil {
			t.Fatal(err)
		}
		if err := SplitFile(source, dest, false, false); err == nil {
			t.Error("SplitFile wrote through a symlinked dataset directory")
		}
		if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
			t.Errorf("SplitFile created %v outside the destination (err %v)", entries, err)
		}
	})

	t.Run("output file", func(t *testing.T) {
		dest := t.TempDir()
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.WriteFile(victim, []byte("keep"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dest, filepath.Dir(outputRel)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(dest, outputRel)); err != nil {
			t.Fatal(err)
		}
		if err := SplitFile(source, dest, false, false); err == nil {
			t.Error("SplitFile wrote through a symlinked output file")
		}
		if got, err := os.ReadFile(victim); err != nil || string(got) != "keep" {
			t.Errorf("file outside the destination is now %q (err %v), want it untouched", got, err)
		}
	})
}

// A source with more instruments than the process may hold open files must
// still split, and instruments revisited after their writer was closed must
// keep all their records.
func TestSplitFileBoundsOpenFiles(t *testing.T) {
	const fdLimit, numInstruments, passes = 128, 400, 2

	var saved syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &saved); err != nil {
		t.Skipf("getrlimit: %v", err)
	}
	limited := saved
	limited.Cur = fdLimit
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limited); err != nil {
		t.Skipf("setrlimit: %v", err)
	}
	t.Cleanup(func() { syscall.Setrlimit(syscall.RLIMIT_NOFILE, &saved) })

	symbols := make([]string, numInstruments)
	for i := range symbols {
		symbols[i] = fmt.Sprintf("SYM%03d", i)
	}
	source := writeSplitSource(t, "TEST.DATA", symbols, passes)
	dest := t.TempDir()
	if err := SplitFile(source, dest, false, false); err != nil {
		t.Fatalf("SplitFile: %v", err)
	}

	files := regularFiles(t, dest)
	if len(files) != numInstruments {
		t.Fatalf("got %d output files, want %d", len(files), numInstruments)
	}
	for _, rel := range files {
		reader, closer, err := dbn.MakeCompressedReader(filepath.Join(dest, rel), false)
		if err != nil {
			t.Fatal(err)
		}
		scanner := dbn.NewDbnScanner(reader)
		count := 0
		for scanner.Next() {
			count++
		}
		closer.Close()
		if count != passes {
			t.Fatalf("%s has %d records, want %d (scanner error: %v)", rel, count, passes, scanner.Error())
		}
	}
}
