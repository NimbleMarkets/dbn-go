# `dbn-go` Tools

This directory contains command-line tools that use the `dbn-go` library to interact with the Databento API.

It includes:
 * [`dbn-go-chart`](#dbn-go-chart): a CLI to chart DBN files in the terminal, as images, or as ECharts
 * [`dbn-go-file`](#dbn-go-file): a CLI to process DBN files
 * [`dbn-go-hist`](#dbn-go-hist): a CLI to use the Historical API
 * [`dbn-go-live`](#dbn-go-live): a simple Live API feed handler
 * [`dbn-go-live-server`](#dbn-go-live-server): a local Live API server that replays DBN files
 * [`dbn-go-slurp-docs`](#dbn-go-slurp-docs): a tool to scrape Databento docs for offline use
 * [`dbn-go-tui`](#dbn-go-tui): a TUI for your Databento account


There are two [Model Context Protocol (MCP)](https://www.anthropic.com/news/model-context-protocol) servers for Databento services.  This allows tools like [Claude Desktop](https://claude.ai/download) to query Databento Metadata or Claude Code to load market data into a database for querying.  Each tool has their own page:
 * [`dbn-go-mcp-meta`](./dbn-go-mcp-meta/README.md): Metadata-only MCP server (no billing risk)
 * [`dbn-go-mcp-data`](./dbn-go-mcp-data/README.md): Database-Backed Data Ingestion MCP server

----

----

## Installation

These tools are available as:

 * Binaries from the [`dbn-go` releases page](https://github.com/NimbleMarkets/dbn-go/releases)

 * Homebrew packages via:
   * `brew install NimbleMarkets/homebrew-tap/dbn-go`
   * `brew install --cask NimbleMarkets/homebrew-tap/dbn-go-mcp-data`

 * Docker multi-architecture images on [GitHub's Container Registry](https://github.com/NimbleMarkets/dbn-go/pkgs/container/dbn-go) at `ghcr.io/nimblemarkets/dbn-go`: 
   * Hist query: `docker run -e DATABENTO_API_KEY --rm ghcr.io/nimblemarkets/dbn-go:0.13.0 /usr/local/bin/dbn-go-hist datasets` 
   * Simple Live feed handler: `docker run -e DATABENTO_API_KEY -v $(pwd):/dbn --rm ghcr.io/nimblemarkets/dbn-go:0.13.0 /usr/local/bin/dbn-go-live -d EQUS.MINI -s ohlcv-1h -o /dbn/foo.dbn -v QQQ SPY`

 * Built-from-source to the `./bin` folder with the command `task go-build` (install [Taskfile](https://taskfile.dev)).  

 * `go install` for the tools in the root module, e.g. `go install github.com/NimbleMarkets/dbn-go/cmd/dbn-go-hist@latest`.  `dbn-go-chart`, `dbn-go-mcp-data` and `dbn-go-slurp-docs` are separate Go modules and cannot be installed with `go install`; use the release binaries, Homebrew, or build from source.

----

## `dbn-go-chart`

`dbn-go-chart` charts a DBN file, or a subset of it.  OHLCV records are drawn as candlesticks; other records as lines (bid/ask for book and BBO records, the price for trades, MBO, and statistics, the reference price for imbalances).  Charts are compiled by [`flint-ntcharts`](https://github.com/NimbleMarkets/flint-ntcharts) and drawn by [`ntcharts`](https://github.com/NimbleMarkets/ntcharts).

Output formats (`--format/-f`):

| Format | Output |
| --- | --- |
| `glyph` (default) | A text chart in the terminal: an interactive viewer that refits on resize, or printed once with `--print` (or when output is not a terminal) |
| `raster` | An image chart in the terminal (Kitty, Sixel, or iTerm2 graphics where supported, else half-block glyphs), or a PNG with `--output chart.png` (`-o -` writes it to stdout) |
| `echarts` | An [Apache ECharts](https://echarts.apache.org) chart: a standalone HTML page, or the option as `.js` or `.json` by the `--output` suffix |
| `flint` | The flint `ChartAssemblyInput` document, for `flint-tui` and other flint tools |

In the interactive viewer, `r` toggles text/raster rendering, `g` toggles graphics/glyphs, and `q` quits.

Choose the records with `--symbol/-s`, `--instrument-id/-i`, `--start`, `--end`, `--limit/-n`, and `--trades`.  Times are RFC 3339, `YYYY-MM-DD`, or epoch nanoseconds, in UTC unless zoned.  Records are indexed by `ts_recv` where they have one (as Databento's DataFrames are), else `ts_event`.  Choose what to plot with `--field/-F` (e.g. `-F mid,spread`) and `--chart candle|line`.  Long series are downsampled (candles merged) to `--max-points` per series.  With `--volume/-V`, ECharts candlesticks get a volume panel, and the tooltip shows each bar's volume; the terminal renderers have no volume panel yet.

The command also builds as WebAssembly, as [a page that charts a DBN file dropped on it](https://nimblemarkets.github.io/dbn-go/chart/).  The file is read in the browser and is not uploaded.  `task chart-web` builds the page into `bin/chart-web` and serves it locally.

A file name of `-` reads standard input; add `--zstd/-z` when it is compressed.  When there is nothing to chart, the command says why: the file has no records, its records are of a kind that is not charted (such as instrument definitions), or the filters matched nothing, in which case it names the symbols and the span of time the file does have.

```
$ dbn-go-chart --help
dbn-go-chart charts a Databento DBN file, or a subset of it.

OHLCV records are drawn as candlesticks; other records as lines of
their prices (bid/ask for book records, trade price for trades).
Use --field to choose what to plot, and --symbol, --start, --end,
and --limit to choose which records.

Output formats:
  glyph    a text chart in the terminal (interactive; --print for once)
  raster   an image chart in the terminal (Kitty, Sixel, or iTerm2
           graphics, or half-block glyphs), or a PNG file with --output
  echarts  an Apache ECharts page (HTML), script (.js), or option (.json)
  flint    the flint chart document, for flint-tui and other flint tools

In the interactive viewer, 'r' toggles text/raster, 'g' toggles
graphics/glyphs, and 'q' quits.

Usage:
  dbn-go-chart [flags] file

Examples:
  dbn-go-chart ohlcv-1d.dbn.zst
  dbn-go-chart -s AAPL --start 2024-01-02 --end 2024-01-03 trades.dbn
  dbn-go-chart -F mid,spread -n 5000 --print mbp-1.dbn
  dbn-go-chart -f raster -o chart.png ohlcv-1m.dbn
  dbn-go-chart -f echarts -o chart.html -s ESM4 --volume ohlcv-1h.dbn

Flags:
  -c, --chart string           Chart type: auto, candle, or line (default "auto")
      --end string             Only chart records before this time (RFC 3339, YYYY-MM-DD, or epoch nanoseconds; UTC if no zone)
  -F, --field strings          Fields to plot as lines: price, size, bid, ask, mid, spread, bid_sz, ask_sz, open, high, low, close, volume, ref_price, quantity (default depends on the schema)
  -f, --format string          Output format: glyph (terminal text chart), raster (terminal image or PNG), echarts (HTML/JS/JSON), flint (flint chart JSON) (default "glyph")
  -H, --height int             Chart height: cells for terminal output, pixels for PNG and ECharts (default: terminal size, or 700)
  -h, --help[=true|false]      help for dbn-go-chart
  -i, --instrument-id uints    Only chart these instrument IDs; repeatable or comma-separated (default [])
  -n, --limit int              Stop after this many matching records (0 is no limit)
      --max-points int         Downsample lines (or merge candles) beyond this many points per series (default 2000; 20000 for echarts; -1 is no limit)
  -o, --output string          Output file; '-' is stdout. raster writes a PNG; echarts writes HTML, or JS/JSON by .js/.json suffix
  -p, --print[=true|false]     Print the chart once instead of opening the interactive viewer
      --start string           Only chart records at or after this time (RFC 3339, YYYY-MM-DD, or epoch nanoseconds; UTC if no zone)
  -s, --symbol strings         Only chart these symbols (or instrument IDs); repeatable or comma-separated
  -t, --title string           Chart title (default describes the data)
      --trades[=true|false]    Only chart trade events (Action 'T') of MBO and MBP records
  -v, --verbose[=true|false]   Verbose output
      --version[=true|false]   version for dbn-go-chart
  -V, --volume[=true|false]    Add a volume panel under candlesticks, with volume in the tooltip (echarts output)
  -W, --width int              Chart width: cells for terminal output, pixels for PNG and ECharts (default: terminal size, or 1200)
  -z, --zstd[=true|false]      Input is zstd (useful for handling zstd on stdin)
```

----

## `dbn-go-file`

`dbn-go-file` is a command-line tool to process DBN files.  You can see an example of exercising it in [this script file](../tests/exercise_dbn-go-file.sh).

```
$ dbn-go-file --help

dbn-go-file processes Databento DBN files

Usage:
  dbn-go-file [command]

Available Commands:
  completion  Generate the autocompletion script for the specified shell
  help        Help about any command
  json        Prints the specified files' records as JSON
  metadata    Prints the specified file's metadata as JSON
  parquet     Writes the specified files' records as parquet
  split       Splits Databento download folders into "<feed>/<instrument_id>/Y/M/D/feed-YMD.type.dbn.zst"
  version     Prints version, revision, and build information

Flags:
  -h, --help      help for dbn-go-file
  -v, --verbose   Verbose output
      --version   version for dbn-go-file

Use "dbn-go-file [command] --help" for more information about a command.
```


### `dbn-go-file parquet`

`dbn-go-file parquet` writes a [Parquet file](https://parquet.apache.org) beside each DBN file it is given.  The file has the layout of the one the `to_parquet` function [in Databento's Python SDK](https://databento.com/docs/api-reference-historical/helpers/dbn-store-to-parquet?historical=python&live=python&reference=python) writes with its defaults, which is that of the Parquet encoder in Databento's DBN library:

 * The columns are the record's fields under Databento's names and in Databento's order, the order of its CSV.  The first is `ts_recv`, or `ts_event` for a record without one, such as an OHLCV bar.  A `ts_out` column follows the record's fields when the data has it, and the last column is `symbol`.
 * Timestamps are UTC nanoseconds and prices are 64-bit floats.  An undefined one is null: `UNDEF_PRICE` prices (for example `bid_px_00` on a one-sided book, or `price` in a `bbo-1m` interval with no trade), and `UNDEF_TIMESTAMP` or any other timestamp too large for a signed 64-bit integer.
 * `symbol` is looked up at the record's `ts_recv` when the schema has one, and at `ts_event` for OHLCV bars.  It is null for an instrument the file's metadata maps to no symbol on that day.
 * Every other column is required, that is, it cannot be null.  A character field such as `action` or `side` is a string of one character, and an empty string where the record has none.
 * A file keeps the columns of its own DBN version.  Statistics of DBN version 1 or 2 have a 32-bit `quantity`, and those of version 3 a 64-bit one.  Instrument definitions of version 1 or 2 have the four fields that version 3 dropped, such as `trading_reference_price`, and those of version 3 have the `leg_` fields of a multi-leg instrument.
 * The file is compressed with Zstandard, and carries the DBN metadata as JSON under the key `databento:metadata`.

Two keys that the Python SDK also writes are left out: `ARROW:schema`, which repeats the Parquet schema for Arrow readers, and `pandas`, which tells `pandas.read_parquet` to make the first column the index.  With pandas, call `set_index` on the first column for the same result.

Every schema is converted: `mbo`, `mbp-1`, `mbp-10`, `tbbo`, `trades`, `ohlcv-1s`, `ohlcv-1m`, `ohlcv-1h`, `ohlcv-1d`, `ohlcv-eod`, `definition`, `statistics`, `status`, `imbalance`, `cmbp-1`, `cbbo-1s`, `cbbo-1m`, `tcbbo`, `bbo-1s` and `bbo-1m`. A file of mixed schemas, such as a capture of a live session, is not: it has no one set of columns.

The included [`dbn_to_parquet.py`](../dbn_to_parquet.py) script writes the same file with the Python SDK (version 0.91 or later, which is when its layout became this one), to compare the two:

```sh
./dbn_to_parquet.py tests/data/test_data.ohlcv-1s.dbn
parquet cat tests/data/test_data.ohlcv-1s.dbn.parquet > py.parquet.txt

dbn-go-file parquet tests/data/test_data.ohlcv-1s.dbn
parquet cat tests/data/test_data.ohlcv-1s.dbn.parquet > go.parquet.txt

diff py.parquet.txt go.parquet.txt
```

Parquet is a common columnar data persistance format.  For example, DuckDB [natively supports](https://duckdb.org/docs/data/parquet/overview.html) Parquet files:

```sh
$ dbn-go-file parquet tests/data/test_data.ohlcv-1s.dbn
$ duckdb mycandles.duckdb
D CREATE TABLE mycandles AS SELECT * FROM './tests/data/test_data.ohlcv-1s.dbn.parquet';
D SELECT * FROM mycandles;
┌──────────────────────────┬───────┬──────────────┬───────────────┬──────────┬──────────┬──────────┬──────────┬────────┬─────────┐
│         ts_event         │ rtype │ publisher_id │ instrument_id │   open   │   high   │   low    │  close   │ volume │ symbol  │
│ timestamp with time zone │ uint8 │    uint16    │    uint32     │  double  │  double  │  double  │  double  │ uint64 │ varchar │
├──────────────────────────┼───────┼──────────────┼───────────────┼──────────┼──────────┼──────────┼──────────┼────────┼─────────┤
│ 2020-12-28 08:00:00-05   │    32 │            1 │          5482 │ 372025.0 │ 372050.0 │ 372025.0 │ 372050.0 │     57 │ ESH1    │
│ 2020-12-28 08:00:01-05   │    32 │            1 │          5482 │ 372050.0 │ 372050.0 │ 372050.0 │ 372050.0 │     13 │ ESH1    │
└──────────────────────────┴───────┴──────────────┴───────────────┴──────────┴──────────┴──────────┴──────────┴────────┴─────────┘
```

### `dbn-go-file split`

`dbn-go-file split` is a command to split Databento download folders into a more manageable structure.  It will create a directory structure like `<feed>/<instrument_id>/Y/M/D/feed-YMD.type.dbn.zst`.   You can pass it a list of files and it will organize them into the appropriate directories.  Here's an example running it on the test data directory:

```sh
dbn-go-file split -v --dest tests/split ./tests/data/*.dbn
writing to 'tests/split/XNAS.ITCH/MSFT/2021/10/04/MSFT.20211004.definition.dbn.zst'
writing to 'tests/split/XNAS.ITCH/MSFT/2021/10/05/MSFT.20211005.definition.dbn.zst'
writing to 'tests/split/GLBX.MDP3/ESH1/2020/12/28/ESH1.20201228.ohlcv-1s.dbn.zst'
writing to 'tests/split/GLBX.MDP3/ESH1/2020/12/28/ESH1.20201228.ohlcv-1s.dbn.zst'
```

----

## `dbn-go-hist`

`dbn-go-hist` is a command-line tool to interact with the Databento Historical API.  You can see an example of exercising it in [this script file](../tests/exercise_dbn-go-hist.sh).  It requires your [Databento API Key](https://databento.com/portal/keys). Give it with `--key`, or name a file that holds it with `--key-file`, which keeps the key out of your shell history. The `DATABENTO_API_KEY` and `DATABENTO_API_KEY_FILE` environment variables do the same. When more than one is set, `--key` wins, then `--key-file`, then `DATABENTO_API_KEY_FILE`, then `DATABENTO_API_KEY`.

*CAUTION: This program may incur billing!*

```
$ dbn-go-hist --help
dbn-go-hist queries the Databento Historical API.

Usage:
  dbn-go-hist [command]

Available Commands:
  completion        Generate the autocompletion script for the specified shell
  cost              Queries Databento Hist for the cost and size of a GetRange query
  dataset-condition Queries Databento Hist for condition of a dataset
  dataset-range     Queries Databento Hist for date range of a dataset
  datasets          Queries Databento Hist for datasets and prints them
  download-job      Downloads the files of a Databento Hist batch job
  fields            Queries Databento Hist for fields of a schema/encoding and prints them
  files             Lists files for the given Databento Hist JobID
  get-range         Download a range of data from the Hist API
  help              Help about any command
  jobs              Lists Databento Hist jobs
  publishers        Queries Databento Hist for publishers and prints them
  resolve           Resolve symbols via the Databento Symbology API
  schemas           Queries Databento Hist for publishers and prints them
  submit-job        Submit a data request job to the Hist API
  tui               dbn-go-hist TUI
  unit-prices       Queries Databento Hist for unit prices of a dataset
  version           Prints version, revision, and build information

Flags:
  -h, --help              help for dbn-go-hist
  -k, --key string        Databento API key (or use DATABENTO_API_KEY envvar)
      --key-file string   File to read Databento API key from (or use DATABENTO_API_KEY_FILE envvar)
  -v, --version           version for dbn-go-hist

Use "dbn-go-hist [command] --help" for more information about a command.
```

Simple invocation:

```sh 
$ dbn-go-hist datasets
ARCX.PILLAR
DBEQ.BASIC
EPRL.DOM
EQUS.MINI
EQUS.SUMMARY
GLBX.MDP3
IEXG.TOPS
IFEU.IMPACT
MEMX.MEMOIR
NDEX.IMPACT
OPRA.PILLAR
XASE.PILLAR
XBOS.ITCH
XCHI.PILLAR
XCIS.TRADESBBO
XNAS.BASIC
XNAS.ITCH
XNYS.PILLAR
XPSX.ITCH

$ dbn-go-hist schemas -d EQUS.MINI --json
["mbo","mbp-1","mbp-10","tbbo","trades","ohlcv-1s","ohlcv-1m","ohlcv-1h","ohlcv-1d","definition","status"]
```

----

## `dbn-go-live`

`dbn-go-live` is a command-line tool to subscribe to a Live Databento stream and write it to a file.   It requires your [Databento API Key](https://databento.com/portal/keys) to be set with `--key` or preferably via the `DATABENTO_API_KEY` environment variable.

*CAUTION: This program incurs billing!*

```
$ dbn-go-live --help
usage: dbn-go-live -d <dataset> -s <schema> [opts] symbol1 symbol2 ...

  -d, --dataset string          Dataset to subscribe to
  -e, --encoding dbn.Encoding   Encoding of the output ('dbn', 'csv', 'json') (default dbn)
  -g, --gateway string          Live gateway host (default: derived from dataset, e.g. xnas-itch.lsg.databento.com)
  -h, --help                    Show help
  -k, --key string              Databento API key (or set 'DATABENTO_API_KEY' envvar)
  -o, --out string              Output filename for DBN stream ('-' for stdout)
  -p, --port uint16             Live gateway port (default: 13000)
  -s, --schema stringArray      Schema to subscribe to (multiple allowed)
  -i, --sin dbn.SType           Input SType of the symbols. One of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default raw_symbol)
  -n, --snapshot                Enable snapshot on subscription request
  -t, --start string            Start time to request as ISO 8601 format (default: now)
  -v, --verbose                 Verbose logging
      --version                 Show version
```

Simple invocation:
```
$ dbn-go-live -d EQUS.MINI -s ohlcv-1h -o foo.dbn -v QQQ SPY
```

Connecting to a non-default gateway, such as a local test or replay server:
```
$ dbn-go-live -d EQUS.MINI -s ohlcv-1h -o foo.dbn --gateway 127.0.0.1 --port 13000 QQQ SPY
```

Simple Docker invocation:

```
$ docker run -it --rm \
    -e DATABENTO_API_KEY \
    -v $(pwd):/dbn \
    ghcr.io/nimblemarkets/dbn-go:0.13.0 \
    /usr/local/bin/dbn-go-live -d EQUS.MINI -s ohlcv-1h -o /dbn/foo.dbn -v QQQ SPY
```

----

## `dbn-go-live-server`

`dbn-go-live-server` is a local server that speaks the Databento Live (LSG) wire protocol.  It has two subcommands:
 * `replay` ( also the default when invoked without a subcommand): replays one or more DBN files on disk with configurable pacing, clock, and timestamp remapping.
 * `stream`: fans out a live DBN stream (from stdin `-`, a named pipe/FIFO, or files) to connected clients.  In Go code, [`dbn_live.StreamServer`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#StreamServer) can also be fed directly from a message bus or a [`dbn.RecordSource`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#RecordSource) via `Publish` and `IngestSource`.

Point any Live client at it, such as `dbn-go-live`, `dbn_live.LiveClient`, or Databento's official Python, Rust, and C++ clients, to test your code without a real gateway.  It does not need a Databento account and does not incur billing.

Files and streams can be plain or zstd-compressed DBN (v1, v2, or v3).  The server always sends DBN v3.

In `replay` mode, each file must hold a single schema; records from many files and subscriptions are merged by timestamp.  Files with a mixed schema, such as anything recorded from the Live API (including `dbn-go-live -o out.dbn` output), are not routable in `replay` mode (split them by schema first, or serve them with `dbn-go-live-server stream`, which routes by record `RType` and resolves in-band `SymbolMappingMsg` records).

```
$ dbn-go-live-server --help
dbn-go-live-server speaks Databento's Live (LSG) wire protocol to replay DBN files ('replay') or fan out a live DBN stream ('stream'). Running without a subcommand defaults to 'replay'.

Usage:
  dbn-go-live-server [command] [flags] [file-or-glob ...]
  dbn-go-live-server [command]

Available Commands:
  completion  Generate the autocompletion script for the specified shell
  help        Help about any command
  replay      Replay one or more DBN files with configurable pacing, clock, and timestamp remapping
  stream      Fan out a live DBN stream (from stdin '-', a named pipe, or files) to connected clients

Flags:
  -k, --api-key string             Require this API key (default: accept any well-formed key)
      --at-end string              When the data runs out: 'hold', 'loop', or 'close' (default "hold")
      --clock string               Playback clock: 'shared' (one clock for all clients) or 'session' (one per connection) (default "shared")
  -f, --file stringArray           DBN file or glob to replay (multiple allowed; positional args also accepted)
  -h, --help                       help for dbn-go-live-server
  -l, --listen string              Address to listen on (default "127.0.0.1:13000")
  -r, --rate float                 Playback rate relative to recorded time; 0 is as fast as possible (and forces --clock session) (default 1)
      --remap string               Timestamp remapping: 'none', 'today', or a duration such as '-72h' (default "none")
      --slow-reader-lag duration   Lag after which a client is treated as a slow reader (default 5s)
      --start string               Playback start: 'now', or an ISO 8601 timestamp (default: first record)
  -v, --verbose                    Verbose logging
      --version                    version for dbn-go-live-server
```

Replay a file, then read it with `dbn-go-live` from another terminal:
```
$ dbn-go-live-server replay -f tests/data/test_data.mbp-1.v3.dbn.zst
$ dbn-go-live -g 127.0.0.1 -p 13000 -d GLBX.MDP3 -s mbp-1 -o foo.dbn ESH1
```

Or stream a DBN feed from stdin (or a named pipe):
```
$ dbn-go-live-server stream -z --at-end close < tests/data/test_data.mbp-1.v3.dbn.zst &
$ dbn-go-live -g 127.0.0.1 -p 13000 -d GLBX.MDP3 -s mbp-1 -o foo.dbn ESH1
```

`stream` listens as soon as it starts, before its input has produced anything, so a client can connect and subscribe first and wait.  Its symbols are resolved when the stream's metadata arrives.  With `--wait-for-client` (the default), no records are consumed until the first client has started its session.

Clients subscribe by dataset, schema, and symbols, which the server resolves with the symbol mappings in the files.  Unknown symbols and schemas with no files are reported as the real gateway reports them.  Subscriptions and unsubscriptions made before or after the session starts (including `ALL_SYMBOLS` and multi-part `is_last=0` requests) are supported.

### Authentication

Without `--api-key`, the server accepts any well-formed CRAM reply, so any API key works.  With `--api-key`, which must be 32 characters like a real key, it checks the reply exactly as the real gateway does.  A dataset with no matching files is rejected as an authentication failure.  The key is checked before the dataset, so a bad key on an unknown dataset reports `Authentication failed.`  A client that has not authenticated within 30 seconds is disconnected.

Only the DBN encoding is served.  Authentication requests for the JSON or CSV encodings are rejected.

### Time Control

Four flags control playback.  `--rate` changes only the pacing, never the timestamp values.

| Flag | Values | Meaning |
|---|---|---|
| `--rate` | `1` (default), a positive number, or `0` | Playback speed relative to recorded time.  `0` is as fast as the client reads, and forces `--clock session`. |
| `--start` | first record (default), an ISO 8601 timestamp, or `now` | Where playback begins.  `now` is the current UTC time of day on the first recorded UTC day. |
| `--remap` | `none` (default), `today`, or a duration such as `-72h` | How timestamps are rewritten on the wire.  `today` moves the first recorded UTC day to today, keeping the time of day; a duration shifts by a fixed amount. |
| `--clock` | `shared` (default) or `session` | `shared`: one clock starts when the server launches and clients join wherever it is, like the real gateway.  `session`: each connection plays from `--start`. |
| `--at-end` | `hold` (default), `loop`, or `close` | What happens when the data runs out. |

There are two typical combinations:

 * *It's live right now*: `--start now --remap today --rate 1`.  Clients see the recorded session's current time of day, dated today, advancing in real time.
 * *Fast, exact test replay*: `--rate 0 --remap none`.  Each client gets all of the data as fast as it reads.  The same files and flags yield byte-identical DBN metadata and records on every run; session IDs, CRAM challenges, and heartbeats are excluded.

Details:

 * There is one timeline per dataset, spanning all of its files.  Gaps, such as overnight or between files, are played in real time rather than skipped.  With multi-day data, `--start now` and `--remap today` use the first recorded day.
 * `--remap` shifts absolute event timestamps: header `ts_event`, `ts_recv`, `ts_ref`, imbalance `auction_time`, symbol-mapping `start_ts` and `end_ts`, and the metadata `start`.  It does not shift `ts_in_delta`, instrument `expiration` and `activation`, or timestamps that are `0` or undefined.
 * `--at-end hold` keeps sessions open, sending only heartbeats, like a quiet real gateway.  `loop` restarts the data, adding the timeline's length (rounded up to whole days) to the offset on each lap so timestamps never go backwards.  `close` sends a system message that the replay finished and then closes the connection; a real gateway never does this on its own.  Under `--clock session`, `--at-end` applies to each session separately.
 * A client that falls more than `--slow-reader-lag` behind receives a slow-reader warning system message, and the feed is not paused for other clients.  With `slow_reader_behavior=skip`, the server may drop records for that client.  With `--rate 0` there is no slow-reader handling, since the client sets the pace.

Using it for a quick test replay, such as in a script:
```
$ dbn-go-live-server -f 'tests/data/*.mbp-1.v3.dbn.zst' --rate 0 --remap none --at-end close -l 127.0.0.1:13999 &
$ dbn-go-live -g 127.0.0.1 -p 13999 -d GLBX.MDP3 -s mbp-1 -o out.dbn ESH1
```
You can see this exercised in [this script file](../tests/exercise_dbn-go-live-server.sh).

The server listens on `127.0.0.1` by default.  Inside a Docker container, listen on all interfaces with `--listen 0.0.0.0:13000` so that clients outside the container can reach it.

----

## `dbn-go-slurp-docs`

`dbn-go-slurp-docs` is a tool to scrape the Databento documentation website and generate a coding-agent-focused documentation corpus. It uses Chrome/Chromium to fetch pages and extract content including code examples in multiple languages (Python, Rust, C++, C).

```
$ dbn-go-slurp-docs --help

Usage of dbn-go-slurp-docs:
  -delay duration
        Base delay between requests (default 3s)
  -fetch
        Fetch page content (requires Chrome)
  -generate-sitemap
        Generate sitemap from Databento docs (requires Chrome)
  -no-resume
        Don't resume from previous run
  -output string
        Output directory for documentation corpus (default "docs-databento")
  -v    Verbose logging
  -version
        Show version
```

### Usage

The tool works in two phases:

**1. Generate the sitemap** (requires Chrome):
```sh
dbn-go-slurp-docs -generate-sitemap docs-databento
```

**2. Fetch and process documentation** (requires Chrome):
```sh
dbn-go-slurp-docs -fetch docs-databento
```

Or combine both steps:
```sh
dbn-go-slurp-docs -generate-sitemap -fetch docs-databento
```

### Output Structure

The tool creates a structured documentation corpus:

```
docs-databento/
├── README.md                    # Root index with all sections
├── databento-docs-sitemap.xml.gz # Compressed sitemap
├── .slurp-progress.json         # Progress tracking for resume
├── schemas-and-data-formats/
│   ├── index.md                 # Section index
│   ├── ohlcv.md                 # Individual page summaries
│   └── mbo.md
├── api-reference-historical/
│   ├── index.md
│   └── ...
└── ...
```

Each page summary includes:
- **Overview**: Brief description of the topic
- **Contents**: Table of contents from headings
- **Code Examples**: Organized by language (Python, Rust, C++, C, HTTP)
- **Key Concepts**: Important terminology
- **Developer Notes**: Usage patterns and integration points

### Resume Support

The tool supports resumable fetching. If interrupted, run again with the same output directory to continue where it left off:

```sh
dbn-go-slurp-docs -fetch docs-databento          # Interrupted
dbn-go-slurp-docs -fetch docs-databento          # Resumes automatically
```

Use `-no-resume` to start fresh:
```sh
dbn-go-slurp-docs -fetch -no-resume docs-databento
```

### Chrome Path

The tool auto-detects Chrome/Chromium on macOS and Linux. To specify a custom path:

```sh
export CHROME_PATH=/path/to/chrome
dbn-go-slurp-docs -fetch docs-databento
```

----

## `dbn-go-tui`

`dbn-go-tui` is a terminal user interface for your Databento account.  It requires your [Databento API Key](https://databento.com/portal/keys) to be set with `--key` or preferably via the `DATABENTO_API_KEY` environment variable.  The TUI may also be invoked via `dbn-go-hist tui`.

```
$ export DATABENTO_API_KEY=<your key>
$ dbn-go-tui --help

usage: ./bin/dbn-go-tui [options]

  -h, --help         Show help
  -k, --key string   Databento API key (or set 'DATABENTO_API_KEY' envvar)
  -l, --limit int    Limit maximum concurrent downloads (default 4)
      --version      Show version
  
$ dbn-go-tui
```

It has four main pages.  See the bottom of each page for key bindings.

| <!-- --> | <!-- --> |
|----------|----------|
| **Jobs** | List your batch jobs and their files, then download them |
| **Downloads** | Status of the Downloads from the Jobs page |
| **Datasets** | List datasets, their schemas, and costs |
| **Publishers** | List publishers and their datasets |

Downloads are saved to `<job ID>/<file name>` under the current working directory.

Here are some screenshots of each TUI page:

<p><b>Jobs</b><br>
<img src="./dbn-go-tui/tui_jobs.png"  alt="Jobs TUI Page" width="50%"/>
</p>

<p><b>Downloads</b><br>
<img src="./dbn-go-tui/tui_downloads.png"  alt="Downloads TUI Page" width="50%"/></p>

<p><b>Datasets</b><br>
<img src="./dbn-go-tui/tui_datasets.png"  alt="Datasets TUI Page" width="50%"/></p>

<p><b>Publishers</b><br>
<img src="./dbn-go-tui/tui_publishers.png"  alt="Publishers TUI Page" width="50%"/></p>

