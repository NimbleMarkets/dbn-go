// Copyright (c) 2026 Neomantra Corp

package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
)

// downloadRange writes what download fetches to path, as streamRangeTo does,
// and logs what the API said of the request: that the data is only part of
// what was asked, and its warnings.
func downloadRange(path string, stdout io.Writer, download func(w io.Writer) (int64, dbn_hist.ResponseInfo, error)) error {
	var said dbn_hist.ResponseInfo
	err := streamRangeTo(path, stdout, func(w io.Writer) (err error) {
		_, said, err = download(w)
		return err
	})
	dbn_hist.LogWarnings("https://hist.databento.com/v0/timeseries.get_range", said)
	return err
}

// streamRangeTo writes what fetch produces to the file at path, or to stdout
// when path is "-". fetch writes the response to the writer it is given as the
// response arrives, so a large one is never held in memory.
//
// A file is written beside path under another name and moved into place only
// when fetch has returned without an error, so a download that fails part way
// leaves a file already at path as it was. The file to write to is made before
// fetch is called: fetch is what costs money, and is not run for an output
// that cannot be written.
func streamRangeTo(path string, stdout io.Writer, fetch func(w io.Writer) error) (err error) {
	if path == "-" {
		return fetch(stdout)
	}
	partial, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".partial-*")
	if err != nil {
		return fmt.Errorf("creating the output file: %w", err)
	}
	defer func() {
		if err != nil {
			_ = partial.Close()
			_ = os.Remove(partial.Name())
		}
	}()
	if err = fetch(partial); err != nil {
		return err
	}
	if err = partial.Close(); err != nil {
		return fmt.Errorf("writing the output file: %w", err)
	}
	// CreateTemp makes a file only its owner can read; a download is an
	// ordinary file.
	if err = os.Chmod(partial.Name(), 0o644); err != nil {
		return err
	}
	if err = os.Rename(partial.Name(), path); err != nil {
		return fmt.Errorf("moving the output file into place: %w", err)
	}
	return nil
}
