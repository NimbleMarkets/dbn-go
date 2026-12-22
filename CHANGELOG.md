# CHANGELOG

## v0.13.0 (2026-12-22)

This release is about playing recorded market data back: to Live clients, to a program that draws it, and in a browser. It also adds a command that charts DBN files, and reads the version 1 instrument definitions that Databento still sends for most datasets. Parquet files change layout to match Databento's own; see the upgrade notes. Thanks to Marcus Felker (@mfelker), whose work is behind the live server.

### Highlights

 * **A local Live gateway.** `dbn-go-live-server` replays DBN files, or fans out a live DBN stream, over Databento's Live protocol, so a Live client can be tested without the real gateway. The servers are also in the new `live/server` package, as `Server` and `StreamServer` (#11, #30, thanks @mfelker).
 * **Replay for programs that draw.** The new `replay` package plays recorded DBN back a bounded batch at a time, with seeking and looping. It starts no goroutine and reads no clock, so it behaves the same natively and in a browser.
 * **Price levels over time.** The new `levels` package gives the levels each publisher showed for an instrument, as of any time, from MBP-1 and MBP-10 records.
 * **DBN in the browser.** The reader builds as WebAssembly with Go or TinyGo, and reads zstd from memory. CI builds and tests the Go build.
 * **Charts of DBN files.** `dbn-go-chart` draws a DBN file, or a part of it, as an interactive chart in the terminal, as a PNG, or as a web page. It also runs [in the browser](https://nimblemarkets.github.io/dbn-go/chart/): drop a DBN file on the page to chart it, without uploading it.
 * **Version 1 instrument definitions.** Reading one used to be an error. Databento's documentation says most datasets are still served in version 1, so a definition file downloaded from one of them could not be read at all.
 * **Cut and merge streams.** `Trim` cuts a DBN stream to a time window, symbols and publishers without re-encoding it, and `TemporalMerger` merges streams in time order.
 * **Parquet files like Databento's.** `dbn-go-file parquet` and the cache of `dbn-go-mcp-data` now write the layout that Databento's Python client writes: its column order, its nulls, Zstandard compression, and the DBN metadata inside the file. This changes the output for the same input. Every schema now converts, order book events (`mbo`) and instrument definitions among them.
 * **Say what the MCP server may download.** `dbn-go-mcp-data --deny '*/mbo'` keeps a model from fetching order book data at all, and `--allow` limits it to the datasets and schemas you name.
 * **Downloads that stream.** `hist.GetRangeToWriter` and `dbn-go-hist get-range` write a response as it arrives, and `get-range` no longer empties its output file before the download has succeeded.
 * **Keep the key in a file.** `dbn-go-hist --key-file` reads the API key from a file, as the MCP servers could already, so it stays out of your shell history.

### Upgrade notes

 * **Parquet layout.** `dbn-go-file parquet` writes a different file for the same DBN than v0.12.0 did. It is now the file that `to_parquet` in Databento's Python client (0.91 and later) writes with its defaults. Column names are unchanged, and so are the types that readers such as DuckDB and pandas report, apart from what is listed here. Check anything that reads these files by column position, tests `symbol` against an empty string, or cannot read Zstandard:
   * Columns are in Databento's order. `ts_recv` is first (`ts_event` for OHLCV bars, which have no `ts_recv`) and `symbol` is last. That timestamp used to be last, after `symbol`. Statistics columns are reordered as well.
   * `symbol` is null for a record whose instrument the file's metadata maps to no symbol. It was an empty string.
   * A character field with no value, such as `side` in some records, is an empty string. It was a string holding a zero byte.
   * A timestamp too large for a signed 64-bit integer is null. Only the undefined value was null; any other such value was written as a negative time.
   * Statistics from a DBN version 1 or 2 file keep that version's 32-bit `quantity`, whose undefined value is 2147483647. They were written with version 3's 64-bit `quantity`.
   * Only timestamps, prices and `symbol` can be null. Every column was declared optional, though the others never held a null.
   * The file is compressed with Zstandard. It was Snappy.
   * The file carries the DBN metadata as JSON under the key `databento:metadata`.
 * **Statistics without a quantity.** A statistic read from a DBN version 1 or 2 file that has no quantity now has `StatMsgV3_UNDEF_STAT_QUANTITY` (9223372036854775807) as its `Quantity`, where it had 2147483647. Code that tests an upgraded quantity against 2147483647 should test against the constant.
 * **MCP schemas.** `fetch_range` of `dbn-go-mcp-data` now downloads every schema. It used to refuse `mbo`, `definition`, `ohlcv-eod`, `tcbbo`, `cbbo-1s` and `cbbo-1m`, for want of a Parquet converter. The spending limits apply to them as to any schema. If you counted on the server never downloading order book data, start it with `--deny '*/mbo'`; see [Allowing and Denying Datasets and Schemas](cmd/dbn-go-mcp-data/README.md#allowing-and-denying-datasets-and-schemas).
 * **MCP cache.** The first time the new `dbn-go-mcp-data` starts, it rebuilds its cached Parquet files in the new layout from the DBN it kept beside them. Nothing is downloaded or billed. The views then list `ts_recv` first and `symbol` last, and a query that finds records with no symbol by `symbol = ''` needs `symbol IS NULL`. The cache writes every file with the columns of DBN version 3, so statistics `quantity` stays 64-bit there, and a missing quantity is 9223372036854775807 whatever version the file was downloaded in. Entries cached by v0.11.0 have no DBN to rebuild from and keep their old layout.
 * **`dbn-go-slurp-docs` is gone.** The releases, the Homebrew formula and the Docker images no longer include the tool that scraped Databento's documentation site. If you use it, keep the v0.12.0 binary or build it from that tag.

### Details

 * Add `dbn-go-chart`, which charts a DBN file or a subset of it (by symbol, instrument, time range, and record limit) as an interactive terminal chart, a terminal or PNG image, an Apache ECharts page, or a flint chart document. It is a separate Go module (`cmd/dbn-go-chart`) because `flint-ntcharts` requires Go 1.26.8. When there is nothing to chart it says why. It is on the documentation site, and `tests/exercise_dbn-go-chart.sh` (part of `task ci`) runs the built command over every sample file.
 * Add a web page that charts a DBN file in the browser: `dbn-go-chart` built as WebAssembly (`cmd/dbn-go-chart/web`). A file is dropped on the page or opened from it, is read there and is not uploaded, and is drawn as `-f echarts` draws it. The page has two samples of made-up prices, its fields are the command's flags, and its symbol field lists the symbols in the file with how many records each has. `task chart-web` serves it, `task test-chart-web` drives it under Node, `task test-chart-web-browser` opens and drops files on it in headless Chrome, and the documentation site serves it at `/chart/`. The flint compiler on the page is [ntshim](https://github.com/NimbleTerminal/ntshim)'s.
 * Add `MakeCompressedReaderFrom`, which wraps any `io.Reader` and decompresses when the stream starts with a zstd magic number. It needs no file name or file system, and decompresses inside the caller's `Read` without starting goroutines, so DBN can be read from memory in a browser. It refuses a zstd stream that declares a window over 128 MB (`DefaultZstdMaxWindow`), which a decoder would otherwise allocate before reading anything; `WithZstdMaxWindow` changes the limit.
 * The root package, `hist`, and `live` are now built for `js/wasm` in CI, and the reader's tests run there under Node (`task cross-wasm`). A test holds that the root package imports no networking, HTTP, terminal, Arrow, or Parquet code.
 * Add `dbn-go-wasm-bench`, a development tool that measures DBN decoding in a browser and collects the results, and `task wasm-size`, which reports what reading DBN adds to a WebAssembly binary.
 * Reading DBN also works when built with TinyGo (`-gc=boehm`): the reader's tests pass there (`task test-tinygo`), and `task wasm-bench-tinygo` runs the browser benchmark with a TinyGo build.
 * Add the `replay` package (`dbn_replay`), which plays recorded DBN back for a program that draws frame by frame. It starts no goroutine and never reads the wall clock: the caller says what the data time is each frame. It runs the same natively and as WebAssembly. See the [README](README.md#replay).
   * `Player` merges streams in time order and delivers the records that are due, a bounded number per call, and says how far behind it is. It can seek forward or back, and it can loop a window with timestamps carried forward so a display never stops. `Starts` on each record and batch goes up whenever the streams begin again, which is when a caller's own state has to be rebuilt.
   * `Symbols` resolves instrument IDs per stream, from metadata and from symbol mappings inside the stream.
   * `Source` reads a plain or zstd DBN stream from any `io.Reader` and hands out records in DBN version 3 layout whatever version the stream is.
   * `InstrumentFromDefinition` and `Instrument.Display` describe an instrument, or an option contract, from its definition record.
 * Add the `levels` package (`dbn_levels`), which samples price levels over time from MBP-1 and MBP-10 records: the latest levels each publisher showed for each instrument, the levels as of a time (`At`), and the changes between two times (`NewChanges`). It shows nothing in the middle of an event (a record without `F_LAST`), and treats an undefined price or a zero size as an empty side rather than a price of zero. `Sampler.BestAcross` gives the best bid and offer across the publishers you name and reports a locked or crossed result; it is not the national best bid and offer, and its documentation says why. See the [README](README.md#price-levels).
 * Add fuzz targets for the temporal merger, the replay source, player and symbol resolver, and level sampling, and list every target in the README. `task fuzz-all` runs all fifteen.
 * `TemporalMerger` can order by event time, and can order an OHLCV bar by the end of its interval so that it does not arrive before the trades it summarizes: `NewTemporalMergerOrdered` and `MergeOrder`. The default order is unchanged. `PeekRecord` returns the next record without consuming it.
 * Add `Trim`, which cuts a DBN stream to a time window, a set of symbols and a set of publishers without re-encoding a record. The output keeps the source's DBN version, and its metadata (time range, symbols and symbol mappings) is rewritten to be true of what was kept. The same cut gives the same bytes however much more the source held.
 * Publishers are synced with DBN 0.77. This adds the HKEX off-market trade publishers `Publisher_XhkgOmdcXoff` (`XHKG.OMDC.XOFF`) and `Publisher_XhkfOmddXoff` (`XHKF.OMDD.XOFF`), both at the venue `XOFF`. `PUBLISHER_COUNT` is now 157. Venues and datasets are unchanged.
 * Parquet output follows the Parquet encoder of Databento's DBN library, version 0.77, as its Python client uses it: each record's columns and their order, their types, which can be null, Zstandard at level 3, and the DBN metadata as JSON under `databento:metadata`. The column lists are held to upstream's by a test. Two keys that the Python client also writes are left out: `ARROW:schema`, which repeats the schema for Arrow readers, and `pandas`, which makes the first column the index when pandas reads the file. See the upgrade notes for what changed, and [`cmd/README.md`](cmd/README.md#dbn-go-file-parquet) for the layout.
 * Every schema converts to Parquet. `mbo`, `definition`, `ohlcv-eod`, `tcbbo`, `cbbo-1s` and `cbbo-1m` had no converter, and `dbn-go-file parquet` refused them. Instrument definitions keep the fields of their DBN version: those of version 1 or 2 have the four that version 3 dropped, and those of version 3 have the legs of a multi-leg instrument. `fetch_range` of `dbn-go-mcp-data` accepts the new schemas too, within its spending limits, and caches definitions of every version with the columns of version 3.
 * Add `--allow` and `--deny` to `dbn-go-mcp-data`, which say what `fetch_range` may download. A rule is `DATASET/SCHEMA` with `*` as a wildcard, such as `--deny '*/mbo'` or `--allow 'GLBX.MDP3/ohlcv-*'`; a deny rule wins over an allow rule, and with neither everything is allowed as before. A refused request asks nothing of Databento, data already in the cache is still served, and the server does not start with a rule that names no schema. See the [README](cmd/dbn-go-mcp-data/README.md#allowing-and-denying-datasets-and-schemas).
 * Both MCP servers tell a client their real version. They said `0.0.1` in every release.
 * The MCP tools take `ohlcv-eod` as a schema. It was missing from the list they accept.
 * `dbn-go-file parquet` writes rows in batches of 65,536, into row groups of up to 1,048,576 rows, where it wrote one value at a time into a single row group. It no longer leaves an empty `.parquet` file behind for a schema it cannot convert.
 * Parquet files of a stream with `ts_out` have a `ts_out` column, before `symbol`. The send time was dropped.
 * hist: Add `GetRangeToWriter`, which copies a `timeseries.get_range` response to an `io.Writer` as it arrives instead of holding it in memory.
 * hist: Fix a request that succeeded being reported as an error. The Historical API answers HTTP 206 Partial Content when it can serve only part of what was asked, such as a date range that begins before a symbol first traded, and the body is the data there is. Every status but 200 was taken as a failure, so `GetRange`, `GetRangeToWriter` and the other calls returned `HTTP 206 Partial Content` with the data in the error message. A 206 is now a success, as it is in Databento's own clients.
 * hist: Add `ResponseInfo`, which says whether a response was partial and holds the API's warnings (its `X-Warning` header). `GetRangeWithInfo` and `GetRangeToWriterWithInfo` return it with the data. The functions that return only the data pass it to a handler set with `SetWarningHandler`, which by default logs it with `slog`, so that a program does not take partial data in silence.
 * `dbn-go-mcp-data` says when `fetch_range` got only part of what was asked. The part is cached, and the result, later answers from the cache, and `list_cache` all have `partial` set, with Databento's reason in `warnings`. The download now goes straight to disk instead of being held in memory.
 * `dbn-go-hist` takes `--key-file`, a file to read the API key from, and reads the `DATABENTO_API_KEY_FILE` environment variable, as the MCP servers already did. This keeps the key off the command line and out of shell history.
 * `dbn-go-hist get-range` streams the response to its output instead of holding it in memory, and replaces the output file only once the whole response has arrived. It used to empty the file before asking about cost, so cancelling, or a failed download, lost what was there.
 * Add `dbn-go-live-server`, a local server that speaks the Databento Live (LSG) wire protocol with `replay` and `stream` subcommands, for testing Live clients without the real gateway (#11, #30, thanks @mfelker). It serves DBN v3 only: `replay` merges multiple files and subscriptions by timestamp with `--rate`, `--start`, `--remap`, `--clock`, and `--at-end` playback controls, while `stream` fans out live DBN data from stdin (`-`), named pipes, or files (including `Schema_Mixed` live captures with in-band `SymbolMappingMsg` records). It is included in the release archives, Homebrew formula, and Docker image. See [`cmd/README.md`](cmd/README.md#dbn-go-live-server).
 * Add the public `TemporalMerger`, a k-way merge of DBN record streams ordered by `ts_recv` (or header `ts_event` for schemas without it), with ties going to the stream added first. Streams can be added while a merge is in progress. `Add` rejects a nil stream with `ErrNilRecordSource`.
 * Add raw-record helpers: `RecordIndexTs`, `ShiftRecordTimestamps`, `UpgradeRecordToV3`, `DbnScanner.LastRecordV3`, `AppendRecord`, and `SymbolMappingMsgV2.AppendRaw`.
 * live: Add server-side control messages: `ParseAuthenticationRequestMsg`, `ParseSubscriptionRequestMsg`, `ParseUnsubscriptionRequestMsg`, and `ParseSessionStartMsg`; `Encode` for `GreetingMsg`, `ChallengeRequestMsg`, and `AuthenticationResponseMsg`; and `VerifyCramReply` (#30, thanks @mfelker). `SubscriptionRequestMsg` gains `ID` and `Partial` for subscriptions whose symbol lists span several messages.
 * live: Control-message parsing tolerates CRLF line endings, and `NewAuthenticationRequestMsg` sets `SlowReaderBehavior` to its default, `warn`.
 * live/server: Add `Server`/`ServerConfig` (file replay) and `StreamServer`/`StreamConfig` (live stream and message-bus fan-out via `Publish`, `IngestReader`, and `IngestSource`), including pre-start and mid-session subscribe/unsubscribe (`is_last=0` chunk assembly and `ALL_SYMBOLS`), plus the `ParseStartSpec`, `ParseRemapSpec`, `ParseClockMode`, and `ParseAtEnd` helpers behind `dbn-go-live-server` (#11, #30, thanks @mfelker).
 * Read instrument definitions in DBN version 1. `Visit`, `DecodeInstrumentDefMsg`, `UpgradeRecordToV3` and `DbnScanner.LastRecordV3` used to return an error for one; they now upgrade it to version 3, as they do a version 2 definition. This matters more than it sounds: Databento's [DBN page](https://databento.com/docs/standards-and-conventions/databento-binary-encoding) says ten datasets are served in version 3 and all the others in version 1, so a definition file downloaded from `EQUS.MINI`, for one, could not be read. `replay.Source` and `dbn-go-live-server` accept version 1 definition files too. `InstrumentDefMsgV1` is the 360-byte layout itself, for a caller that wants the four fields version 3 dropped; it was checked field by field against Databento's `dbn` crate, v0.76.0. `ErrUnsupportedV1Definition`, which no release carried, is gone.
 * Add `NewInstrumentDefMsgV1`, with upstream's defaults, and fuzz the version 1 definition with the other record layouts. A new target, `FuzzUpgradeRecordToV3`, upgrades arbitrary bytes as a record of any DBN version, and `FuzzDbnScanner` now checks `LastRecordV3` and the length an upgraded record states.
 * Fix `UpgradeRecordToV3` and `DbnScanner.LastRecordV3` accepting a record that is only a header. `UpgradeRecordToV3` refused one passed alone but copied it out when other bytes followed it in the buffer, and `LastRecordV3` copied one out of a stream with `ts_out`. Both now return `ErrNoRecord`, as the decoders do. The new fuzz target found it.
 * Test `dbn-go-live-server` with several `dbn-go-live` clients at once, each its own process (`tests/exercise_dbn-go-live-server-clients.sh`, part of `task test-dbn-go-live-server`). Six clients listen to one stream and each must receive what it subscribed to, and twelve replay sessions run side by side. With `-v`, `dbn-go-live-server stream` now logs when a session has started, which is when a client begins to receive what is published; the test waits for that before it sends the stream's input.
 * Fix a crash reading DBN from standard input. `MakeCompressedReader` returned no closer for `-`, so the `defer closer.Close()` its documentation asks for panicked, as it did in `dbn-go-file` (for example `dbn-go-file metadata -`). It now returns a closer that leaves standard input open.
 * Fix `MakeCompressedReader` leaving its zstd decoder running. A reader that stopped before the end of a large `.zst` file left the decoder's goroutines and buffers behind when it was closed, which in `dbn-go-live-server` was one set for every client that left mid-replay. Closing the reader now ends the decoder. Closing does not wait on a pipe or standard input that has nothing to give.
 * Fix `STypeFromString` to accept `nasdaq_symbol` and `cms_symbol` so `SType` values round-trip through `String()` (#30, thanks @mfelker).
 * Fix the quantity of a statistic upgraded from DBN version 1 or 2 that has none. Those versions say a statistic has no quantity with 2147483647, the largest value of their 32-bit field, and version 3 says it with the largest value of its 64-bit one. `DecodeStatMsg`, `Visit`, `UpgradeRecordToV3` and `DbnScanner.LastRecordV3` carried the old number over, so such a statistic read as a quantity of 2147483647. They now give `StatMsgV3_UNDEF_STAT_QUANTITY`, as Databento's library does. `dbn-go-chart` drew that number as a quantity for statistics files of versions 1 and 2, and now leaves it out.
 * Fix the links between the command pages of the documentation site. Each page of `dbn-go-hist` and `dbn-go-file` linked to the others' Markdown files, which do not exist once Hugo has built the site, so every such link was a 404. `docs markdown --hugo` now writes them as relrefs, which Hugo resolves and refuses to build when a page is missing. `tests/check_markdown_links.sh` checks the pages of the site as well as the READMEs, and `task docs-check` runs it over the generated command pages.
 * Two links in the README pointed at line numbers of source files that have long since moved, and now point at the files.
 * The documentation site is built with Hugo 0.172.2 and version 0.16.0 of its theme, hugo-book. It was held at Hugo 0.169.0, the last that could compile the older theme's Sass; the newer theme is plain CSS.
 * The installation tabs of the two MCP pages on the documentation site show their file paths as code. The text inside a tab was not read as Markdown, so the paths appeared between literal backticks.
 * Fix the header of a statistic or instrument definition upgraded from an older DBN version. `DecodeStatMsg`, `DecodeInstrumentDefMsg` and `Visit` returned the version 3 record with the length of the layout it was read from, so encoding it gave a record whose header disagreed with its size. The header now carries the version 3 length, as upgraded error, system and symbol mapping records already did.
 * Update Go dependencies, including `mcp-go` v1.10.0, which fixes several faults in its SSE server, `duckdb-go/v2` v2.20001.0 (DuckDB 2.0.1) with `ntduckbox` v0.4.0, `arrow-go/v18` v18.9.0, `klauspost/compress` v1.21.0, `bubbletea` v2.4.1 and `lipgloss` v2.1.1. `dbn-go-chart` moves to `flint-ntcharts` v0.4.1, and its web page to the matching `ntshim` v0.7.1.

## v0.12.0 (2026-11-30)

This release makes dbn-go safer to point at files and services you don't control, and makes the MCP data cache dependable across upgrades. Thanks to external contributors Ilya Lavrenov (@ilyalavrenov) and Marcus Felker (@mfelker), it also adds mid-session unsubscribe for live feeds, a batch job downloader, download cancellation in the TUI, and build details in `--version`.

Much of the work came out of a security and correctness review of the file, download, live, and MCP code. If you run `dbn-go-mcp-data`, please read the upgrade notes: there are new spending limits, and the cache behaves differently in a few places.

### What's new

 * **Unsubscribe from live symbols.** `LiveClient.Unsubscribe` removes symbols mid-session, and long symbol lists are now sent in chunks, the way Databento's own clients send them (#31, thanks @ilyalavrenov).
 * **Download batch jobs.** `dbn-go-hist download-job` and `hist.DownloadJob` fetch a job's files and check each one against its listed size and hash (#9, #34, thanks @mfelker).
 * **Cancel downloads in the TUI.** Press `x` on the Downloads page (#5, #33, thanks @mfelker).
 * **Know what you're running.** `--version` on every CLI now reports the revision, commit time, and Go version (#16, #32, thanks @mfelker).
 * **A sturdier MCP cache.** `dbn-go-mcp-data` keeps the DBN it downloaded, so a future change to the Parquet format rebuilds your cache locally instead of billing you again. Views get plain names such as `xnas_itch_trades` with ordinary timestamps, and a new `describe_cache` tool lists their columns.
 * **Spending limits for the MCP server.** A budget for the whole session and a size cap per query join the existing per-query cost limit.
 * **HKEX** venues, datasets, and publishers, synced with DBN 0.75.

### What's fixed

 * Parquet files no longer store undefined prices and timestamps as huge numbers or 1969 dates. They are NULL, as in Databento's Python client, so they stop skewing averages.
 * Several ways a write could land outside the directory you chose are closed, in `dbn-go-file split`, batch downloads, and the MCP cache.
 * The MCP servers' SSE transport no longer accepts requests from any web page you happen to visit.
 * The live client copes with failed or partial writes, and with `Stop` called from another goroutine, without corrupting the session.
 * Caches written by v0.11.0 keep working after the upgrade.

### Upgrade notes

 * **MCP spending limits.** `dbn-go-mcp-data` stops `fetch_range` after $10 of estimated spend per server run and refuses a single query over 1 GiB of billable size. Change these with `--max-session-cost` and `--max-query-bytes`; `0` turns either off.
 * **MCP over SSE.** With `--sse`, both MCP servers refuse requests from web pages unless the origin is listed with `--sse-allow-origin`.
 * **Parquet columns.** Undefined prices and timestamps are NULL, imbalance `auction_time` is a timestamp column instead of an unsigned integer, and statistics `sequence` is a 32-bit column instead of a 16-bit one. The MCP cache still reads files from v0.11.0.
 * **Split output version.** `dbn-go-file split` writes each output with the source file's DBN version. It used to label every output as version 2.
 * **TUI downloads.** Files are saved to `<job ID>/<file name>` under the working directory, not directly in it. A download whose listing has no `sha256:` hash is refused.
 * **Listing batch jobs.** Databento's `batch.list_jobs` now returns only each job's ID, state, and received time, so `hist.ListJobs` leaves the other `BatchJob` fields unset. Use `ListJobsWithDetails` or `GetJobDetails` for them.
 * **File names.** Cached `fetch_range` files and `split` output are percent-encoded when a symbol or dataset contains `/ \ % : * ? " < > |`, a control character, or a trailing dot or space. An existing cache entry is renamed the next time `fetch_range` runs the same query; entries for symbols containing `/` are fetched again.
 * **Symlinks.** `dbn-go-file split` and batch downloads refuse to write through a symlink inside the destination that leads outside it. The destination itself may still be a symlink.
 * **Metadata size.** `ReadMetadata` rejects metadata longer than `MaxMetadataLength` (1 GiB by default).
 * **Live errors.** The "failed to authenticate" error now includes the gateway's error text.

### Details

#### Core library

 * Venues, datasets, and publishers are synced with DBN 0.75. This adds the HKEX venues `Venue_Xhkg` and `Venue_Xhkf`, datasets `Dataset_XhkgOmdc` and `Dataset_XhkfOmdd`, and publishers `Publisher_XhkgOmdcXhkg` and `Publisher_XhkfOmddXhkf`, and picks up the descriptions that upstream renamed. `VENUE_COUNT`, `DATASET_COUNT`, and `PUBLISHER_COUNT` are now 74, 55, and 155.
 * Add `MaxMetadataLength` (default `DefaultMaxMetadataLength`, 1 GiB; `0` disables the check) and `ErrMetadataTooLarge`. See Security below.

#### Parquet output

 * Undefined prices and timestamps are written as NULL. Prices used to be `9223372036.854776` and timestamps `-1ns` (`1969-12-31`). This covers `price`, `open`/`high`/`low`/`close`, `bid_px_NN`/`ask_px_NN`, imbalance prices, and statistics `price`, and the timestamps `ts_event`, `ts_recv`, `ts_ref`, and imbalance `auction_time`. It matches Databento's Python `to_parquet`.
 * Imbalance `auction_time` is a nanosecond timestamp column, like the other `ts_*` fields.
 * Statistics `sequence` is a 32-bit unsigned column, as in the other schemas and as the field is. It was declared 16-bit, so readers wrapped or rejected sequence numbers above 65535.
 * The `symbol` column is looked up at `ts_recv` for records that carry it (`trades`, `mbp-*`, `cmbp-1`, `bbo-*`, `imbalance`, `statistics`, `status`), matching upstream. Before, `bbo-1s` and `bbo-1m` intervals with no trade had an empty `symbol`. OHLCV records still use `ts_event`.

#### Historical API and `dbn-go-hist`

 * Add `DownloadJob` and `DownloadJobFile`, and the `dbn-go-hist download-job` command (`download`, `dl`). Each file is checked against its listed size and SHA-256 hash, files already verified are skipped, and transient errors are retried (#9, #34, thanks @mfelker).
 * Add `GetJobDetails` for one job's full description, `ListJobsWithDetails` to list jobs and fill in each one's details (one request per job), and `BatchJob.Progress`. These follow the upstream clients, which changed when `batch.list_jobs` started returning the short form. `dbn-go-hist jobs` now fetches each job's details.

#### Live API

 * Add `LiveClient.Unsubscribe` and `UnsubscriptionRequestMsg`, following Databento's [mid-session unsubscribe](https://databento.com/docs/api-live/client/unsubscribe). It works before or after `Start`, and the gateway acknowledges with a `SystemMsg` carrying `SystemCode_UnsubscribeAck` (#31, thanks @ilyalavrenov).
 * `Subscribe` and `Unsubscribe` split lists longer than `MaxSymbolsPerControlMessage` (500) across several messages, as the Rust and C++ clients do, instead of sending one unbounded line. Add `SubscriptionRequestMsg.Partial`. Write errors from `Subscribe` are now wrapped.
 * Control messages are written one at a time, so the messages of a split request cannot be interleaved with another goroutine's, and short writes are completed instead of failing. If a split request fails partway, `PartialSendError` says how many symbols the gateway already holds.
 * When a `subscribe`, `unsubscribe`, or `start_session` message is only partly written, the client closes the connection. Later calls return `ErrNotConnected` instead of appending to the unfinished line.
 * Fix a data race between `Stop` and a concurrent `Start`, `Subscribe`, `Unsubscribe`, or `Authenticate`, which could panic in `Start`. `Stop` still interrupts a blocked write.
 * `Start` wraps the error from reading the gateway's metadata, so `errors.Is` can match causes such as `ErrMetadataTooLarge`.

#### `dbn-go-file`

 * `split` writes each output file with the source's DBN version. Records are copied unchanged, but every output was labelled version 2, so output from version 1 or version 3 input was mislabelled, and version 3 statistics and definition records in it were decoded wrongly.
 * `split` keeps at most 256 output files open, reopening them in append mode as needed, instead of one per instrument and day. Files with more instruments than the open-file limit now split, and errors closing an output are reported. Where the system's limit is lower than 256, `split` closes its least recently used output and retries.

#### `dbn-go-tui`

 * Press `x` on the Downloads page to cancel the selected download. It is marked `cancelled`, its partial file is removed, and cancelled or failed downloads can be queued again (#5, #33, thanks @mfelker).
 * Downloads are saved to `<job ID>/<file name>` under the working directory, each through its own temporary file. Two jobs with the same file names, such as `metadata.json`, no longer overwrite each other. A job ID that is not a plain directory name is refused.
 * The Jobs page fetches each job's details, and keeps the list when some cannot be fetched.

#### MCP data server: the cache

 * `fetch_range` keeps the downloaded DBN (`.dbn.zst`) beside each Parquet file and records the Parquet writer version and the DBN's SHA-256 in the manifest. When the writer changes, entries are rebuilt from the DBN at startup instead of being fetched and billed again. `list_cache` reports `dbn_size_bytes` and `parquet_writer_version`, `total_size_bytes` includes the DBN, and `clear_cache` removes it.
 * Parquet files and manifests are written to a temporary file and renamed into place. A failed refresh leaves the previous data intact, and `query_cache` never reads a half-written file. Failing to write a manifest is now an error, not a logged warning.
 * A cached file is a hit only when its manifest matches the requested symbols, symbology types, and dates. Two spellings of the same time, such as `+0100` and `+01:00`, now match; before, the second failed with `conflicting cache entry`.
 * A cached file with no usable manifest is reported as unverified, and `fetch_range` with `force=true` replaces it. The old file is not overwritten or deleted, because different queries can share a file name. It is renamed to end in `.parquet.unverified`, which keeps it on disk but out of the views, and `clear_cache` removes it.
 * A forced `fetch_range` and an ordinary one for the same query, made at the same time, share one download. Before, each downloaded the data and it was billed twice.
 * A cached file that cannot be read is an error that says to fetch again with `force=true`. It used to be reported as a `cache_hit` with zero records.
 * Caches from v0.11.0 keep working. `imbalance` files that store `auction_time` as an integer, and `statistics` files that declare `sequence` as 16-bit, are converted in the views, so they can be queried alone or beside new files. A sequence number above 65535 in such a statistics file cannot be recovered; fetch the range again with `force=true` to replace it. Entries stored under unencoded file names (symbols containing `:`, for example) are renamed on their next use; before, they were fetched again and counted twice.
 * A directory that DuckDB cannot read no longer removes every view or stops the server from starting. Its views are left out, and the reason appears in `list_cache` (`view_error`) and `describe_cache` (`error`). This includes a directory where only one file is unreadable, such as an empty file left by an interrupted fetch.

#### MCP data server: queries, limits, and flags

 * Each cached `{dataset}/{schema}` has two views: the raw one (`"XNAS.ITCH/trades"`, nanosecond timestamps) and a plain-named alias (`xnas_itch_trades`) whose timestamps are `TIMESTAMPTZ`, so `date_trunc`, `extract`, and `time_bucket` work without a cast or quoting. `list_cache` reports the alias as `alias_view`.
 * Add a `describe_cache` tool that lists each view's column names and DuckDB types, optionally for one view. The `query_cache` description now explains the two views, NULL values, and which statements are accepted.
 * `query_cache` accepts `DESCRIBE`, `SUMMARIZE`, `SHOW TABLES`, FROM-first `SELECT`, and `VALUES`. Statements are checked by the DuckDB engine through ntduckbox instead of a regex on the host, and a rejection says whether it was a forbidden statement, blocked file access, or a binding error.
 * A truncated `query_cache` result says which limit applied, the row cap or the 10 MB size cap. Result size and elapsed time are logged per query.
 * One `query_cache` call runs at a time. A call that waits more than 5 seconds for another returns a "still running, retry shortly" error instead of queueing until the 30-second timeout.
 * Add `--max-session-cost` (default $10), the total estimated cost of all `fetch_range` queries while the server runs, and `--max-query-bytes` (default 1 GiB), the billable size of one query. Before, only the per-query `--max-cost` applied, so repeated or forced queries were unbounded, as were zero-cost queries on flat-rate plans.
 * `--cache-db` is accepted again as a deprecated flag that does nothing. It was documented through v0.11.0, and launch configurations that passed it had stopped working.
 * Requires an ntduckbox newer than v0.2.2.

#### Both MCP servers

 * Origins listed with `--sse-allow-origin` may send the `MCP-Protocol-Version` header. Browser clients built on the MCP TypeScript SDK send it after initialization.
 * Add an optional bearer token for SSE with `--sse-token-file` or `DBN_GO_MCP_SSE_TOKEN`. Listening beyond localhost without one logs a warning.

#### Security

 * **MCP over SSE.** The SSE transport accepted requests from any web page the user visited, which could call tools including `fetch_range` and `clear_cache`. Requests that carry an `Origin` header, or that `Sec-Fetch-Site` marks as cross-site, are now refused unless allowed with `--sse-allow-origin`, and the wildcard `Access-Control-Allow-Origin` header is no longer sent.
 * **`clear_cache` outside the cache.** It accepted `.` and `..` as dataset or schema names and could delete every `*.json` and `*.parquet` file up to the top of `$HOME` with the default cache location. Both names are rejected, and files are only removed from `{cache}/{dataset}/{schema}` directories.
 * **`fetch_range` outside the cache.** The caller's `symbols` went into the cache file name unchanged, so `../` in a symbol wrote files outside the cache. Symbols and dates are now percent-encoded. This also fixes symbols containing `/` being cached in a subdirectory that `query_cache` never read.
 * **Symlinks in the cache.** `clear_cache` and `fetch_range` work through an `os.Root` opened on the cache directory and refuse a `{dataset}` or `{schema}` directory that is a symlink.
 * **`split` outside the destination.** `dbn-go-file split` joined the source file's dataset and symbols into output paths unchanged, so a crafted DBN file could write outside the destination. Both are now percent-encoded, including the trailing dots and spaces that Windows drops.
 * **Symlinks in output directories.** `dbn-go-file split`, `hist.DownloadJob`, `hist.DownloadJobFile`, and `dbn-go-tui` downloads followed a symlink already in the output tree. Directories and files are now created through an `os.Root` opened on the destination.
 * **Trusting the batch file listing.** `dbn-go-tui` used the URL, file name, size, and hash from the listing as given. The API key is now sent only over HTTPS to `databento.com` hosts and is dropped on redirects elsewhere, file names must be plain names, and a file is kept only if its size and SHA-256 hash match. Failed downloads no longer leave `.tmp` files behind.
 * **Oversized metadata.** `ReadMetadata` buffered whatever length the DBN prelude declared, so a few kilobytes of zstd input, or a hostile live gateway, could force gigabytes of allocation. The length is now capped by `MaxMetadataLength`.
 * **Unbounded live handshake.** `Authenticate` read gateway control lines with no size limit and no deadline. Lines longer than `MAX_STR_LENGTH` return `ErrControlMessageTooLong`, and the handshake is bounded by `LiveConfig.AuthTimeout` (default `AUTH_TIMEOUT`, 30s).
 * **Dependency.** `dbn-go-slurp-docs` updates `github.com/gobwas/ws` to v1.5.0 for [GO-2026-6940](https://pkg.go.dev/vuln/GO-2026-6940), an unbounded allocation from a peer-declared WebSocket frame length, reachable through chromedp.

#### Tooling

 * Every CLI reports its VCS revision (with `-dirty` when modified), commit time, Go version, and `GOOS/GOARCH` in `--version` (`-version` on `dbn-go-slurp-docs`). `dbn-go-file` and `dbn-go-hist` add a `version` subcommand with `--json` / `-j` (#16, #32, thanks @mfelker).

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

  * [MCP enhancements](./cmd/dbn-go-mcp-meta/README.md)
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

  * [MCP enhancements](./cmd/dbn-go-mcp-meta/README.md)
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

 * Improve metadata tools in [MCP server](./cmd/dbn-go-mcp-meta/README.md)
 * Fix `FieldDetail.TypeName` JSON field name, which broke `dbn_hist.GetFields`
 * Add `dbn-go-slurp-docs` to GoReleaser

## v0.7.0 (2026-02-10)

 * Add `dbn-go-slurp-docs` for [docs for LLMs](https://github.com/NimbleMarkets/dbn-go/blob/v0.12.0/cmd/README.md#dbn-go-slurp-docs)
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

 * Added `dbn-go-mcp` [MCP server](./cmd/dbn-go-mcp-meta/README.md)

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
