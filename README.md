# dbn-go - Golang bindings to DBN

<p>
    <a href="https://github.com/NimbleMarkets/dbn-go/tags"><img src="https://img.shields.io/github/tag/NimbleMarkets/dbn-go.svg" alt="Latest Tag"></a>
    <a href="https://pkg.go.dev/github.com/NimbleMarkets/dbn-go"><img src="https://pkg.go.dev/badge/github.com/NimbleMarkets/dbn-go.svg" alt="Go Reference"></a>
    <a href="https://github.com/NimbleMarkets/dbn-go/blob/main/CODE_OF_CONDUCT.md"><img src="https://img.shields.io/badge/Contributor%20Covenant-2.1-4baaaa.svg"  alt="Code Of Conduct"></a>
    <a href="https://NimbleMarkets.github.io/dbn-go/"><img src="https://img.shields.io/badge/docs-book-blue.svg" alt="Documentation"></a>
</p>

**Golang tooling for Databento's APIs and DBN format**

This repository contains Golang bindings to [Databento's](https://databento.com) file format [Databento Binary Encoding (DBN)](https://databento.com/docs/knowledge-base/new-users/dbn-encoding), [Historical API](#historical-api), and [Live API](#live-api).  It also includes [tools](./cmd/README.md) to interact with these services.

 * [Library Usage](#library-usage)
 * [Reading DBN Files](#reading-dbn-files)
 * [Reading JSON Files](#reading-json-files)
 * [Writing DBN Files](#writing-dbn-files)
 * [Historical API](#historical-api)
 * [Live API](#live-api)
 * [Tools](#tools)
   * [Tool Installation](./cmd/README.md#installation)

**NOTE:** This library is **not** affiliated with Databento.  Please be careful with commands which incur billing.  We are not responsible for any charges you incur.


## Library Usage

To use this library, import the following package, optionally with Databento Historical or Live support:

```go
import (
    dbn "github.com/NimbleMarkets/dbn-go"
    dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
    dbn_live "github.com/NimbleMarkets/dbn-go/live"
)
```

Most `dbn-go` [types](./structs.go) and [enums](./consts.go) parallel Databento's libraries.  Available messages types are:

  * [`Mbp0Msg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#Mbp0Msg)
  * [`MboMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#MboMsg)
  * [`Mbp1Msg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#Mbp1Msg)
  * [`Cmbp1Msg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#Cmbp1Msg)
  * [`Mbp10Msg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#Mbp10Msg)
  * [`OhlcvMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#OhlcvMsg)
  * [`ImbalanceMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#ImbalanceMsg)
  * [`SymbolMappingMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#SymbolMappingMsg)
  * [`ErrorMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#ErrorMsg)
  * [`SystemMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#SystemMsg)
  * [`StatMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#StatMsg)
  * [`StatusMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#StatusMsg)
  * [`InstrumentDefMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#InstrumentDefMsg)


## Reading DBN Files

If you want to read a homogeneous array of DBN records from a file, use the [`dbn.ReadDBNToSlice`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#ReadDBNToSlice) generic function. We include an `io.Reader` wrapper, [`dbn.MakeCompressedReader`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#MakeCompressedReader), that automatically handles `zstd`-named files.  The generic argument dicates which message type to read.

```go
file, closer, err := dbn.MakeCompressedReader("ohlcv-1s.dbn.zstd", false)
if err != nil {
    return err
}
defer closer.Close()
records, metadata, err := dbn.ReadDBNToSlice[dbn.OhlcvMsg](file)
```

Alternatively, you can use the [`DBNScanner`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#DbnScanner) to read records one-by-one.  Each record can be handled directly, or automatically dispatched to the callback method of a struct that implements the [`dbn.Visitor` interface](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#Visitor).

```go
dbnFile, _ := os.Open("ohlcv-1s.dbn")
defer dbnFile.Close()

dbnScanner := dbn.NewDbnScanner(dbnFile)
metadata, err := dbnScanner.Metadata()
if err != nil {
	return fmt.Errorf("scanner failed to read metadata: %w", err)
}
for dbnScanner.Next() {
    header := dbnScanner.GetLastHeader()
    fmt.Printf("rtype: %s  ts: %d\n", header.RType, header.TsEvent)

    // you could get the raw bytes and size:
    lastRawByteArray := dbnScanner.GetLastRecord()
    lastSize := dbnScanner.GetLastSize()

    // you probably want to use this generic helper to crack the message:
    ohlcv, err := dbn.DbnScannerDecode[dbn.OhlcvMsg](dbnScanner)

    // or if you are handing multiple message types, dispatch a Visitor:
    err = dbnScanner.Visit(visitor)
}
if err := dbnScanner.Error(); err != nil && err != io.EOF {
    return fmt.Errorf("scanner error: %w", err)
}
```

### Reading from memory, and in the browser

[`dbn.MakeCompressedReader`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#MakeCompressedReader) opens a file by name. When the bytes are already somewhere else, such as an embedded file, an HTTP body, or a file a web page fetched, wrap any `io.Reader` with [`dbn.MakeCompressedReaderFrom`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#MakeCompressedReaderFrom).  It decompresses when the stream starts with a zstd magic number and passes plain DBN through, so it needs no file name and no file system:

```go
reader := dbn.MakeCompressedReaderFrom(bytes.NewReader(data)) // zstd or plain
defer reader.Close()
dbnScanner := dbn.NewDbnScanner(reader)
```

The root package compiles for `GOOS=js GOARCH=wasm` and pulls in no networking, HTTP, terminal, Arrow, or Parquet code; a test holds that.  Decompression runs inside the caller's `Read` and starts no goroutines, which suits a browser's single thread.

What it costs, measured with Go 1.27 on an Apple M5 Max (`task wasm-size`, `task wasm-bench -- --chrome`):

 * **Size:** a program that reads and decodes DBN is 4.1 MB of WebAssembly, 1.1 MB gzipped.  That is 1.5 MB (0.4 MB gzipped) more than a program that only prints.
 * **Speed:** headless Chrome decodes zstd-compressed MBO at about 250 MB of DBN per second, 4.4 million records per second.  The same code runs natively at about 1,400 MB per second.
 * **Memory:** each open zstd stream holds its window, about 9 MB for a file compressed at the highest level.  A stream declares its own window and the decoder allocates it up front, so a few bytes of damaged or hostile input can ask for a lot: the reader refuses more than 128 MB, and [`dbn.WithZstdMaxWindow`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#WithZstdMaxWindow) lowers that to what your own files use.

It also builds with [TinyGo](https://tinygo.org) 0.44 (`-gc=boehm`), where the same program is 0.74 MB (0.26 MB gzipped) and decodes about 300 MB per second in headless Chrome.  The reader's tests pass under both compilers (`task test-tinygo`).

[`dbn-go-wasm-bench`](./cmd/dbn-go-wasm-bench/README.md) runs the measurement in any browser, including on a phone, with either compiler.


## Reading JSON Files

If you already have DBN-based JSON text files, you can use the generic [`dbn.ReadJsonToSlice`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#ReadJsonToSlice) or [`dbn.JsonScanner`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#JsonScanner) to read them in as `dbn-go` structs.  Similar to the raw DBN, you can handle records manually or use the [`dbn.Visitor` interface](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#Visitor).

```go
jsonFile, _ := os.Open("ohlcv-1s.dbn.json")
defer jsonFile.Close()
records, metadata, err := dbn.ReadJsonToSlice[dbn.OhlcvMsg](jsonFile)
```

```go
jsonFile, _ := os.Open("ohlcv-1s.dbn.json")
defer jsonFile.Close()
jsonScanner := dbn.NewJsonScanner(jsonFile)
for jsonScanner.Next() {
    if err := jsonScanner.Visit(visitor); err != nil {
        return fmt.Errorf("visitor err: %w", err)
    }
}
if err := jsonScanner.Error(); err != nil {
    fmt.Errorf("scanner err: %w", err)
}
```

Many of the `dbn-go` structs are annotated with `json` tags to facilitate JSON serialization and deserialization using `json.Marshal` and `json.Unmarshal`.  That said, `dbn-go` uses [`valyala/fastjson`](https://github.com/valyala/fastjson) and hand-written extraction code.


## Writing DBN Files

To write a DBN file, you need to write metadata first, then write records. All writes use the binary format with little-endian byte order.

`Metadata.Write` preserves the requested version (1, 2, or 3) and rejects
unsupported versions. Version 3 metadata is padded to an eight-byte boundary.
Choose record layouts that match the metadata version; for example, v3
statistics require `StatMsgV3`, while v2 statistics require `StatMsgV2`.

```go
// Create and open a file
file, _ := os.Create("output.dbn")
defer file.Close()

// Create metadata for the DBN file
metadata := &dbn.Metadata{
    VersionNum:    dbn.HeaderVersion2,
    Schema:        dbn.Schema_Ohlcv1S,
    Start:         0,
    End:           ^uint64(0),  // No end time
    Limit:         0,           // No limit
    StypeIn:       dbn.SType_RawSymbol,
    StypeOut:      dbn.SType_InstrumentId,
    TsOut:         0,
    SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
    Dataset:       "EQUS.MINI",
    Symbols:       []string{"AAPL"},
    Partial:       []string{},
    NotFound:      []string{},
}

// Write the metadata header
if err := metadata.Write(file); err != nil {
    return err
}

// Now write records
record := &dbn.OhlcvMsg{
    Header: dbn.RHeader{
        Length:       dbn.OhlcvMsg_Size / 4,  // Size in 32-bit words
        RType:        dbn.RType_OhlcvEod,
        PublisherID:  1,
        InstrumentID: 12345,
        TsEvent:      1609459200000000000,  // timestamp in nanoseconds
    },
    Open:   10000,  // fixed-point price
    High:   10100,
    Low:    9900,
    Close:  10050,
    Volume: 1000000,
}

// Write the record
if err := binary.Write(file, binary.LittleEndian, record); err != nil {
    return err
}
```

Records in DBN format are binary-encoded with all numeric values in little-endian byte order. The [`RHeader`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#RHeader) is the first 16 bytes of every record, with its `Length` field indicating the record size in 32-bit words (including the header). See [`structs.go`](./structs.go) for the binary layout of each message type.

### Cutting a DBN stream down

[`Trim`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#Trim) copies part of a DBN stream to a new one: the records inside a time window, for some symbols, from some publishers. Record bytes are copied unchanged and the output keeps the source's DBN version, so nothing is re-encoded. The metadata is rewritten to be true of what was kept: its time range, symbols and symbol mappings.

```go
result, err := dbn.Trim(out, in, dbn.TrimSpec{
    Start:      uint64(from.UnixNano()),
    End:        uint64(to.UnixNano()),
    Symbols:    []string{"NDAQ"},
    Publishers: []uint16{2},
})
```

The output depends only on the records kept, not on how much more the source held, so the same cut of a day's file and of a week's file gives the same bytes.


## Historical API

Support for the [Databento Historical API](https://databento.com/docs/api-reference-historical) is available in the [`/hist`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/hist) folder.  Every API method is a function that takes an API key and arguments and returns a response struct and error.

```
databentoApiKey := os.Getenv("DATABENTO_API_KEY")
schemas, err := dbn_hist.ListSchemas(databentoApiKey, "EQUS.MINI")
```

The source for `dbn-go-hist` illustrates [using this `dbn_hist` module](./cmd/dbn-go-hist/main.go).

`GetRange` returns a whole response in memory. For one too large for that, such as a day of MBO, `GetRangeToWriter` copies the response to an `io.Writer` as it arrives.

The API serves what it can. When that is only part of what was asked, such as a date range that begins before a symbol first traded, the call succeeds with the data there is, and the API says what is missing in a warning. `GetRangeWithInfo` and `GetRangeToWriterWithInfo` return that with the data, as a `ResponseInfo`:

```
n, info, err := dbn_hist.GetRangeToWriterWithInfo(databentoApiKey, params, file)
if err == nil && info.Partial {
    fmt.Println("only part of the range was served:", info.Warnings)
}
```

The other functions log the API's warnings with `slog`. `SetWarningHandler` sends them somewhere else, or nowhere.


## Replay

The [`replay`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/replay) package (`dbn_replay`) plays recorded DBN back in time order for a program that draws frame by frame, such as a chart in a browser. It is plain Go: it starts no goroutine and never reads the wall clock, so it runs the same natively and as WebAssembly, and its tests are exact.

```go
player := dbn_replay.NewPlayer(dbn_replay.Options{Order: dbn.MergeOrder{BarsAtClose: true}})
symbols := dbn_replay.NewSymbols()

// A stream is anything that opens as an io.Reader of DBN, plain or zstd:
// a file, embedded bytes, or bytes fetched into memory.
bars, err := player.AddStream(func() (io.Reader, error) { return bytes.NewReader(barsFile), nil }, symbols)
tape, err := player.AddStream(func() (io.Reader, error) { return bytes.NewReader(tradesFile), nil }, symbols)

// Each frame: say what the data time now is, and take what is due.
batch, err := player.Poll(now, 10_000, func(rec *dbn_replay.Record) error {
    if err := symbols.Observe(rec); err != nil {
        return err
    }
    symbol := symbols.Resolve(rec)
    // decode rec.Raw and draw it
    return nil
})
```

 * **The caller keeps the time.** `now` is a timestamp in nanoseconds since the UNIX epoch. How wall time becomes data time, at what speed, and whether it is paused, are yours: the package has no clock of its own.
 * **`Player`** merges streams with a [`TemporalMerger`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go#TemporalMerger) and delivers what is due, at most `limit` records per call. `Batch.Behind` says how far behind `now` that leaves it, so a seek or a jump in speed is caught up over a few frames and never stalls one.
 * **Ordering.** By default records are ordered by receive time, as a DBN file is. `dbn.MergeOrder` can order by event time instead, and can order an OHLCV bar by the end of its interval, so that a bar does not arrive before the trades it summarizes. A merge by event time is not a full sort; `MergeOrder`'s documentation says exactly what is guaranteed.
 * **Seeking back** starts the streams over, because a zstd stream cannot be read backwards. Records from before the time being watched from are still delivered, marked `Preroll`, so that an order book can be rebuilt. On an Apple M5 Max that re-read runs at about 18 million records a second natively and 3 million as WebAssembly (`go test -bench SeekBack ./replay`), so going back ten minutes in a tape is immediate, and going back in a day of order-book data takes as long as building the book did.
 * **Looping.** With `LoopStart` and `LoopEnd` the player starts again at the end of the window with every timestamp carried forward by the window's length, so a display never stops and time never goes back. `Record.Pass` changes when it does.
 * **`Symbols`** resolves instrument IDs through each stream's metadata and through `SymbolMappingMsg` records inside it. Lookups are by stream as well as ID, because two datasets can use the same ID for different instruments.
 * **`Source`** reads one stream and hands out its records in DBN version 3 layout whatever version the stream is, so one decoder serves every file.
 * **`InstrumentFromDefinition`** reads tick size, multiplier and currency from a definition record, and for an option its underlying, expiration, strike and side. `Instrument.Display` gives a plain form such as `NDAQ 2026-12-18 92.5 put`.

### Price levels

The [`levels`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/levels) package (`dbn_levels`) samples price levels over time from market-by-price records: the best bid and offer from MBP-1, and ten levels a side from MBP-10. Those records carry the levels themselves, so nothing is built from individual orders.

```go
sampler := dbn_levels.NewSampler()
levels, err := sampler.Apply(rec.Raw)   // in a Player's visitor, or from any scanner
if levels != nil {                      // nil in the middle of an event
    bid, ok := levels.BestBid()
}

best := sampler.BestAcross(instrumentID, []uint16{publisherA, publisherB})
```

 * `Sampler` keeps the latest levels each publisher showed for each instrument. `At` reads a stream up to a time and returns them as of then, and `NewChanges` iterates over the changes between two times.
 * **Record flags are honored.** An event can span several records, and only the last, flagged `F_LAST`, shows the book as it stood. The sampler shows nothing until an event is complete.
 * **An empty side is empty.** A side sent as an undefined price, or with a size of zero, has no quote. It is never treated as a price of zero.
 * **`BestAcross` is not the NBBO.** It is the highest bid and lowest offer among the latest quotes of the publishers you name, each standing until that publisher replaces it. It leaves out every venue not named or not in the data, and applies no protected-quote rules. Venues quote independently, so the result can be locked or crossed; it says so with `Locked` and `Crossed` and gives the prices as they are.
 * **Its limits are written down.** The publishers must be of one dataset, where an instrument ID means the same instrument for each. Sizes are one publisher's, not added up across a tie, and odd lots, halted instruments and books a publisher flagged as doubtful are all included. Give it `mbp-1` or `mbp-10`, not `tbbo`, which looks the same on the wire and holds only the quote before each trade.


## Live API

Support for the [Databento Live API](https://databento.com/docs/api-reference-live) is available in the [`/live`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live) folder.

The general model is:

  1. Use [`dbn_live.NewLiveClient`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#NewLiveClient) to create a [`LiveClient`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#LiveClient) based on a [`LiveConfig`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#LiveConfig) and connect to a DBN gateway
  2. [`client.Authenticate`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#LiveClient.Authenticate) with the gateway.
  3. [`client.Subscribe`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#LiveClient.Subscribe) to a stream using one or many [`SubscriptionRequestMsg`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#SubscriptionRequestMsg).
  4. Begin the stream with [`client.Start`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#LiveClient.Start).
  5. Read the stream using [`client.GetDbnScanner`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live#LiveClient.GetDbnScanner).

The source for `dbn-go-live` illustrates [using this `dbn_live` module](./cmd/dbn-go-live/main.go).

To test a client without Databento's gateway, run [`dbn-go-live-server`](./cmd/README.md#dbn-go-live-server), or start a server from Go with the [`/live/server`](https://pkg.go.dev/github.com/NimbleMarkets/dbn-go/live/server) package.


## Tools

We include [some tools](./cmd/README.md) to make our lives easier. [Installation instructions](./cmd/README.md#installation)

 * [`dbn-go-chart`](./cmd/README.md#dbn-go-chart): a CLI to chart DBN files in the terminal, as images, or as ECharts
 * [`dbn-go-file`](./cmd/README.md#dbn-go-file): a CLI to process DBN files
 * [`dbn-go-hist`](./cmd/README.md#dbn-go-hist): a CLI to use the Historical API
 * [`dbn-go-live`](./cmd/README.md#dbn-go-live): a simple Live API feed handler
 * [`dbn-go-live-server`](./cmd/README.md#dbn-go-live-server): a local Live API server that replays DBN files
 * [`dbn-go-mcp-meta`](./cmd/dbn-go-mcp-meta/README.md): Metadata-only MCP server (no billing risk)
 * [`dbn-go-mcp-data`](./cmd/dbn-go-mcp-data/README.md): Database-Backed Data Ingestion MCP server
 * [`dbn-go-tui`](./cmd/README.md#dbn-go-tui): a TUI for your Databento account

## Fuzzing

The library has fuzz targets for binary record decoding, metadata parsing,
symbol-map interval updates, and the readers, merger, replay and level sampling
built on them. Their seed cases run with `go test ./...` and require no API
credentials. Run one target at a time for mutation-based fuzzing:

```bash
task fuzz                                      # Record decoding, 30 seconds, 2 workers
task fuzz TARGET=FuzzReadMetadata TIME=5m PARALLEL=4
task fuzz TARGET=FuzzSymbolMapIntervals TIME=1m
```

Or invoke Go directly:

```bash
go test . -run '^$' -fuzz '^FuzzRecordDecode$' -fuzztime=30s -parallel=2
go test . -run '^$' -fuzz '^FuzzReadMetadata$' -fuzztime=30s -parallel=2
go test . -run '^$' -fuzz '^FuzzSymbolMapIntervals$' -fuzztime=30s -parallel=2
```

Everything that reads bytes it has no reason to trust has a target. `task fuzz-all` runs each for a short time (`TIME=10s` by default):

| Package | Target | What it holds |
| --- | --- | --- |
| root | `FuzzRecordDecode`, `FuzzReadMetadata`, `FuzzDbnScanner`, `FuzzJsonScanner` | decoding never panics |
| root | `FuzzUpgradeRecordToV3` | a record upgraded from any DBN version says how long it is, keeps its header, and upgrades to itself |
| root | `FuzzSymbolMapIntervals` | symbol-map interval updates |
| root | `FuzzCompressedReaderFrom` | plain input passes through unchanged; a zstd stream cannot ask for more memory than the limit |
| root | `FuzzTrim` | what `Trim` writes is DBN that trims to itself |
| root | `FuzzTemporalMerger` | every record is emitted once, each source's order is kept, and each step emits the least key, under every `MergeOrder` |
| `live` | `FuzzLiveGatewayControl` | gateway control messages never panic the parser |
| `replay` | `FuzzSource` | every record handed out is exactly as long as its length byte says |
| `replay` | `FuzzPlayer` | a call never delivers more than its limit, with and without a loop, across a seek |
| `replay` | `FuzzSymbolsObserve` | a record that is refused teaches no mapping |
| `levels` | `FuzzSamplerApply`, `FuzzChanges` | levels the sampler returns are ones it can answer for; a change is inside the span asked for |

For a target outside the root package, name the package: `task fuzz PKG=./replay TARGET=FuzzPlayer TIME=5m`.

Increase `-fuzztime` for longer runs. Go saves failing inputs under
`testdata/fuzz/<target>/`; keep these as regression cases. The targets limit input
sizes to keep runs bounded while still testing malformed lengths and counts.

## Open Collaboration

We welcome contributions and feedback.  Please adhere to our [Code of Conduct](./CODE_OF_CONDUCT.md) when engaging our community.

 * [GitHub Issues](https://github.com/NimbleMarkets/dbn-go/issues)
 * [GitHub Pull Requests](https://github.com/NimbleMarkets/dbn-go/pulls)


## License

Released under the [Apache License, version 2.0](https://www.apache.org/licenses/LICENSE-2.0), see [LICENSE.txt](./LICENSE.txt).

Portions adapted from [`databento/dbn`](https://github.com/databento/dbn) [`databendo/databento-rs`](https://github.com/databento/databento-rs) under the same Apache license.

Copyright (c) 2024-2026 [Neomantra Corp](https://www.neomantra.com).   

----
Made with :heart: and :fire: by the team behind [Nimble.Markets](https://nimble.markets).
