// Copyright (c) 2025 Neomantra Corp

package mcp_data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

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
	Status      string          `json:"status"`
	ViewName    string          `json:"view_name"`
	ParquetPath string          `json:"parquet_path"`
	FileSize    int64           `json:"file_size"`
	RecordCount int64           `json:"record_count"`
	Cost        float64         `json:"cost"`
	Query       fetchRangeQuery `json:"query"`
}

func (s *Server) fetchRangeOnce(cacheKey string, fn func() (string, error)) (string, error) {
	result, err, _ := s.fetches.Do(cacheKey, func() (any, error) {
		return fn()
	})
	if err != nil {
		return "", err
	}

	text, ok := result.(string)
	if !ok {
		return "", fmt.Errorf("internal error: unexpected fetch result type %T", result)
	}
	return text, nil
}

func (s *Server) countParquetRecords(parquetPath string) int64 {
	var recordCount int64
	if s.box != nil {
		out, err := s.box.Query(context.Background(), fmt.Sprintf(`SELECT count(*) AS n FROM read_parquet(%s)`, sqlLiteral(parquetPath)))
		if err == nil {
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) >= 2 {
				_, _ = fmt.Sscanf(strings.TrimSpace(lines[1]), "%d", &recordCount)
			}
		}
	}
	return recordCount
}

func (s *Server) fetchRangeResultText(status, viewName, parquetPath string, fileSize, recordCount int64, cost float64,
	p *mcp_meta.CommonParams, symbolsStr string,
) (string, error) {
	result := fetchRangeResult{
		Status:      status,
		ViewName:    viewName,
		ParquetPath: parquetPath,
		FileSize:    fileSize,
		RecordCount: recordCount,
		Cost:        cost,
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
	recordCount := s.countParquetRecords(parquetPath)
	text, err := s.fetchRangeResultText("cache_hit", viewName, parquetPath, info.Size(), recordCount, 0.0, p, symbolsStr)
	if err != nil {
		return "", false, err
	}

	s.Logger.Info("fetch_range cache_hit", "dataset", p.Dataset, "schema", p.SchemaStr,
		"symbols", len(p.Symbols), "start", p.StartStr, "end", p.EndStr, "records", recordCount)
	return text, true, nil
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
		return mcp.NewToolResultErrorf("schema %q is not supported by fetch_range (no parquet conversion). Supported: ohlcv-1s, ohlcv-1m, ohlcv-1h, ohlcv-1d, trades, mbp-1, mbp-10, tbbo, cmbp-1, bbo-1s, bbo-1m, imbalance, statistics, status", p.SchemaStr), nil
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
	// Coalesce identical requests only, including when distinct request
	// identities happen to map to the same cache filename.
	key := fmt.Sprintf("%t:%q", force, []string{p.Dataset, p.SchemaStr, symbolsStr, want.StypeIn, want.StypeOut, want.Start, want.End})
	resultText, err := s.fetchRangeOnce(key, func() (string, error) {
		if text, hit, err := s.cachedFetchRangeResult(parquetPath, viewName, p, symbolsStr, want, force); err != nil || hit {
			return text, err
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
		rangeData, err := dbn_hist.GetRange(s.GetApiKey(), jobParams)
		if err != nil {
			return "", fmt.Errorf("failed to get range: %w", err)
		}

		tmpFile, err := os.CreateTemp("", "dbn-*.dbn.zst")
		if err != nil {
			return "", fmt.Errorf("failed to create temp file: %w", err)
		}
		tmpPath := tmpFile.Name()
		defer os.Remove(tmpPath)

		if _, err := tmpFile.Write(rangeData); err != nil {
			_ = tmpFile.Close()
			return "", fmt.Errorf("failed to write temp file: %w", err)
		}
		if err := tmpFile.Close(); err != nil {
			return "", fmt.Errorf("failed to close temp file: %w", err)
		}

		s.mu.Lock()
		defer s.mu.Unlock()
		// Another request may have filled this path while the download ran.
		prior, err := s.lookupCacheEntry(parquetPath, want, force)
		if err != nil {
			return "", err
		}
		want.ParquetWriterVersion = file.ParquetWriterVersion
		var newEntry *CacheManifest
		if prior == nil {
			newEntry = &want
		}
		if err := s.writeCacheParquet(tmpPath, true, parquetPath, newEntry); err != nil {
			return "", fmt.Errorf("failed to write parquet: %w", err)
		}
		// Keep the DBN that was paid for; the Parquet file can be rebuilt from
		// it. The fetch has already succeeded, so a failure here is not fatal.
		if want.DbnSHA256, err = s.writeCacheDbn(tmpPath, parquetPath); err != nil {
			s.Logger.Warn("failed to retain DBN for cache entry", "parquet", parquetPath, "error", err)
		}
		s.refreshViewForSchema(p.Dataset, p.SchemaStr)

		var fileSize int64
		if info, err := os.Stat(parquetPath); err == nil {
			fileSize = info.Size()
		}
		recordCount := s.countParquetRecords(parquetPath)

		want.RecordCount, want.Cost = recordCount, cost
		if err := s.writeCacheManifest(parquetPath, want); err != nil {
			return "", fmt.Errorf("failed to write cache manifest: %w", err)
		}

		text, err := s.fetchRangeResultText("cached", viewName, parquetPath, fileSize, recordCount, cost, p, symbolsStr)
		if err != nil {
			return "", err
		}

		s.Logger.Info("fetch_range", "dataset", p.Dataset, "schema", p.SchemaStr, "symbols", len(p.Symbols),
			"start", p.StartStr, "end", p.EndStr, "cost", cost, "records", recordCount, "size", fileSize)
		return text, nil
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
