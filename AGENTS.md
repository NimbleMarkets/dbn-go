# AGENTS.md - Agent Guidelines for dbn-go

This document provides essential context for AI agents working on the `dbn-go` project.

## Project Overview

**dbn-go** is a Go library and CLI toolkit for Databento's DBN (Databento Binary Encoding) format and APIs. It is **not affiliated with Databento** - it's an independent open-source project by Neomantra Corp / Nimble Markets.

Key capabilities:
- DBN file reading/writing (binary and JSON formats)
- Historical API client (`hist/`)
- Live API client and replay server (`live/`)
- CLI tools for file processing, API interaction, live replay server, TUI, docs scraping, and MCP servers

## Project Structure

```
.
├── *.go                    # Core library: structs, consts, scanners, metadata
├── hist/                   # Historical API client
├── replay/                 # Caller-driven replay: bounded-batch player, symbols, stream source (builds for wasm)
├── levels/                 # Price levels over time from MBP-1 and MBP-10 (builds for wasm)
├── live/                   # Live API client and replay server
├── cmd/                    # CLI tools
│   ├── dbn-go-chart/       # DBN charts via flint-ntcharts (separate module, Go 1.26.8); web/ is its browser page
│   ├── dbn-go-file/        # DBN file processing (parquet, split, etc.)
│   ├── dbn-go-hist/        # Historical API CLI
│   ├── dbn-go-live/        # Live feed handler
│   ├── dbn-go-live-server/ # Local Live gateway replaying DBN files
│   ├── dbn-go-mcp/         # MCP (Model Context Protocol) server
│   ├── dbn-go-slurp-docs/  # Databento docs scraper
│   ├── dbn-go-tui/         # Terminal UI for Databento account
│   └── dbn-go-wasm-bench/  # Dev-only: browser decode benchmark (not released)
├── internal/               # Internal packages
│   ├── file/               # File processing (JSON writer, Parquet, split)
│   ├── tui/                # TUI components
│   └── wasmtest/           # Tests that also run under js/wasm (plain testing, no Ginkgo)
├── tests/                  # Test data and shell scripts
└── tests/data/             # Sample DBN files
```

## Build System

Use **Task** (taskfile.yml) for builds:

```bash
task              # Default: test and build
task build        # Build all binaries to bin/
task test         # Run Go tests
task test-all     # Run tests + CLI tool tests
task clean        # Remove built binaries
task list         # Show all tasks
```

Direct Go commands also work:
```bash
go build ./...
go test ./...
```

## Testing

- **Framework**: Ginkgo v2 + Gomega (BDD style)
- **Test package**: `dbn_test` (external) for most tests
- **Test data**: Sample DBN files in `tests/data/`
- **API tests**: Some tests require `DATABENTO_API_KEY` env var

Running tests without API calls:
```bash
go test && go test ./live
```

### WebAssembly

The root package, `hist`, and `live` must keep compiling for `GOOS=js GOARCH=wasm`; `task cross-wasm` (part of `task ci`) checks that and runs `internal/wasmtest`, `replay` and `levels` under Node. Ginkgo does not compile for js/wasm, so a test that must run there uses the standard `testing` package: `replay` and `levels` use it throughout, and tests of the root package that must run there live in `internal/wasmtest`. The root package must not import networking, HTTP, terminal, Arrow, Parquet, or CLI packages (`imports_test.go`).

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
- Live API: `dbn_live` (import path `github.com/NimbleMarkets/dbn-go/live`)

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

## MCP Server (`cmd/dbn-go-mcp`)

The MCP server (`dbn-go-mcp`) bridges LLMs and Databento's Historical API via the Model Context Protocol. Key architecture notes:

- **Single file**: All code is in `cmd/dbn-go-mcp/main.go`
- **Library**: Uses `github.com/mark3labs/mcp-go` for MCP protocol handling
- **Transports**: STDIO (default) and SSE
- **Error convention**: Tool handlers return errors as `mcp.NewToolResultError()` (not Go errors), so the LLM can see and reason about failures
- **Shared validation**: `parseCommonParams()` extracts/validates dataset, schema, symbol, start, end from tool requests; `commonParams.metadataQueryParams()` builds the hist API query struct
- **Cost guard**: `get_range` checks estimated cost against `--max-cost` budget before fetching data

### MCP Tools (10 total)

Discovery tools (no billing): `list_datasets`, `list_publishers`, `list_schemas`, `list_fields`, `get_dataset_range`, `get_dataset_condition`, `list_unit_prices`, `resolve_symbols`

Query tools: `get_cost` (metadata only), `get_range` (incurs billing, returns JSON)

### Adding New Tools

1. Define the tool with `mcp.NewTool()` in `registerTools()`, using `mcp.WithDescription()` and typed parameters
2. Write a handler `func(ctx, mcp.CallToolRequest) (*mcp.CallToolResult, error)` — return errors via `mcp.NewToolResultErrorf()`, not as Go errors
3. For tools using dataset/schema/symbol/date params, reuse `parseCommonParams()`
4. Register with `mcpServer.AddTool(tool, handler)`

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
- `github.com/spf13/cobra` - CLI framework
- `github.com/charmbracelet/bubbletea/lipgloss/huh` - TUI framework
- `github.com/apache/arrow-go/v18` - Parquet support
- `github.com/mark3labs/mcp-go` - MCP server
- `github.com/onsi/ginkgo/v2` + `github.com/onsi/gomega` - Testing

## Release Process

Uses **GoReleaser** (`.goreleaser.yaml`):
- Builds 5 CLI binaries for Linux/macOS/Windows
- Publishes to GitHub Releases
- Updates Homebrew tap (NimbleMarkets/homebrew-tap)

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

## Reference Links

- Databento DBN spec: https://databento.com/docs/knowledge-base/new-users/dbn-encoding
- Upstream Rust DBN: https://github.com/databento/dbn
- Package docs: https://pkg.go.dev/github.com/NimbleMarkets/dbn-go
