---
title: "dbn-go-chart"
weight: 25
---

# dbn-go-chart

`dbn-go-chart` charts a [Databento DBN](https://databento.com/docs/knowledge-base/new-users/dbn-encoding) file, or a part of it. It draws in the terminal, writes a PNG, or writes a web page. It reads a file and calls no API, so it needs no API key and costs nothing.

**[Try it in your browser](https://nimblemarkets.github.io/dbn-go/chart/)**: drop a DBN file on the page, or open one of its made-up samples. The file is read in your browser and is not uploaded.

OHLCV records are drawn as candlesticks. Other records are drawn as lines: the bid and ask for book and BBO records, the price for trades, MBO and statistics, and the reference price for imbalances.

## Quick Start

```sh
# Open a chart in the terminal; q quits
dbn-go-chart ohlcv-1d.dbn.zst

# Print the chart once, instead of opening the viewer
dbn-go-chart --print mbp-1.dbn.zst

# One symbol, over one day
dbn-go-chart -s AAPL --start 2024-01-02 --end 2024-01-03 trades.dbn

# The mid price and the spread of the first 5000 records
dbn-go-chart -F mid,spread -n 5000 --print mbp-1.dbn

# A PNG
dbn-go-chart -f raster -o chart.png ohlcv-1m.dbn

# A web page with a volume panel
dbn-go-chart -f echarts -o chart.html -s ESM4 --volume ohlcv-1h.dbn

# From standard input
zstd -dc bbo-1m.dbn.zst | dbn-go-chart --print -
```

A printed chart of the bid and ask in a BBO file looks like this, in color in a terminal:

```
$ dbn-go-chart --print -W 64 -H 12 bbo-1m.dbn.zst
    │                  ⢀⡠⠤⣀⣀
    │                ⡠⠔⠁    ⠉⠉⠒⠒⠢⠤⢄⣀⡀                  ⢀⣀⣀⣀⠤⠤⠤⠒⠒
3705│             ⢀⠔⠊ ⢀⠔⠊⠉⠒⠒⠒⠤⠤⢄⣀⣀⡀ ⠈⠉⠉⠒⠒⠤⠤⣀⣀⣀⠤⠤⠤⠒⠒⠒⠊⠉⠉⠁     ⢀⣀⣀
    │          ⢀⡠⠊⠁⢀⡠⠊⠁           ⠈⠉⠉⠑⠒⠒⠤⠤⠤⣀⣀⣀⡠⠤⠤⠤⠤⠔⠒⠒⠒⠒⠊⠉⠉⠉⠉⠁
3704│        ⡠⠔⠁ ⡠⠔⠁
    │     ⢀⠔⠊ ⢀⠔⠊
    │  ⢀⡠⠊⠁⢀⡠⠊⠁
    │⡠⠔⠁ ⡠⠔⠁
3703│ ⢀⠔⠊
    │⠊⠁
3702└───────────────────────────────────────────────────────────
    00:00               00:01               00:02          00:03
```

## Output Formats

Choose the output with `--format/-f`.

| Format | Output |
| --- | --- |
| `glyph` (default) | A text chart in the terminal. It opens an interactive viewer that refits when the terminal is resized. With `--print`, or when the output is not a terminal, it is printed once. |
| `raster` | An image chart in the terminal, drawn with Kitty, Sixel, or iTerm2 graphics where the terminal supports one of them and with half-block glyphs where it does not. With `--output chart.png` it writes a PNG, and with `-o -` it writes the PNG to stdout. |
| `echarts` | An [Apache ECharts](https://echarts.apache.org) chart. It writes a standalone HTML page, or the chart option alone when the `--output` name ends in `.js` or `.json`. |
| `flint` | The flint chart document, for `flint-tui` and other [flint](https://github.com/NimbleMarkets/flint-ntcharts) tools. |

`--width/-W` and `--height/-H` set the size: in cells for terminal output, in pixels for a PNG or a web page.

In the interactive viewer, `r` switches between text and image drawing, `g` switches between terminal graphics and glyphs, and `q` quits.

## Choosing Records

| Flag | Keeps |
| --- | --- |
| `--symbol/-s` | Records for these symbols. An instrument ID works too. |
| `--instrument-id/-i` | Records for these instrument IDs. |
| `--start`, `--end` | Records at or after `--start` and before `--end`. |
| `--trades` | Only the trades among MBO and MBP records. |
| `--limit/-n` | The first so many records that match. |

Times are RFC 3339, `YYYY-MM-DD`, or nanoseconds since the UNIX epoch, and are UTC unless they name a zone. A record's time is its `ts_recv` where it has one, as in Databento's DataFrames, and its `ts_event` otherwise.

When there is nothing to chart, the command says why: the file has no records, its records are of a kind that is not charted (such as instrument definitions), or the filters matched nothing. In the last case it names the symbols and the span of time the file does have.

## Choosing What to Plot

`--chart/-c` chooses `candle` or `line`; the default follows the records. `--field/-F` chooses the values to draw as lines: `price`, `size`, `bid`, `ask`, `mid`, `spread`, `bid_sz`, `ask_sz`, `open`, `high`, `low`, `close`, `volume`, `ref_price` and `quantity`. A file with several symbols gets a line for each. A candlestick chart shows one symbol, so pick one with `--symbol`. A symbol that goes by a different instrument ID from one day to the next, as a continuous contract does, is still one symbol.

A long series is thinned to `--max-points` points per line, and candles are merged to as many bars. The default is 2000, or 20000 for `echarts`, and `-1` keeps every point. The command says when it has done this.

`--volume/-V` adds a volume panel under the candlesticks of an `echarts` chart, and shows each bar's volume in the tooltip. The terminal charts have no volume panel yet.

## Command-Line Flags

```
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

## In the Browser

[The chart page](https://nimblemarkets.github.io/dbn-go/chart/) is `dbn-go-chart` built as WebAssembly. Drop a DBN file on it, plain or zstd, or open one with the button. It reads the file in the page, so nothing leaves your machine, and it draws the chart that `-f echarts` writes. Its fields are the command's flags, and under the chart it shows the command line that draws the same thing. The symbol field lists the symbols in the file, with how many records each has.

A link can open a sample at once: [`?sample=bars`](https://nimblemarkets.github.io/dbn-go/chart/?sample=bars) or [`?sample=quotes`](https://nimblemarkets.github.io/dbn-go/chart/?sample=quotes). The samples are made-up prices, not any market's.

A browser tab holds the whole file in memory, so the page refuses a file over 1 GiB and stops at 500,000 records unless you raise `limit`. The command has neither limit.

To serve the page yourself, from a checkout:

```sh
task chart-web        # builds bin/chart-web and serves it at http://127.0.0.1:8090/
```

`bin/chart-web` is a directory of static files that any web server can serve. The page loads Apache ECharts from a CDN, as the command's HTML output does.

## Building

Release archives, the Homebrew formula and the Docker image include `dbn-go-chart`. It is a Go module of its own inside the repository, because the chart libraries need a newer Go than the rest of `dbn-go`. To build it from a checkout:

```sh
task build-dbn-go-chart
```

Charts are compiled by [`flint-ntcharts`](https://github.com/NimbleMarkets/flint-ntcharts) and drawn by [`ntcharts`](https://github.com/NimbleMarkets/ntcharts).
