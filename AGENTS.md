# AGENTS.md - Agent Guidelines for dbn-go

This document provides essential context for AI agents working on the `dbn-go` project.

## Project Overview

**dbn-go** is a Go library and CLI toolkit for Databento's DBN (Databento Binary Encoding) format and APIs. It is **not affiliated with Databento** - it's an independent open-source project by Neomantra Corp / Nimble Markets.

Key capabilities:
- DBN file reading/writing (binary and JSON formats)
- Historical API client (`hist/`)
- Live API client and replay server (`live/`)
- CLI tools for file processing, charts, API interaction, a local Live gateway, a TUI, and two MCP servers

## Project Structure

```
.
├── *.go                    # Core library: structs, consts, scanners, metadata
├── hist/                   # Historical API client
├── replay/                 # Caller-driven replay: bounded-batch player, symbols, stream source (builds for wasm)
├── levels/                 # Price levels over time from MBP-1 and MBP-10 (builds for wasm)
├── live/                   # Live API client
│   └── server/             # Live servers: replay of DBN files, and fan-out of a stream
├── cmd/                    # CLI tools
│   ├── dbn-go-chart/       # DBN charts via flint-ntcharts (separate module, Go 1.26.8); web/ is its browser page
│   ├── dbn-go-file/        # DBN file processing (parquet, split, etc.)
│   ├── dbn-go-hist/        # Historical API CLI
│   ├── dbn-go-live/        # Live feed handler
│   ├── dbn-go-live-server/ # Local Live gateway replaying DBN files
│   ├── dbn-go-mcp-data/    # MCP server with data download and a DuckDB cache (separate module, needs CGO)
│   ├── dbn-go-mcp-meta/    # Metadata-only MCP server (no billing)
│   ├── dbn-go-tui/         # Terminal UI for Databento account
│   └── dbn-go-wasm-bench/  # Dev-only: browser decode benchmark (not released)
├── internal/               # Internal packages
│   ├── file/               # File processing (JSON writer, Parquet, split)
│   ├── mcp_meta/           # Metadata MCP tools and the SSE transport, shared by both MCP servers
│   ├── tui/                # TUI components
│   ├── version/            # The version the commands report
│   └── wasmtest/           # Tests that also run under js/wasm (plain testing, no Ginkgo)
├── docs/hugo/              # Documentation site, published to GitHub Pages
├── scripts/                # MCP smoke test
├── tests/                  # Test data and shell scripts
└── tests/data/             # Sample DBN files
```

## Build System

Use **Task** (taskfile.yml) for builds:

```bash
task              # Default: test and build
task build        # Build all binaries to bin/
task test         # Go tests and the MCP smoke test; neither calls Databento
task test-all     # test, plus the CLI exercise scripts and the integration tests; these call Databento
task ci           # The gate before a commit: formatting, tidy, vet, race tests, cross-builds, staticcheck, vulncheck, docs, CLI exercises
task clean        # Remove built binaries
task list         # Show all tasks
```

Direct Go commands also work:
```bash
go build ./...
go test ./...
```

`./...` covers the root module only. `cmd/dbn-go-chart` and `cmd/dbn-go-mcp-data` are separate modules with their own `go.mod`; build and test one with `-C`, such as `go -C ./cmd/dbn-go-chart test ./...`.

## Testing

- **Framework**: Ginkgo v2 + Gomega (BDD style)
- **Test package**: `dbn_test` (external) for most tests
- **Test data**: Sample DBN files in `tests/data/`
- **API tests**: These call Databento and need the `DATABENTO_API_KEY` env var: the integration tests in `hist` (build tag `integration`), `tests/exercise_dbn-go-hist.sh` (`task test-dbn-go-hist`), and `task test-mcp-api`. `task ci` runs none of them. Its MCP smoke test starts the servers, which need a key to be set, and calls no API
- **Commands**: `tests/exercise_*.sh` run the built commands; the `test-dbn-go-*` tasks build and run them
- **Markdown links**: `tests/check_markdown_links.sh` checks the links between the READMEs, the other top-level documents and the pages of the docs site; `task docs-check` runs it, and runs it over the generated command pages too. A page under `docs/hugo/content` links to another page with `{{< relref "/dbn-go-hist" >}}`, never with a path to its Markdown file: Hugo builds a page into a directory, so such a link is dead on the site

Running tests without API calls:
```bash
go test && go test ./live/...
```

### WebAssembly

The root package, `hist`, `live` and `live/server` must keep compiling for `GOOS=js GOARCH=wasm`; `task cross-wasm` (part of `task ci`) checks that and runs `internal/wasmtest`, `replay` and `levels` under Node. Ginkgo does not compile for js/wasm, so a test that must run there uses the standard `testing` package: `replay` and `levels` use it throughout, and tests of the root package that must run there live in `internal/wasmtest`. The root package must not import networking, HTTP, terminal, Arrow, Parquet, or CLI packages (`imports_test.go`).

`dbn-go-chart` also builds for js/wasm, as the chart page in `cmd/dbn-go-chart/web` (`task chart-web` serves it, `task test-chart-web` drives its WebAssembly under Node, and `task test-chart-web-browser` opens and drops files on it in headless Chrome, which `task ci` does not run). Its files without a build tag are shared by the command and the page; `main.go` and `output.go` are `!js`, and `web_js.go` is the page's entry point. The page's flint compiler comes from `nimbleterminal.dev/ntshim/flintchart`. Shared files must not import `flint-ntcharts/envelope` or anything else that reaches Bubble Tea, which does not compile for js/wasm.

The same tests pass under TinyGo with `-gc=boehm` (`task test-tinygo`, not part of `task ci` because CI has no TinyGo). To keep that true, tests in those packages read their sample files from an embedded `testdata` directory, never from disk, and benchmarks live in a file tagged `!tinygo`, since TinyGo's `testing.B` has no `Loop` or `Elapsed`.

## Code Style

### File Header
All Go files must start with a copyright header. A new file carries the year it is created:
```go
// Copyright (c) 2026 Neomantra Corp
```
Existing files keep the years they already have, such as `2024-2025`.

### Naming Conventions
- **Exported types**: PascalCase (e.g., `DbnScanner`, `OhlcvMsg`)
- **Enums**: SCREAMING_SNAKE_CASE for constants with type prefix
  - e.g., `Schema_Ohlcv1S`, `SType_InstrumentId`, `RType_Mbp0`
- **Private helpers**: camelCase with `_Raw` suffix for binary decoders
- **Generic constraints**: `RecordPtr[T]` interface for type-safe reading

### Package Organization
- Root package: `dbn`
- Historical API: `dbn_hist` (import path `github.com/NimbleMarkets/dbn-go/hist`)
- Replay: `dbn_replay` (`.../replay`). No goroutines and no reads of the wall clock: the caller passes time in
- Price levels: `dbn_levels` (`.../levels`), from MBP records only. An order book builder from MBO lives in another library and is deliberately not here
- Live API client: `dbn_live` (import path `github.com/NimbleMarkets/dbn-go/live`)
- Live servers: `dbn_live_server` (`.../live/server`). It uses the messages of `dbn_live`; the client does not import it

### Error Handling
- Use sentinel errors defined in `errors.go`
- Wrap errors with context: `fmt.Errorf("context: %w", err)`
- Explicit error returns, no panic for expected errors

## Key Patterns

### 1. Scanner Pattern (Streaming)
```go
scanner := dbn.NewDbnScanner(reader)
for scanner.Next() {
    record, err := dbn.DbnScannerDecode[dbn.OhlcvMsg](scanner)
    // handle record
}
```

### 2. Visitor Pattern (Type Dispatch)
```go
type MyVisitor struct{}
func (v *MyVisitor) OnOhlcv(record *dbn.OhlcvMsg) error { ... }
// ... implement other OnXxx methods

scanner.Visit(visitor)  // Dispatches to appropriate handler
```

### 3. Generic Slice Reading
```go
records, metadata, err := dbn.ReadDBNToSlice[dbn.OhlcvMsg](reader)
```

### 4. Compression Handling
```go
file, closer, err := dbn.MakeCompressedReader("file.dbn.zstd", false)
defer closer.Close()
```

From an `io.Reader` rather than a file name (zstd is detected by its magic number; no file system, no goroutines):
```go
reader := dbn.MakeCompressedReaderFrom(bytes.NewReader(data))
defer reader.Close()
```

## MCP Servers (`cmd/dbn-go-mcp-meta`, `cmd/dbn-go-mcp-data`)

Two servers bridge LLMs and Databento's Historical API via the Model Context Protocol. Each has its own README, which lists its tools and flags.

- **`dbn-go-mcp-meta`**: metadata only. None of its tools incur Databento billing. `cmd/dbn-go-mcp-meta/main.go` holds the flags and startup; the tools are in `internal/mcp_meta` (`tools.go`, `handlers.go`)
- **`dbn-go-mcp-data`**: the same metadata tools, plus `fetch_range` and a cache of Parquet files queried with DuckDB. DuckDB needs CGO, so it is a separate module that the root module's builds and tests do not reach. Its code is in `cmd/dbn-go-mcp-data/internal/mcp_data`, and its `Server` embeds `mcp_meta.Server`
- **Library**: Uses `github.com/mark3labs/mcp-go` for MCP protocol handling
- **Transports**: STDIO (default) and SSE. The SSE handler, with its origin checks and bearer token, is in `internal/mcp_meta/sse.go` and serves both servers
- **Error convention**: Tool handlers return errors as `mcp.NewToolResultError()` (not Go errors), so the LLM can see and reason about failures
- **Shared validation**: `mcp_meta.ParseCommonParams()` extracts/validates dataset, schema, symbol, start, end from tool requests; `CommonParams.MetadataQueryParams()` builds the hist API query struct
- **Spending limits**: before it downloads anything, `fetch_range` checks the estimated cost against `--max-cost` (one query) and `--max-session-cost` (the session), and the size against `--max-query-bytes` (`budget.go`). `--allow` and `--deny` rules (`DATASET/SCHEMA`, `*` a wildcard; `access.go`) say what it may download at all. With `--read-only`, `fetch_range` is not registered at all

### MCP Tools

Metadata tools, in both servers (no billing): `list_datasets`, `list_publishers`, `list_schemas`, `list_fields`, `get_dataset_range`, `get_dataset_condition`, `list_unit_prices`, `resolve_symbols`, `get_cost`

Data tools, in `dbn-go-mcp-data` only: `fetch_range` (incurs billing), and the cache tools `query_cache`, `describe_cache`, `list_cache`, `clear_cache` (no billing)

### Adding New Tools

1. Define the tool with `mcp.NewTool()`, using `mcp.WithDescription()` and typed parameters: in `RegisterMetaTools()` (`internal/mcp_meta/tools.go`) for a metadata tool, which both servers then have, or in `RegisterDataTools()` (`cmd/dbn-go-mcp-data/internal/mcp_data/tools.go`) for a data or cache tool
2. Write a handler `func(ctx, mcp.CallToolRequest) (*mcp.CallToolResult, error)` — return errors via `mcp.NewToolResultErrorf()`, not as Go errors
3. For tools using dataset/schema/symbol/date params, reuse `mcp_meta.ParseCommonParams()`
4. Register with `mcpServer.AddTool(tool, handler)`
5. Add the tool to the README of each server that has it, and to that server's page under `docs/hugo/content`

## DBN Format Notes

- **Encoding**: Little-endian binary
- **Versions**: 1, 2, and 3
  - v1→v2: symbol strings expanded from 22 to 71 bytes
  - v2→v3: `StatMsg.Quantity` widened from int32 to int64; `InstrumentDefMsg` gains multi-leg fields, `RawInstrumentID` widened from uint32 to uint64, 4 fields removed
  - The scanner always upgrades records to v3 layout; `StatMsg` and `InstrumentDefMsg` are aliases for their V3 types
  - V1 `InstrumentDefMsg` (22-byte symbols, 360 bytes) is upgraded like V2
- **Structure**: Metadata header → Records
- **Record Header**: 16 bytes (`RHeader_Size`)
  - Length (1 byte), RType (1 byte), PublisherID (2 bytes), InstrumentID (4 bytes), TsEvent (8 bytes)
- **Price Format**: Fixed-point 9 decimal places (`FIXED_PRICE_SCALE = 1e9`)

## Key Types

### Record Types (RType)
`Mbp0Msg`, `Mbp1Msg`, `Mbp10Msg`, `MboMsg`, `OhlcvMsg`, `Cmbp1Msg`, `BboMsg`, `ImbalanceMsg`, `StatusMsg`, `InstrumentDefMsg`, `StatMsg`, `ErrorMsg`, `SystemMsg`, `SymbolMappingMsg`

### Versioned Types
`StatMsg` and `InstrumentDefMsg` are aliases for `StatMsgV3` and `InstrumentDefMsgV3`. Versioned structs (`StatMsgV2`, `InstrumentDefMsgV1`, `InstrumentDefMsgV2`, `SymbolMappingMsgV1`, `SymbolMappingMsgV2`) exist for direct decoding of older formats.

### Version-Aware Decoding
`DbnScanner.Visit()` automatically upgrades V1/V2 records to V3 before passing to the Visitor. For typed decoding, use `scanner.DecodeStatMsg()` and `scanner.DecodeInstrumentDefMsg()` instead of the generic `DbnScannerDecode` (which does not upgrade). The `JsonScanner` uses tolerant parsing to handle both V2 (bare number) and V3 (quoted string) JSON formats.

### Enums (in consts.go)
- `Side`: `Side_Ask`, `Side_Bid`, `Side_None`
- `Action`: `Action_Add`, `Action_Cancel`, `Action_Modify`, `Action_Trade`, etc.
- `Schema`: `Schema_Ohlcv1S`, `Schema_Mbp1`, etc.
- `SType`: `SType_RawSymbol`, `SType_InstrumentId`

## Dependencies

Key external deps (see `go.mod`):
- `github.com/valyala/fastjson` - Fast JSON parsing
- `github.com/klauspost/compress` - zstd
- `github.com/spf13/cobra` - CLI framework
- `charm.land/bubbletea/v2`, `bubbles/v2`, `lipgloss/v2`, `huh/v2` - TUI framework
- `github.com/apache/arrow-go/v18` - Parquet support
- `github.com/mark3labs/mcp-go` - MCP server
- `github.com/onsi/ginkgo/v2` + `github.com/onsi/gomega` - Testing

In the separate modules (see each one's `go.mod`):
- `github.com/duckdb/duckdb-go/v2` - the cache of `dbn-go-mcp-data` (CGO)
- `github.com/NimbleMarkets/flint-ntcharts` - compiles and draws the charts of `dbn-go-chart`
- `nimbleterminal.dev/ntshim` - the flint compiler for the `dbn-go-chart` web page

## Release Process

Uses **GoReleaser** (`.goreleaser.yaml`):
- Builds seven pure-Go CLI binaries for Linux/macOS/Windows, on amd64 and arm64: every command in `cmd/` except `dbn-go-mcp-data` and the dev-only `dbn-go-wasm-bench`
- Builds `dbn-go-mcp-data` with CGO for Linux and macOS only
- Publishes to GitHub Releases
- Updates Homebrew tap (NimbleMarkets/homebrew-tap): a formula for the pure-Go tools and a cask for `dbn-go-mcp-data`

A tag also builds the Docker images (`.github/workflows/docker.yml`) and publishes the documentation site with the chart page (`.github/workflows/pages.yml`). The site's Hugo version is pinned in that workflow and its theme is a submodule pinned at a release (`docs/hugo/themes/hugo-book`); move the two together, since an older theme does not build with a newer Hugo.

Trigger on git tag push:
```bash
git tag v1.x.x
git push origin v1.x.x
```

## Important Notes

1. **Not affiliated with Databento** - users are responsible for API charges
2. **API Key**: Set via `DATABENTO_API_KEY` environment variable
3. **DBN versions**: Maintain backward compatibility with v1 files
4. **JSON handling**: Uses fastjson, not encoding/json, for performance
5. **Binary layout**: Matches Databento's Rust DBN implementation
6. **Parquet layout**: `internal/file` writes Parquet the way Databento's DBN library does (column order, types, nulls, Zstandard, the `databento:metadata` key). The columns of each record are tables in `parquet_columns.go`, held to upstream's lists by `parquet_layout_test.go`. Raise `ParquetWriterVersion` whenever the same DBN would give a different file: the `dbn-go-mcp-data` cache rebuilds its files by it

## Reference Links

- Databento DBN spec: https://databento.com/docs/knowledge-base/new-users/dbn-encoding
- Upstream Rust DBN: https://github.com/databento/dbn
- Package docs: https://pkg.go.dev/github.com/NimbleMarkets/dbn-go
