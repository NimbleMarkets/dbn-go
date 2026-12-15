---
title: "dbn-go-file"
weight: 20
bookCollapseSection: true
---

# dbn-go-file

`dbn-go-file` is a command-line tool for processing [Databento DBN](https://databento.com/docs/knowledge-base/new-users/dbn-encoding) files.

## Quick Start

```sh
# Print file metadata as JSON
dbn-go-file metadata data.ohlcv-1s.dbn

# Convert DBN to Parquet
dbn-go-file parquet data.ohlcv-1s.dbn

# Print records as JSON
dbn-go-file json data.ohlcv-1s.dbn

# Split download folders into organized structure
dbn-go-file split --dest output/ data/*.dbn
```

## Parquet

`dbn-go-file parquet` writes a Parquet file with the layout of the one Databento's Python SDK writes with `to_parquet`: the record's fields in Databento's order, starting with `ts_recv` (`ts_event` for OHLCV bars) and ending with `symbol`; timestamps in UTC nanoseconds and prices as floats, null when undefined; Zstandard compression; and the DBN metadata as JSON under the key `databento:metadata`.

It converts `trades`, `mbp-1`, `mbp-10`, `tbbo`, `bbo-1s`, `bbo-1m`, `cmbp-1`, `ohlcv-1s`, `ohlcv-1m`, `ohlcv-1h`, `ohlcv-1d`, `statistics`, `status` and `imbalance`.

## Command Reference

See the auto-generated command pages below for full details on each subcommand.
