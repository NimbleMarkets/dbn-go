// Copyright (c) 2025 Neomantra Corp

package mcp_data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
	"github.com/NimbleMarkets/dbn-go/internal/file"
	"github.com/NimbleMarkets/dbn-go/internal/mcp_meta"
	"github.com/mark3labs/mcp-go/mcp"
	"nimbleterminal.dev/ntduckbox"
)

///////////////////////////////////////////////////////////////////////////////

type fetchRangeQuery struct {
	Dataset string `json:"dataset"`
	Schema  string `json:"schema"`
	Symbols string `json:"symbols"`
	STypeIn string `json:"stype_in"`
	Start   string `json:"start"`
	End     string `json:"end"`
}

type fetchRangeResult struct {
	Status      string  `json:"status"`
	ViewName    string  `json:"view_name"`
	ParquetPath string  `json:"parquet_path"`
	FileSize    int64   `json:"file_size"`
	RecordCount int64   `json:"record_count"`
	Cost        float64 `json:"cost"`
	// Partial is true when Databento served only part of what was asked, and
	// Warnings are its notices about the request, which usually say why.
	Partial  bool            `json:"partial,omitempty"`
	Warnings []string        `json:"warnings,omitempty"`
	Query    fetchRangeQuery `json:"query"`
}

// fetchOutcome is the result of one fetch_range call that requests may share.
type fetchOutcome struct {
	text    string
	err     error
	fetched bool // the call got past the cache lookup and fetched the data
}

// fetchKey identifies a fetch_range query for sharing in-flight work: the
// cache file it fills and the query that the file's manifest records.
// Start and end are compared as instants, as CacheManifest.sameQuery does.
func fetchKey(parquetPath string, want CacheManifest, start, end time.Time) string {
	return fmt.Sprintf("%q", []string{parquetPath, strings.Join(want.Symbols, ","), want.StypeIn, want.StypeOut,
		strconv.FormatInt(start.UnixNano(), 10), strconv.FormatInt(end.UnixNano(), 10)})
}

// sharedFetch answers one fetch_range request for the query named by key.
// lookup checks the cache for this request and reports a hit; fetch downloads
// the data, which is billed, and publishes it.
//
// Requests for the same query that arrive while one is in flight wait for it
// and take its result, whether or not they are forced, so the same data is
// not billed twice. The exception is a forced request that joined a call
// which never fetched (a cache hit or a failed lookup): it must fetch, so it
// runs again.
func (s *Server) sharedFetch(key string, force bool, lookup func() (string, bool, error), fetch func() (string, error)) (string, error) {
	for {
		ran := false // this request's own lookup and fetch were the ones used
		v, _, _ := s.fetches.Do(key, func() (any, error) {
			ran = true
			text, hit, err := lookup()
			if err != nil || hit {
				return fetchOutcome{text: text, err: err}, nil
			}
			text, err = fetch()
			return fetchOutcome{text: text, err: err, fetched: true}, nil
		})
		outcome := v.(fetchOutcome)
		if force && !ran && !outcome.fetched {
			continue
		}
		return outcome.text, outcome.err
	}
}

// storeFetchLocked publishes the fetched zstd DBN file at dbnZstPath as the
// cache entry for want at parquetPath, writes its completed manifest, then
// rebuilds the views. It fills in the fields of want that describe the stored
// files, including RecordCount; the caller sets Cost. The caller holds s.mu.
func (s *Server) storeFetchLocked(dbnZstPath, parquetPath string, want *CacheManifest, force bool) error {
	// Another request may have filled this path while the download ran.
	prior, err := s.lookupCacheEntry(parquetPath, *want, force)
	if err != nil {
		return err
	}
	want.ParquetWriterVersion = file.ParquetWriterVersion
	var newEntry *CacheManifest
	if prior == nil {
		newEntry = want
	}
	if err := s.writeCacheParquet(dbnZstPath, true, parquetPath, newEntry); err != nil {
		return fmt.Errorf("failed to write parquet: %w", err)
	}
	// Keep the DBN that was paid for; the Parquet file can be rebuilt from
	// it. The fetch has already succeeded, so a failure here is not fatal.
	if want.DbnSHA256, err = s.writeCacheDbn(dbnZstPath, parquetPath); err != nil && s.Logger != nil {
		s.Logger.Warn("failed to retain DBN for cache entry", "parquet", parquetPath, "error", err)
	}

	// Complete the manifest before anything below can fail: the data has been
	// paid for, and the DBN checksum is what lets a later Parquet writer
	// rebuild the entry without fetching it again.
	recordCount, err := s.countParquetRecords(parquetPath)
	if err != nil {
		_ = s.refreshViews()
		return fmt.Errorf("the fetched data was stored but cannot be read back: %w", err)
	}
	want.RecordCount = recordCount
	if err := s.writeCacheManifest(parquetPath, *want); err != nil {
		_ = s.refreshViews()
		return fmt.Errorf("failed to write cache manifest: %w", err)
	}

	// The entry is now verified. Looking it up again sets aside an unverified
	// file at its legacy name, which may be an older copy of the same data
	// that the view would count as well.
	_, settleErr := s.lookupCacheEntry(parquetPath, *want, false)
	_ = s.refreshViews()
	if settleErr != nil {
		// The views leave this directory out while both files are in it (see
		// scanRawViews), so say that the fetch did not end in a usable view.
		return fmt.Errorf("the data was fetched and stored, but an unverified older file could not be moved out of its view, which is unavailable until it is: %w", settleErr)
	}
	return nil
}

// countParquetRecords returns the number of rows in the Parquet file, or an
// error if DuckDB cannot read it. Without a cache database it returns zero.
func (s *Server) countParquetRecords(parquetPath string) (int64, error) {
	if s.box == nil {
		return 0, nil
	}
	out, err := s.box.Query(context.Background(), fmt.Sprintf(`SELECT count(*) AS n FROM read_parquet(%s)`, sqlLiteral(parquetPath)))
	if err != nil {
		reason, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
		return 0, errors.New(reason)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var recordCount int64
	if len(lines) < 2 {
		return 0, fmt.Errorf("unexpected row count result %q", out)
	}
	if _, err := fmt.Sscanf(strings.TrimSpace(lines[1]), "%d", &recordCount); err != nil {
		return 0, fmt.Errorf("unexpected row count result %q", out)
	}
	return recordCount, nil
}

func (s *Server) fetchRangeResultText(status, viewName, parquetPath string, fileSize, recordCount int64, cost float64,
	said dbn_hist.ResponseInfo, p *mcp_meta.CommonParams, symbolsStr string,
) (string, error) {
	result := fetchRangeResult{
		Status:      status,
		ViewName:    viewName,
		ParquetPath: parquetPath,
		FileSize:    fileSize,
		RecordCount: recordCount,
		Cost:        cost,
		Partial:     said.Partial,
		Warnings:    said.Warnings,
		Query: fetchRangeQuery{
			Dataset: p.Dataset,
			Schema:  p.SchemaStr,
			Symbols: symbolsStr,
			STypeIn: p.StypeIn.String(),
			Start:   p.StartStr,
			End:     p.EndStr,
		},
	}

	jbytes, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("failed to marshal result: %w", err)
	}
	return string(jbytes), nil
}

func (s *Server) cachedFetchRangeResult(parquetPath, viewName string, p *mcp_meta.CommonParams, symbolsStr string, want CacheManifest, force bool) (string, bool, error) {
	s.mu.Lock()
	info, err := s.lookupCacheEntry(parquetPath, want, force)
	var said dbn_hist.ResponseInfo // when the data was fetched
	if manifest := readManifest(parquetPath); manifest != nil {
		said = dbn_hist.ResponseInfo{Partial: manifest.Partial, Warnings: manifest.Warnings}
	}
	s.mu.Unlock()
	if errors.Is(err, errUnverifiedEntry) {
		return "", false, fmt.Errorf("failed to look up cache entry: %w; call fetch_range with force=true to fetch the data again (billed) and replace it", err)
	}
	if err != nil {
		return "", false, fmt.Errorf("failed to look up cache entry: %w", err)
	}

	if info == nil || force {
		return "", false, nil
	}
	recordCount, err := s.countParquetRecords(parquetPath)
	if err != nil {
		// A damaged file must not look like a range that holds no records.
		return "", false, fmt.Errorf("cached file %s cannot be read: %w; call fetch_range with force=true to fetch the data again (billed) and replace it", filepath.Base(parquetPath), err)
	}
	text, err := s.fetchRangeResultText("cache_hit", viewName, parquetPath, info.Size(), recordCount, 0.0, said, p, symbolsStr)
	if err != nil {
		return "", false, err
	}

	s.Logger.Info("fetch_range cache_hit", "dataset", p.Dataset, "schema", p.SchemaStr,
		"symbols", len(p.Symbols), "start", p.StartStr, "end", p.EndStr, "records", recordCount)
	return text, true, nil
}

// storeRange downloads the range that want describes, stores it in the cache at
// parquetPath, and returns the result text of the fetch. download writes the
// range to its argument as zstd DBN and returns what the API said of it. The
// caller sets want.Cost.
func (s *Server) storeRange(p *mcp_meta.CommonParams, viewName, parquetPath, symbolsStr string, want CacheManifest, force bool,
	download func(io.Writer) (dbn_hist.ResponseInfo, error),
) (string, error) {
	tmpFile, err := os.CreateTemp("", "dbn-*.dbn.zst")
	if err != nil {
		return "", fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	said, err := download(tmpFile)
	if said.Partial || len(said.Warnings) != 0 {
		s.Logger.Warn("fetch_range: Databento commented on the request", "dataset", p.Dataset, "schema", p.SchemaStr,
			"start", p.StartStr, "end", p.EndStr, "partial", said.Partial, "warnings", said.Warnings)
	}
	if err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("failed to get range: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("failed to close temp file: %w", err)
	}

	// A partial range is kept, since it has been paid for. The manifest says
	// that it is one.
	want.Partial, want.Warnings = said.Partial, said.Warnings

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.storeFetchLocked(tmpPath, parquetPath, &want, force); err != nil {
		return "", err
	}

	var fileSize int64
	if info, err := os.Stat(parquetPath); err == nil {
		fileSize = info.Size()
	}

	text, err := s.fetchRangeResultText("cached", viewName, parquetPath, fileSize, want.RecordCount, want.Cost, said, p, symbolsStr)
	if err != nil {
		return "", err
	}

	s.Logger.Info("fetch_range", "dataset", p.Dataset, "schema", p.SchemaStr, "symbols", len(p.Symbols),
		"start", p.StartStr, "end", p.EndStr, "cost", want.Cost, "records", want.RecordCount, "size", fileSize)
	return text, nil
}

func (s *Server) fetchRangeHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if errResult := s.RequireAPIKey(); errResult != nil {
		return errResult, nil
	}

	p, errResult := mcp_meta.ParseCommonParams(request)
	if errResult != nil {
		return errResult, nil
	}

	schema, err := dbn.SchemaFromString(p.SchemaStr)
	if err != nil {
		return mcp.NewToolResultErrorf("schema was invalid: %s", err), nil
	}

	if !schemaSupportsParquet(schema) {
		return mcp.NewToolResultErrorf("schema %q is not supported by fetch_range: it has no one record type to store as Parquet. Every single schema is supported, such as trades, ohlcv-1d or definition", p.SchemaStr), nil
	}

	stypeOut := dbn.SType_InstrumentId
	if stypeOutStr, err := request.RequireString("stype_out"); err == nil && stypeOutStr != "" {
		if stypeOut, err = dbn.STypeFromString(stypeOutStr); err != nil {
			return mcp.NewToolResultErrorf("invalid stype_out: %s", err), nil
		}
	}

	// Normalize symbol order for consistent cache keys
	sort.Strings(p.Symbols)
	symbolsStr := strings.Join(p.Symbols, ",")
	stypeOutStr := stypeOut.String()
	parquetPath := s.cacheParquetPath(p.Dataset, p.SchemaStr, symbolsStr, p.StypeIn.String(), stypeOutStr, p.StartStr, p.EndStr)
	viewName := p.Dataset + "/" + p.SchemaStr

	force := request.GetBool("force", false)
	want := CacheManifest{Symbols: p.Symbols, StypeIn: p.StypeIn.String(), StypeOut: stypeOutStr, Start: p.StartStr, End: p.EndStr}
	// Requests for the same query share one cache lookup and one download.
	// Distinct queries that map to the same cache file name are kept apart.
	key := fetchKey(parquetPath, want, p.StartTime, p.EndTime)
	lookup := func() (string, bool, error) {
		return s.cachedFetchRangeResult(parquetPath, viewName, p, symbolsStr, want, force)
	}
	resultText, err := s.sharedFetch(key, force, lookup, func() (string, error) {
		// The operator's rules bound what is downloaded. They are checked
		// here, after the cache lookup, so that what the cache holds is still
		// served, and before anything is asked of Databento.
		if err := s.rules.check(p.Dataset, p.SchemaStr); err != nil {
			return "", err
		}
		metaParams := p.MetadataQueryParams()
		cost, err := dbn_hist.GetCost(s.GetApiKey(), metaParams)
		if err != nil {
			return "", fmt.Errorf("failed to get cost: %w", err)
		}
		var billableSize int64
		if s.budget.maxQueryBytes > 0 {
			size, err := dbn_hist.GetBillableSize(s.GetApiKey(), metaParams)
			if err != nil {
				return "", fmt.Errorf("failed to get billable size: %w", err)
			}
			billableSize = int64(size)
		}
		if err := s.budget.reserve(cost, billableSize); err != nil {
			return "", err
		}
		s.Logger.Info("fetch_range admitted", "cost", cost, "billable_size", billableSize, "session_cost", s.budget.spent())

		jobParams := dbn_hist.SubmitJobParams{
			Dataset:      p.Dataset,
			Symbols:      symbolsStr,
			Schema:       schema,
			DateRange:    dbn_hist.DateRange{Start: p.StartTime, End: p.EndTime},
			Encoding:     dbn.Encoding_Dbn,
			Compression:  dbn.Compress_ZStd,
			SplitSymbols: false,
			Delivery:     dbn_hist.Delivery_Download,
			StypeIn:      p.StypeIn,
			StypeOut:     stypeOut,
		}
		want.Cost = cost
		return s.storeRange(p, viewName, parquetPath, symbolsStr, want, force, func(w io.Writer) (dbn_hist.ResponseInfo, error) {
			_, info, err := dbn_hist.GetRangeToWriterWithInfo(s.GetApiKey(), jobParams, w)
			return info, err
		})
	})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	return mcp.NewToolResultText(resultText), nil
}

///////////////////////////////////////////////////////////////////////////////
// Cache tool handlers

func (s *Server) queryCacheHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	sqlStr, err := request.RequireString("sql")
	if err != nil {
		return mcp.NewToolResultError("sql must be set"), nil
	}

	format := request.GetString("format", "csv")
	maxRows := request.GetInt("max_rows", 0)

	opts := queryDuckDBOptions{Format: format, MaxRows: maxRows}
	res, err := s.queryDuckDBResult(ctx, sqlStr, opts)
	if err != nil {
		return mcp.NewToolResultErrorf("query failed: %s", err), nil
	}

	s.Logger.Info("query_cache", "sql", sqlStr, "format", format, "max_rows", maxRows,
		"rows", res.Rows, "bytes", res.Bytes, "truncated", res.Truncated, "elapsed", res.Elapsed)
	toolResult := mcp.NewToolResultText(res.Text)
	if res.Truncated {
		toolResult.Content = append(toolResult.Content, mcp.NewTextContent(truncationNotice(res, opts.effectiveMaxRows())))
	}
	return toolResult, nil
}

// truncationNotice explains which limit cut the result short so the LLM takes
// the right corrective action: raising max_rows cannot help when the byte cap hit.
func truncationNotice(res ntduckbox.Result, maxRows int) string {
	if res.Rows < maxRows {
		return fmt.Sprintf("Showing %d rows (%d bytes); more exist but the result hit the %d MB size limit. Add a WHERE/LIMIT clause or select fewer columns.",
			res.Rows, res.Bytes, maxQueryChars/1_000_000)
	}
	return fmt.Sprintf("Showing %d rows, more exist. Add a SQL LIMIT/WHERE clause or increase max_rows (up to %d).", res.Rows, maxQueryRows)
}

// DescribedColumn is one column of a described view.
type DescribedColumn struct {
	Name string `json:"name"`
	Type string `json:"type"` // DuckDB type, e.g. DOUBLE, UINTEGER, TIMESTAMPTZ_NS
}

// DescribedView is one entry of describe_cache output.
type DescribedView struct {
	ViewName  string            `json:"view_name"`            // Raw Parquet view, e.g. "XNAS.ITCH/trades"
	AliasView string            `json:"alias_view,omitempty"` // Plain-identifier alias, e.g. xnas_itch_trades
	Described string            `json:"described"`            // Which of the two the columns below belong to
	Columns   []DescribedColumn `json:"columns"`
	Error     string            `json:"error,omitempty"` // Set when the view could not be created from its files
}

func describedColumns(cols []ntduckbox.Column) []DescribedColumn {
	out := make([]DescribedColumn, len(cols))
	for i, c := range cols {
		out[i] = DescribedColumn{Name: c.Name, Type: c.Type}
	}
	return out
}

func (s *Server) describeCacheHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if s.box == nil {
		return mcp.NewToolResultError("cache not initialized"), nil
	}
	view := request.GetString("view", "")

	var described []DescribedView
	for _, entry := range s.listCacheEntries() {
		target := entry.AliasView // the recommended view: plain name, TIMESTAMPTZ timestamps
		switch view {
		case "":
		case entry.ViewName, entry.AliasView:
			target = view
		default:
			continue
		}
		if reason := s.viewError(entry.ViewName); reason != "" {
			described = append(described, DescribedView{
				ViewName:  entry.ViewName,
				AliasView: entry.AliasView,
				Described: target,
				Columns:   []DescribedColumn{},
				Error:     reason,
			})
			continue
		}
		cols, err := s.box.Columns(ctx, target)
		if err != nil {
			return mcp.NewToolResultErrorf("describe %q failed: %s", target, classifyQueryError(err)), nil
		}
		described = append(described, DescribedView{
			ViewName:  entry.ViewName,
			AliasView: entry.AliasView,
			Described: target,
			Columns:   describedColumns(cols),
		})
	}
	if view != "" && len(described) == 0 {
		return mcp.NewToolResultErrorf("no cached view named %q; call list_cache or describe_cache without arguments to see the available views", view), nil
	}
	if described == nil {
		described = []DescribedView{}
	}

	jbytes, err := json.Marshal(described)
	if err != nil {
		return mcp.NewToolResultErrorf("failed to marshal view descriptions: %s", err), nil
	}
	s.Logger.Info("describe_cache", "view", view, "views", len(described))
	return mcp.NewToolResultText(string(jbytes)), nil
}

func (s *Server) listCacheHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	entries := s.listCacheEntries()

	jbytes, err := json.Marshal(entries)
	if err != nil {
		return mcp.NewToolResultErrorf("failed to marshal cache entries: %s", err), nil
	}

	s.Logger.Info("list_cache", "entries", len(entries))
	return mcp.NewToolResultText(string(jbytes)), nil
}

func (s *Server) clearCacheHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	dataset, _ := request.RequireString("dataset")
	schema, _ := request.RequireString("schema")

	if dataset != "" && !isSafeName(dataset) {
		return mcp.NewToolResultError("invalid dataset name"), nil
	}
	if schema != "" && !isSafeName(schema) {
		return mcp.NewToolResultError("invalid schema name"), nil
	}

	s.mu.Lock()
	removed := s.clearCache(dataset, schema)
	s.mu.Unlock()

	s.Logger.Info("clear_cache", "dataset", dataset, "schema", schema, "removed", removed)
	return mcp.NewToolResultText(fmt.Sprintf("Removed %d cached file(s)", removed)), nil
}
