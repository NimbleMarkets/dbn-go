# CHANGELOG

## Unreleased

**Compatibility notes:** `dbn-go-mcp-data` now stops `fetch_range` after $10 of estimated spend per server run (`--max-session-cost`) and refuses a single query over 1 GiB billable size (`--max-query-bytes`); set either to `0` to disable it. With `--sse`, both MCP servers refuse requests from web pages unless the origin is listed with `--sse-allow-origin`. `ReadMetadata` rejects metadata longer than `MaxMetadataLength` (1 GiB by default). `dbn-go-tui` refuses a batch download whose listing has no `sha256:` hash. The live "failed to authenticate" error now quotes the gateway's error text. Cached `fetch_range` files and `split` output paths are renamed for symbols or datasets containing `/ \ % : * ? " < > |`, control characters, or a trailing dot or space; such cache entries are fetched again on next use.

 * mcp-data: `fetch_range` now keeps the downloaded DBN beside each cached Parquet file (`.dbn.zst`) and records the Parquet writer version and the DBN's SHA-256 in the manifest. When the Parquet writer changes, entries are rebuilt from the retained DBN at startup instead of being fetched and billed again. `list_cache` reports `dbn_size_bytes` and `parquet_writer_version`, `total_size_bytes` includes the DBN, and `clear_cache` removes it. Add `file.ParquetWriterVersion`.
 * mcp-data: Keep caches from v0.11.0 usable. `imbalance` files that store `auction_time` as an unsigned integer are converted to timestamps in the views, so they can be queried alone or beside newly fetched files. A cached file with a missing or incomplete manifest can be replaced with `fetch_range` `force=true`; previously it blocked that query until `clear_cache`.
 * mcp-data: A `{dataset}/{schema}` directory that DuckDB cannot read no longer removes every view or stops the server from starting. Its views are skipped and the reason is reported in `list_cache` (`view_error`) and `describe_cache` (`error`).
 * All CLIs now report VCS revision (with `-dirty` when modified), commit time, Go version, and `GOOS/GOARCH` in `--version` (`-version` on `dbn-go-slurp-docs`), and `dbn-go-file` and `dbn-go-hist` add a `version` subcommand with `--json` / `-j` (#16, #32, thanks @mfelker).
 * hist: Add `DownloadJob` and `DownloadJobFile` to download and verify batch job files (checking size and SHA-256 hash, skipping already-verified files, and retrying transient errors), and add `dbn-go-hist download-job` (`download`, `dl`) (#9, #34, thanks @mfelker).
 * tui: Pressing `x` on the Downloads page cancels the selected queued or active download, marking it `cancelled`, removing any partial `.tmp` file, and allowing cancelled or failed downloads to be queued again (#5, #33, thanks @mfelker).
 * live: Add `LiveClient.Unsubscribe` and `UnsubscriptionRequestMsg` to remove symbols from a session's subscriptions for a schema, before or after `Start`, following Databento's [mid-session unsubscribe](https://databento.com/docs/api-live/client/unsubscribe). Lists longer than `MaxSymbolsPerControlMessage` (500) are split across messages with `is_last=0`, as in the Rust and C++ clients. The gateway acknowledges with a `SystemMsg` with `SystemCode_UnsubscribeAck` (#31, thanks @ilyalavrenov).
 * live: `LiveClient.Subscribe` now sends more than `MaxSymbolsPerControlMessage` (500) symbols as several messages with `is_last=0` on all but the last, as the Rust and C++ clients do, instead of one unbounded line. Add `SubscriptionRequestMsg.Partial`. Write errors from `Subscribe` are now wrapped.
 * live: Serialize `Subscribe`, `Unsubscribe`, and the `start_session` write so the messages of a split request cannot be interleaved by another goroutine, and finish short writes instead of failing. A split request that fails after some messages were sent returns a `PartialSendError` saying how many symbols the gateway already holds.
 * Security: mcp-data: `clear_cache` accepted `.` and `..` as dataset or schema names and could delete every `*.json` and `*.parquet` file outside the cache directory, up to the top of `$HOME` with the default cache location. Both names are now rejected and files are only removed from `{cache}/{dataset}/{schema}` directories.
 * Security: mcp-data: `fetch_range` put the caller's `symbols` into the cache file name unchanged, so `../` in a symbol wrote the Parquet file and manifest outside the cache. Symbols and dates are now percent-encoded in the file name. This also fixes symbols containing `/` being cached in a subdirectory that `query_cache` never read.
 * Security: `dbn-go-file split` joined the source file's dataset and symbols into output paths unchanged, so a crafted DBN file could write outside the destination directory. Both are now percent-encoded, including trailing dots and spaces that Windows would drop, and the final path is checked to be inside the destination.
 * `dbn-go-file split` keeps at most 256 output files open, reopening in append mode as needed, instead of one per instrument and day until the end. Splitting files with more instruments than the open-file limit now works, and errors closing output files are reported.
 * Security: mcp-meta, mcp-data: the SSE transport accepted requests from any web page the user visited, which could call tools including `fetch_range` and `clear_cache`. Requests carrying an `Origin` header, or marked cross-site by `Sec-Fetch-Site`, are now refused unless allowed with the new `--sse-allow-origin` flag, and the wildcard `Access-Control-Allow-Origin` header is no longer sent. Add an optional bearer token with `--sse-token-file` or `DBN_GO_MCP_SSE_TOKEN`; listening beyond localhost without one logs a warning.
 * mcp-data: Add `--max-session-cost` (default $10), the total estimated cost of all `fetch_range` queries while the server runs, and `--max-query-bytes` (default 1 GiB), the billable size of one query. Previously only the per-query `--max-cost` applied, so repeated or `force=true` queries were unbounded, as were zero-cost queries on flat-rate plans.
 * Security: `ReadMetadata` buffered whatever metadata length the 8-byte DBN prelude declared, so a few kilobytes of zstd input or a hostile live gateway could force gigabytes of allocation. Add `MaxMetadataLength` (default `DefaultMaxMetadataLength`, 1 GiB; `0` disables) and `ErrMetadataTooLarge`.
 * Security: live: `Authenticate` read gateway control lines without a size limit and without a deadline. Lines longer than `MAX_STR_LENGTH` now return `ErrControlMessageTooLong`, and the handshake is bounded by `LiveConfig.AuthTimeout` (default `AUTH_TIMEOUT`, 30s).
 * Security: tui: batch downloads used the URL, file name, size, and hash from the file listing as given. The API key is now only sent over HTTPS to `databento.com` hosts and is dropped on redirects elsewhere, file names must be plain names in the download directory, and a file is kept only if its size and SHA-256 hash match the listing. Failed downloads no longer leave `.tmp` files behind.
 * mcp-data: Add a `describe_cache` tool that returns each cached view's raw name, alias, and exact column names and DuckDB types (optionally for one view), and expand the `query_cache` description with the view kinds, the `TIMESTAMPTZ_NS` cast gotcha, NULL sentinels, and the accepted statement forms.
 * mcp-data: Expose each cached `{dataset}/{schema}` as both the raw Parquet view (`"XNAS.ITCH/trades"`, nanosecond timestamps) and a plain-identifier alias view (`xnas_itch_trades`) with timestamp columns cast to `TIMESTAMPTZ`, so `date_trunc`/`extract`/`time_bucket` work without a cast and no quoting is needed. Both are replaced atomically via `ntduckbox.SetAllViews`; `list_cache` reports the alias in `alias_view`.
 * mcp-data: Remove the host-side SQL regex allowlist from `query_cache` in favor of ntduckbox's engine-level statement check and locked configuration. `DESCRIBE`, `SUMMARIZE`, `SHOW TABLES`, FROM-first `SELECT`, and `VALUES` are now accepted; rejections are classified as forbidden statement, blocked file access, or binding error with a pointer to `describe_cache`.
 * mcp-data: Say which limit applied when a `query_cache` result is truncated (row cap vs. 10 MB size cap) instead of always suggesting a larger `max_rows`; log result bytes and elapsed time per query.
 * mcp-data: Admit one `query_cache` call at a time. A call that waits more than 5 seconds for an in-flight query returns a "still running, retry shortly" error instead of queueing until the 30-second query timeout expires.
 * mcp-data: Require ntduckbox with `SetAllViews`, `Columns`, `Validate`, and the `ErrNotSelect`/`ErrPermission`/`ErrBinder` sentinels (newer than v0.2.2).
 * Fix Parquet output of Databento's `UNDEF_PRICE` and `UNDEF_TIMESTAMP` sentinels. Prices (`price`, `open`/`high`/`low`/`close`, `bid_px_NN`/`ask_px_NN`, imbalance prices, statistics `price`) are now written as NULL instead of `9223372036.854776`, and timestamps (`ts_event`, `ts_recv`, `ts_ref`, imbalance `auction_time`) as NULL instead of `-1ns` (`1969-12-31`). Imbalance `auction_time` is now a nanosecond timestamp column like the other `ts_*` fields rather than a bare unsigned integer. This matches Databento's Python `to_parquet` (NaN/NaT) and stops sentinels from poisoning SQL aggregates such as average spreads.
 * Fix Parquet `symbol` resolution for records that carry `ts_recv` (`trades`, `mbp-*`, `cmbp-1`, `bbo-*`, `imbalance`, `statistics`, `status`) to look up the symbol by `ts_recv` rather than `ts_event`, matching upstream's index timestamp. Previously `bbo-1s`/`bbo-1m` intervals with no trade (undefined `ts_event`) were written with an empty `symbol`. OHLCV records continue to use `ts_event`.

## v0.11.0 (2026-11-07)

**Compatibility notes:** `dbn-go-mcp-data` and `dbn-go-slurp-docs` are now separate Go modules (`cmd/dbn-go-mcp-data/go.mod`, `cmd/dbn-go-slurp-docs/go.mod`), so the root `github.com/NimbleMarkets/dbn-go` module no longer pulls in DuckDB C bindings, chromedp, or `github.com/76creates/stickers`. The `internal/mcp_data` package moved to `cmd/dbn-go-mcp-data/internal/mcp_data`. These two tools can no longer be installed with `go install`; use the release binaries, Homebrew, or build from source.

 * live: Add optional `LiveConfig.Gateway` and `LiveConfig.Port` overrides and `dbn-go-live --gateway/-g` and `--port/-p` flags for custom gateways and local replay servers. Empty host and zero port retain the existing defaults (#24, thanks @mfelker).
 * live: Add a 10s dial timeout, validate API key length and control-message delimiters (`|`, `\r`, `\n`), require `success=1` in auth responses, and return `ErrNotConnected` when a client is used after `Stop` (#29, thanks @mfelker).
 * hist: Share an HTTP transport with a 100s `ResponseHeaderTimeout` and send `Accept` instead of `Accept-Encoding` in `GetRange` (#29, thanks @mfelker).
 * Add Parquet conversion for `bbo-1s`, `bbo-1m`, `cmbp-1`, `mbp-10`, and `status`, including support in MCP `fetch_range` (#25, thanks @mfelker).
 * Fix truncated metadata ending at a required count-field boundary being reported as a clean `io.EOF`. These files now return `io.ErrUnexpectedEOF` instead of appearing to be successful empty reads (#22, thanks @mfelker).
 * Reject record lengths shorter than `RHeader_Size` (including `0`) in `DbnScanner.Next` with `ErrMalformedRecord`, and slice `s.lastRecord[:s.lastSize]` in `Visit` and `DecodeStatMsg` so truncated records fail length checks instead of panicking or reading stale buffer bytes (#27, #28, thanks @mfelker).
 * tui: Release download contexts and close HTTP response bodies on unsuccessful responses (#23, thanks @mfelker).
 * Fix JSON decoding of single-character action, side, status, imbalance, and instrument-definition fields (`auction_type`, `unpaired_side`, `significant_imbalance`, `instrument_class`, `match_algorithm`, `security_update_action`, `user_defined_instrument`, `leg_instrument_class`, and `leg_side`), accepting both character strings and legacy numeric codes.
 * Fix `BboMsg` JSON `levels` decoding to read from a 1-element array like `Mbp1Msg`, and dispatch `RType_Bbo1S`/`RType_Bbo1M` in `JsonScanner.Visit`.
 * Fix V1/V2 symbol-mapping JSON decoding of quoted `start_ts` and `end_ts`. Continue accepting bare integers and preserve full uint64 precision.
 * Fix V1 error-message upgrades to preserve record headers, set the upgraded record length, and initialize missing error-code and final-message fields to unset values.
 * Fix V1 system-message decoding to use the 80-byte layout without reading stale bytes from a previous record. Add version-aware `DecodeSystemMsg` and `DbnScanner.DecodeSystemMsg` helpers, and use them for visitor dispatch.
 * Fix heartbeat text detection for null-padded legacy messages, recognizing both `Heartbeat` and `HEARTBEAT`.
 * Expand binary and JSON decoder coverage using upstream fixtures and live-control streams (#26, thanks @mfelker). Enable all nine regression specs that exposed the decoding bugs above, with additional numeric-compatibility, timestamp-precision, and short-record tests.
 * Add a `task ci` gate with `fmt-check`, `go-tidy-check`, `go-verify`, `vet`, `test-race`, `cross-windows`, `staticcheck`, `vulncheck`, and `docs-check` tasks, and fix the staticcheck and gofmt findings it surfaced. Parquet writing now uses `AppendBufferedRowGroupChecked` in place of the deprecated `AppendBufferedRowGroup`.
 * Update Go dependencies, including `mcp-go` v1.5.0, `duckdb-go/v2` v2.10506.0 (DuckDB 1.5.6), `arrow-go/v18` v18.8.0, `brotli` v1.2.8, and the Charm v2 libraries (`bubbles` v2.2.1, `bubbletea` v2.0.9, `huh` v2.0.3, `lipgloss` v2.0.6).

## v0.10.0 (2026-10-23)

**Compatibility notes:** `TsSymbolMap.Len()` now counts coalesced intervals rather than daily entries. Symbol mapping end dates are exclusive, and invalid mapping dates or instrument IDs return errors. When `--cache-dir` is relative, MCP `fetch_range` now returns absolute `ParquetPath` values.

 * Security: restrict MCP `query_cache` filesystem access to the cache directory in DuckDB itself, preventing SQL-filter bypasses from reading unrelated local files (#21, thanks @mfelker).
 * Fix `Metadata.Write` to preserve the requested DBN version (1, 2, or 3), reject unsupported versions, and include the required eight-byte alignment padding for v3. Previously, requesting v3 silently wrote a v2 metadata header (#20, thanks @vbmithr).
 * Document DBN file writing and the requirement that record layouts match the metadata version (#19).
 * Fix symbol mapping ranges to exclude the end date.
 * Add `Schema.Interval()` and `RType.Interval()` helpers.
 * Reduce symbol map memory usage with interval storage; add timestamp lookups and live updates, following DBN `0.72.0`. Existing date-based methods remain; `Len()` now counts intervals instead of daily entries.
 * Validate symbol mapping metadata and preserve existing mappings if loading fails.
 * Fix inverted `PitSymbolMap.IsEmpty()` results, support updates from its zero value, and preserve existing mappings when metadata loading fails.
 * Reject negative or overflowing instrument IDs in `PitSymbolMap` metadata and use UTC dates for lookups.
 * Add `ErrInvalidSymbolMappingRange` and `ErrInvalidSymbolMappingDate` for `errors.Is` checks.
 * Use direct timestamp symbol lookups in Parquet output and file splitting; stop splitting before creating output when symbol-map construction fails.
 * Add binary wire-layout regression tests, exhaustive venue/dataset/publisher checks, and fuzz targets for record decoding, metadata parsing, and symbol-map interval updates. Add `task fuzz` and usage documentation.

Synchronized constants with upstream DBN `0.71.0` (previously `0.34.0`).

 * Added new constants and enums:
   * `InstrumentClass_Index`
   * `MatchAlgorithm_Allocation`
   * `SType_ListingId`, `SType_IssuerId`, `SType_SecurityId` (reference data API only)
   * `StatType_IndicativeClosePrice`, `StatType_MwcbLevel1/2/3`, `StatType_AuctionCollar{Reference,Upper,Lower}Price`, `StatType_VenueSpecificPrice1`
   * `SystemCode_UnsubscribeAck`
   * `ErrorCode_ReplayDataAgedOut`
 * Add default record constructors matching upstream DBN's `Default` impls (including the `channel_id` default of `u8::MAX`/`u16::MAX` from DBN `0.41.0`, since `0` is a valid channel ID):
   * `NewMboMsg`, `NewMbp0Msg`, `NewMbp1Msg`, `NewMbp10Msg`, `NewCmbp1Msg`, `NewBboMsg`, `NewOhlcvMsg`
   * `NewStatusMsg`, `NewImbalanceMsg`, `NewStatMsgV2`, `NewStatMsgV3`, `NewInstrumentDefMsgV2`, `NewInstrumentDefMsgV3`
   * `NewErrorMsgV1`, `NewErrorMsgV2`, `NewSymbolMappingMsgV2`, `NewSystemMsg`, `NewBidAskPair`, `NewConsolidatedBidAskPair`
   * Add canonical constructors `NewStatMsg`, `NewInstrumentDefMsg`, `NewErrorMsg`, and `NewSymbolMappingMsg`
   * `NewCmbp1Msg`, `NewBboMsg`, and `NewOhlcvMsg` take an `RType` where upstream takes a `Schema`
   * Add `UNDEF_PRICE` and `UNDEF_ORDER_SIZE` constants
   * Keep the reserved action byte zero for CBBO-1S and CBBO-1M defaults
 * Fix `SymbolMappingMsgV1` layout: it is 80 bytes with 4 bytes of padding before `start_ts`; `start_ts` and `end_ts` were previously read 4 bytes early
 * Harden metadata decoding (follows upstream DBN `0.69.0`)
   * Counts (schema definition length, symbols, partial, not found, mappings, intervals) are validated against the remaining metadata bytes, returning `ErrInvalidMetadataCount`
   * `ReadMetadata` caps initial allocation at 1 MiB, growing only as additional metadata bytes arrive
   * V1 schema definition length is treated as a byte length, as upstream does
   * Fix V1 `ts_out` and reserved-padding offsets, preserving the flag and preventing an out-of-bounds panic on 100-byte fixed headers
 * Venues, datasets and publishers regenerated from upstream `publishers.rs`
   * Venues 53 -> 72, datasets 41 -> 53, publishers 107 -> 153
   * Includes JPX, MEMX MX2, IEX Options, Cboe Global Indices (`MAIN`), US Equities SIPs, and Databento Core Indices (`DBIX`)
   * `Dataset_OpraPillar.Publishers()` now returns all 21 publishers (was missing 2)

## v0.9.1 (2026-04-02)

  * `ErrorMsg` improvements:
    * Added `ErrorMsgV1` and `ErrorMsgV2`
    * Alias `ErrorMsg = ErrorMsgV2`
    * `DbnScanner` upgrades `ErrorMsgV1` messages to `v2`
    * Add `dbn.DecodeErrorMsg`
    * `ErrCode_*` enum constants are now typed as `ErrorCode`
 * live: `dbn-go-live` handles DBN gateway errors much better (lost before)
 * ci: Fix `--version` information on release builds

## v0.9.0 (2026-03-28)

The release add support for DBN Version 3.

Note that this transitions was made via type aliases for use with the `DbnScanner`.  For example:
  * `InstrumentDefMsg = InstrumentDefMsgV3`
  * `StatMsg = StatMsgV3`

 * Support for DBN version 3:
   * Handle DBN v3 headers
   * Add `InstrumentDefMsgV3` and `StatMsgV3`
   * `DbnScanner` upgrades messages to `v3`
   * `JsonScanner` handles `v2` and `v3` JSON files
 * tui: Upgrade BubbleTea v2
 
## v0.8.10 (2026-03-22)

 * Add support for missing [Authentication Request](https://databento.com/docs/api-reference-live/client-control-messages/authentication-request) fields
   * `compression`, `pretty_px`, `pretty_ts`, `slow_reader_behavior`
   * `heartbeat_interval_s` (#17, thanks @hongzhengwang-ondo)
   * Only send non-default fields on the wire

## v0.8.9 (2026-03-13)

  * [MCP enhancements](./cmd/dbn-go-mcp/README.md)
    * `query_cache` now supports `format` parameter: `csv` (default), `json_rows`, and `json_columnar` output formats
    * `query_cache` now supports `max_rows` parameter for explicit row limits
    * Add `--read-only` flag to `dbn-go-mcp-data` to disable `fetch_range` (no billing possible)
  * fix(mcp): Ensure API key validation in MCP handlers
  * fix(mcp): Fix schema-only `clear_cache` filtering
  * fix(mcp): Fix streaming and cache correctness issues
  * fix(mcp): SQL injection hardening
  * fix(parquet): Fix parquet writers that only wrote one row
  * chore(test): Break out integration tests that need `DATABENTO_API_KEY`
  * fix(ci): Resolve CI and Docker issues

## v0.8.8 (2026-03-08)

  * [MCP enhancements](./cmd/dbn-go-mcp/README.md)
    * `dbn-go-mcp-meta` for metadata-only queries
      * [9 MCP tools](./cmd/dbn-go-mcp-meta/README.md#discovery-tools-no-billing) reflecting   the DataBento Metadata API
      * No billable DataBento API calls 
    * `dbn-go-mcp-data` for data retrieval and analysis
      * 1 billable tool `fetch_range` which fills a local Parquet cache
      * `query_cache` for DuckDB-SQL queries against the cache
  * Releases are now notarized by [Neomantra Corp](https://www.neomantra.com) for MacOS installs
  * Fix Parquet conversion for `mbp-1`, `tbbo`, `imbalances`, `statistics`
  * fix(live): LiveClient could lose the first bytes of the DBN/JSON stream after authentication.

## v0.7.1 (2026-02-11)

 * Improve metadata tools in [MCP server](./cmd/dbn-go-mcp/README.md)
 * Fix `FieldDetail.TypeName` JSON field name, which broke `dbn_hist.GetFields`
 * Add `dbn-go-slurp-docs` to GoReleaser

## v0.7.0 (2026-02-10)

 * Add `dbn-go-slurp-docs` for [docs for LLMs](./cmd/README.md#dbn-go-slurp-docs)
 * Add `Publisher`, `Dataset`, and `Venue` types
 * Add `SystemCode` and `ErrorCode` enums.
   * `SystemMsg` and `ErrorMsg` use them now instead of raw values
 * Add `SystemMsg.IsHeartbeat`
 * Copy `DBN v3` test data files from upstream
 * Add [`AGENTS.md`](./AGENTS.md)

## v0.6.5 (2025-10-01)

 * Add Parquet support for Statistics message `StatMsg`
 * `dbn-go-hist` now dispatches multiple smaller requests for cost estimates since
    large numbers of tickers would overrun the URI limits.

## v0.6.4 (2025-09-05)

 * Add Parquet export of publishers with `dbn-go-hist publishers --parquet <outfile>`.  Useful for some DuckDB queries.

## v0.6.3 (2025-08-11)

 * Add BBO schema support (#15)
 * Add list of datafile checksums in [`tests/data/checksums.txt`](./tests/data/checksums.txt)

## v0.6.2 (2025-06-03)

 * Fix `StatusMsg` decoding.
 * Added more message structure tests (#6)

## v0.6.1 (2025-06-02)

 * Update Go dependencies, including fixes for latest  `go-mcp`
 * Fix `StatMsg` decoding and add tests for it (#14)

## v0.6.0 (2025-05-27)

  * **BREAKING** Rename `Cbbo` to `Cmbp1` per upstream SDK
    * `RType_Cbbo` becomes `RType_Cmbp1`
    * `Schema_Cbbo` becomes `Schema_Cmbp1` which requests `cmbp-1`
    * `CbboMsg` becomes `Cmbp1Msg`
    * `Visitor.OnCbbo` becomes `Visitor.OnCmbp1`

  * Update from `DBEQ.MINI` to `EQUS.MINI`
  * Added `task test-all`
  * Added new constants and enums up to DBN `0.34.0`:
    * `UNDEF_TIMESTAMP`, `Action_None`, `InstrumentClass_CommoditySpot`, `Condition_Intraday`
    * `MatchAlgorithm_TimeProRata`, `MatchAlgorithm_InstitutionalPrioritization`
    * `StatType_Volatility`, `StatType_Delta`, `StatType_UncrossingPrice`

## v0.5.0 (2025-04-01)

 * Added `dbn-go-mcp` [MCP server](./cmd/dbn-go-mcp/README.md)

## v0.4.1 (2025-03-24)

 * Add `DbnScanner.DecodeSymbolMappingMsg`

## v0.4.0 (2025-02-20)

*“The two most powerful warriors are patience and time” – Leo Tolstoy*

 * Many Hist API calls were passing Dates, rather than full DateTimes, to the backend.   Now date+time is used where appropriate. (#8)
 * Bugfix incorrect end time in `dbn_hist.ListDatasets`.
 * **BREAKING** `dbn-go-hist` time flags (`--start`, `--end`) now uses [ISO 8601](https://www.iso.org/iso-8601-date-and-time-format.html) `YYYY-MM-DD` instead of `YYYYMMDD`.  Times and timezones may now be included: `YYYY-MM-DDTHH:MM:SS±HH:MM`.

  * Unfortunately, `arm64` Docker images are currently disabled due to infrastructure issues (?)

## v0.3.0 (2025-01-22)

 * Removed obsolete `Packaging` parameter from `dbn_hist.SubmitJob` and structs
 * `dbn-go-file`: Do not include `.zst` suffix in Parquet destination file names
 
## v0.2.2 (2025-01-21)

 * `dbn-go-tui` improvements:
   * Add `--limit` argument to control concurrent downloads
   * Add pretty progress bars and table
   * Fix queueing of duplicate files
   * Fix honoring of max active downloads

## v0.2.1 (2025-01-15)

 * Fix `dbn-go-file` was not included in relase.

## v0.2.0 (2025-01-15)

 * Add `dbn-go-file parquet` tool for processing DBN files with commands:
   * `metadata`
   * `json`
   * `spit`
   * `parquet`
 * Fix `Mbp0Msg` structure and add tests.
 * Add `MakeCompressedReader` and `MakeCompressedWriter` zstd helpers

## v0.1.0 (2025-01-13)

 * Add `dbn-go-tui` text user interface :fire:
 * Add `LiveClient` now has `GetDBNScanner` and `GetJsonScannr`, depending on encoding.
 * Add `InstrumenDefMsg` and `StatusMsg`
 * Add `OnStatusMsg` and `OnInstrumentDefMsg` to `Visitor` interface
 * Add `JsonScanner.GetLastRecord`
 * Add `ListFiles` may now return `JobExpiredError`.
 * Add `FeedMode` JSON marshalling
 * Add new reference data STypes from DBN v0.20.0
 * Fix `dbn-go-live` JSON mode.
 * Fix `ListJobs`: typo in `states` and `since` is UTC
 * Fix `Compression` error message and convert-from-null
 
## v0.0.13 (2024-06-13)

 * Add `--json` flags to many `dbn-go-hist` commands
 * Add `--sin` and `--sout` to tools
 * Add `resolve` command to `dbn-go-hist`

## v0.0.12 (2024-06-07)

 * Add `GetRange`, `SubmitJobs`, `ListFiles`, and `ListJobs` to Hist API
 * Add some JSON marshallers
 * `dbn-go-hist` now has `get-range`, `submit`, `jobs` and `files` subcommands
 * `dbn-go-hist` now supports `--file` to supply lists of tickers

## v0.0.11 (2024-06-03)

* Expand `dbn-go-hist` tool and add `tests/exercise_dbn-go-hist.sh` example.
* `dbn-go-live` supports multiple schemas and more args
* Add the rest of the Historical Metadata API
* Add custom slog Logger to `LiveClient` and cleanup logging
* Updated for DBN `0.18.0` API changes

## v0.0.10 (2024-05-30)

 * Live intraday replay fixes
 * `dbn-go-live` now support `--start <iso8601>`
 * Add `dbn-go-hist` for some historical queries

## v0.0.9 (2024-05-29)

 * Fix DBN v1 compatibility issues for writing Metadata and reading SymbolMappingMsg

## v0.0.8 (2024-05-28)
 
 * Add initial Live API support
 * Add Mbp1, Mbp10, Mbo, Error, SymbolMapping, System, Statistics
 * Add Dockerfile
 * Minor interface tweaks and bug fixes

## v0.0.7 (2024-05-21)

 * Add more getters for DbnScanner
 * Add TsSymbolMap for historical symbology
 * Add Metadata.Write and YMDToTime
 * Fix broken IsInverseMapping

## v0.0.6 (2024-05-16)

 * Add initial Hist API

## v0.0.1 (2024-04-10)

 * Initial version
