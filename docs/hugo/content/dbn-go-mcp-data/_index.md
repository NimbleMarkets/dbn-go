---
title: "dbn-go-mcp-data"
weight: 31
bookCollapseSection: true
---

# dbn-go-mcp-data

`dbn-go-mcp-data` is a full-featured [Model Context Protocol (MCP)](https://modelcontextprotocol.io) server for [Databento](https://databento.com) services. It includes all the metadata discovery tools from [`dbn-go-mcp-meta`]({{< relref "/dbn-go-mcp-meta" >}}), plus data download (`fetch_range`) and a local DuckDB-backed Parquet cache for efficient re-queries.

It requires your [Databento API Key](https://databento.com/portal/keys). Since this program is typically executed by a host program (like Claude Desktop), the preferred method is to store the API key in a file and use `--key-file` or the `DATABENTO_API_KEY_FILE` environment variable.

**CAUTION:** The `fetch_range` tool incurs Databento billing! All other tools are free. [Spending limits](#spending-limits) bound what it may cost, and [`--allow` and `--deny`](#allowing-and-denying-datasets-and-schemas) bound which datasets and schemas it may download at all.

Data fetched via `fetch_range` is cached locally as Parquet and queryable via DuckDB using `query_cache`.

## Overview

```bash
dbn-go-mcp-data                          # MCP server on stdio (default)
dbn-go-mcp-data --sse                    # MCP server over HTTP (SSE), localhost only
```

The MCP server supports two transport modes:
- **stdio** (default): For direct integration with Claude Desktop, Claude Code, and other stdio-based clients
- **HTTP/SSE**: For web-based or networked clients using Server-Sent Events

### Command-Line Flags

```
  -h, --help                Show help
  -k, --key string          Databento API key (or set 'DATABENTO_API_KEY' envvar)
  -f, --key-file string     File to read Databento API key from (or set 'DATABENTO_API_KEY_FILE' envvar)
  -l, --log-file string     Log file destination (or MCP_LOG_FILE envvar). Default is stderr
  -j, --log-json            Log in JSON (default is plaintext)
  -c, --max-cost float      Max cost, in dollars, for a query (<=0 is unlimited) (default 1)
      --max-session-cost float   Max total cost, in dollars, of all queries while this server runs (<=0 is unlimited) (default 10)
      --max-query-bytes int      Max billable (uncompressed) size, in bytes, for a query (<=0 is unlimited) (default 1073741824)
      --cache-dir string    Directory for cached data files (default "~/.dbn-go/cache/")
      --read-only           Disable fetch_range tool (no billing possible)
      --allow strings       Let fetch_range download only this DATASET/SCHEMA, e.g. 'GLBX.MDP3/ohlcv-*' ('*' is a wildcard; repeatable; default everything)
      --deny strings        Keep fetch_range from downloading this DATASET/SCHEMA, e.g. '*/mbo' ('*' is a wildcard; repeatable; wins over --allow)
  -p, --hostport string     host:port to listen to SSE connections (default "127.0.0.1:8889")
      --sse                 Use SSE Transport (default is STDIO transport)
      --sse-allow-origin strings   Browser origin allowed to use the SSE transport, e.g. http://localhost:6274 (repeatable; default none)
      --sse-token-file string      File holding a bearer token SSE clients must present (or set 'DBN_GO_MCP_SSE_TOKEN' envvar)
  -v, --verbose             Verbose logging
```

## Available Tools

### Discovery Tools (no billing)

These tools query Databento metadata and do not incur any billing charges. They are identical to those in `dbn-go-mcp-meta`.

---

#### list_datasets

Lists all available Databento dataset codes. Optionally filter by date range.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `start` | string | No | Start of date range filter (ISO 8601) |
| `end` | string | No | End of date range filter (ISO 8601) |

---

#### list_schemas

Lists all available data record schemas for a given dataset.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | Yes | Dataset code (e.g. `XNAS.ITCH`, `GLBX.MDP3`) |

---

#### list_fields

Lists all field names and types for a given schema (JSON encoding).

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `schema` | string | Yes | Schema to inspect (e.g. `trades`, `ohlcv-1d`, `mbp-1`) |

---

#### list_publishers

Lists all publishers with their publisher_id, dataset, venue, and description. Optionally filter by dataset.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | No | Dataset code to filter publishers |

---

#### get_dataset_range

Returns the available date range (start and end) for a dataset.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | Yes | Dataset code |

---

#### get_dataset_condition

Returns data quality/availability condition per day (available, degraded, pending, missing, intraday).

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | Yes | Dataset code |
| `start` | string | No | Start of date range filter (ISO 8601) |
| `end` | string | No | End of date range filter (ISO 8601) |

---

#### list_unit_prices

Lists unit prices in USD per gigabyte for each schema and feed mode in a dataset.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | Yes | Dataset code |

---

#### resolve_symbols

Resolves symbols from one symbology type to another for a given dataset and date range.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | Yes | Dataset code |
| `symbols` | string | Yes | Comma-separated symbols (e.g. `AAPL,TSLA,QQQ`) |
| `start` | string | Yes | Start of date range (ISO 8601) |
| `stype_in` | string | No | Input symbology type (default: `raw_symbol`). Use `continuous` for futures like `ES.c.0` |
| `stype_out` | string | No | Output symbology type (default: `instrument_id`) |
| `end` | string | No | End of date range (ISO 8601) |

---

### Query Tools

#### get_cost

Returns the estimated cost in USD, billable data size in bytes, and record count for a query. **Always call this before `fetch_range`.**

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | Yes | Dataset code |
| `schema` | string | Yes | Schema (e.g. `trades`, `ohlcv-1d`) |
| `symbols` | string | Yes | Comma-separated symbols |
| `stype_in` | string | No | Input symbology type (default: `raw_symbol`) |
| `start` | string | Yes | Start of range (ISO 8601) |
| `end` | string | Yes | End of range, exclusive (ISO 8601) |

---

#### fetch_range

Fetches market data from Databento and caches it locally as Parquet. Returns metadata about the cached file (view name, record count, size). Use `query_cache` to query the data with SQL. **This incurs Databento billing.** The server checks each query against its [`--allow` and `--deny` rules](#allowing-and-denying-datasets-and-schemas) and its [spending limits](#spending-limits) before downloading anything. For large queries, prefer compact schemas like `ohlcv-1d` or `ohlcv-1h`.

A query that is already cached is answered from the cache and is not billed. Pass `force` to fetch it again.

Databento can serve only part of a range, such as when it begins before a symbol first traded. The part there is gets cached like any other data, and the result has `"partial": true` with Databento's reason in `warnings`. Later answers from the cache say the same, and so does `list_cache`.

Every schema is supported: `mbo`, `mbp-1`, `mbp-10`, `tbbo`, `trades`, `ohlcv-1s`, `ohlcv-1m`, `ohlcv-1h`, `ohlcv-1d`, `ohlcv-eod`, `definition`, `statistics`, `status`, `imbalance`, `cmbp-1`, `cbbo-1s`, `cbbo-1m`, `tcbbo`, `bbo-1s` and `bbo-1m`. The full-depth schemas, `mbo` and `mbp-10`, are by far the largest and most costly to download; the spending limits apply to them as to any other, and `--deny '*/mbo'` keeps one from being downloaded at all (see [Allowing and Denying Datasets and Schemas](#allowing-and-denying-datasets-and-schemas)).

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | Yes | Dataset code |
| `schema` | string | Yes | Schema (e.g. `trades`, `ohlcv-1d`) |
| `symbols` | string | Yes | Comma-separated symbols |
| `stype_in` | string | No | Input symbology type (default: `raw_symbol`) |
| `stype_out` | string | No | Output symbology type (default: `instrument_id`) |
| `start` | string | Yes | Start of range (ISO 8601) |
| `end` | string | Yes | End of range, exclusive (ISO 8601) |
| `force` | boolean | No | Fetch again even if the data is cached (default: `false`). Also replaces a cached file whose manifest is missing. A forced fetch is billed again. |

---

### Cache Tools (no billing)

These tools provide access to the local DuckDB cache.

---

#### query_cache

Query cached market data using SQL. Data previously fetched via `fetch_range` is stored locally and can be queried without additional billing. See [Views and SQL](#views-and-sql) for the view names and the statements that are accepted.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `sql` | string | Yes | SQL query to execute against cached data |
| `format` | string | No | Output format: `csv` (default), `markdown`, `json_rows`, or `json_columnar` |
| `max_rows` | number | No | Maximum number of rows to return (default 10,000, at most 100,000) |

---

#### describe_cache

Lists the cached views with their alias and exact column names and DuckDB types. Call it before writing a query.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `view` | string | No | One view to describe, by raw name (`XNAS.ITCH/trades`) or alias (`xnas_itch_trades`). Omit to describe all views. |

---

#### list_cache

Lists all cached datasets with their view names, aliases, file manifests, and sizes.

*No parameters.*

---

#### clear_cache

Removes cached data. Optionally filter by dataset and/or schema. With no parameters, clears all cached data.

**Parameters:**
| Name | Type | Required | Description |
|------|------|----------|-------------|
| `dataset` | string | No | Dataset to clear |
| `schema` | string | No | Schema to clear |

---

## Views and SQL

Each cached `{dataset}/{schema}` is exposed as two DuckDB views:

| View | Example | Timestamps | Notes |
|------|---------|------------|-------|
| Raw | `"XNAS.ITCH/trades"` | `TIMESTAMPTZ_NS` (nanosecond) | Reads the Parquet files directly. The name contains `.` and `/`, so it must be double-quoted. Most DuckDB date functions (`date_trunc`, `extract`, `time_bucket`) reject `TIMESTAMPTZ_NS` without a `::TIMESTAMPTZ` cast. |
| Alias | `xnas_itch_trades` | `TIMESTAMPTZ` (microsecond) | A plain identifier over the raw view with timestamp columns cast, so date functions work directly. Prefer this one unless nanosecond precision matters. |

Timestamps are rendered in UTC. A US equities session, 04:00 to 20:00 New York time, spans 08:00 to 00:00 UTC, so a UTC calendar day splits the session; group or filter by `(ts_event AT TIME ZONE 'America/New_York')::DATE` for trading-day questions.

Prices are doubles (for example `3720.25`). Databento's undefined sentinels are `NULL`: an undefined price (one-sided book, no last trade) and an undefined timestamp (`ts_event` of a `bbo-1m` interval with no trade) are both `NULL`, so aggregates ignore them.

`query_cache` accepts a single read-only SELECT-style statement: `SELECT`, `WITH ... SELECT`, FROM-first (`FROM v SELECT ...`), `VALUES`, `DESCRIBE`, `SUMMARIZE`, and `SHOW TABLES`. It rejects DDL/DML, `PRAGMA`/`SET`, `EXPLAIN`, `PIVOT`, multiple statements, and any file access. A rejection says which category it falls in (forbidden statement, blocked file access, or a binding error such as an unknown column), so the next attempt can be corrected.

Results are capped at 100,000 rows (default 10,000, adjustable with `max_rows`) and 10 MB of text. When a result is cut short, a second content block says whether the row cap or the size cap applied. One `query_cache` call runs at a time; a call that waits more than 5 seconds for another returns a "still running, retry shortly" error.

## Recommended Workflow

The recommended workflow for an LLM is:

1. `list_datasets` — discover available datasets
2. `list_schemas` — see which schemas a dataset supports
3. `list_fields` — understand the record structure of a schema
4. `get_dataset_range` / `get_dataset_condition` — verify data availability
5. `get_cost` — estimate the cost of your query
6. `fetch_range` — fetch and cache the data locally as Parquet
7. `describe_cache` — see the exact column names and types of the cached views
8. `query_cache` — query the cached data with SQL

## Spending Limits

`fetch_range` is checked against three limits before any data is downloaded:

- `--max-cost` (default $1): the estimated cost of one query.
- `--max-session-cost` (default $10): the total estimated cost of all queries since the server started. Restart the server to reset it.
- `--max-query-bytes` (default 1 GiB): the billable (uncompressed) size of one query. This also bounds queries that cost nothing on a flat-rate plan.

A query's estimated cost counts against the session total once it is admitted, even if the download then fails. Set a limit to `0` to disable it.

Use `--read-only` to disable `fetch_range` entirely. The server then exposes only the discovery and cache tools, so no Databento billing can be incurred. To keep `fetch_range` but narrow what it may download, use `--allow` and `--deny`, described next.

## Allowing and Denying Datasets and Schemas

`--allow` and `--deny` say which datasets and schemas `fetch_range` may download. Each takes a rule of the form `DATASET/SCHEMA`, where `*` on either side stands for any run of characters, and each may be given more than once:

```sh
# Never download full-depth data
dbn-go-mcp-data --deny '*/mbo' --deny '*/mbp-10'

# Only CME bars and Nasdaq trades
dbn-go-mcp-data --allow 'GLBX.MDP3/ohlcv-*' --allow 'XNAS.ITCH/trades'

# Everything from CME but its order book
dbn-go-mcp-data --allow 'GLBX.MDP3/*' --deny '*/mbo'
```

A request that matches a `--deny` rule is refused. When there are `--allow` rules, a request that matches none of them is refused too, and a `--deny` rule wins over an `--allow` rule. With neither flag, everything is allowed, within the spending limits.

A refused request asks nothing of Databento, and the model is told which rule refused it and to tell the user rather than retry. The rules are also in the description of `fetch_range`, so a model can see them before it asks.

The rules bound what is downloaded, which is what is billed. They do not hide data: a request for data that is already in the cache is answered from the cache, and `query_cache` reads all of it.

The server does not start with a rule that could never apply, such as one whose schema is mistyped (`*/mbp1`), since a deny rule like that would deny nothing. A rule naming a dataset this version does not know is accepted, because Databento adds datasets, and is logged as a warning in case it is a slip.

## How Caching Works

Data fetched via `fetch_range` is stored under `~/.dbn-go/cache/{dataset}/{schema}/`. Each cache entry is three files with the same base name: the `.parquet` file that DuckDB reads, a `.json` manifest recording the query and its cost, and the `.dbn.zst` data as downloaded from Databento. When a newer `dbn-go-mcp-data` writes Parquet differently, it rebuilds stale entries from the retained DBN at startup instead of fetching, and billing, again.

The Parquet files have the layout of Databento's own Parquet files, as the `dbn-go-file parquet` command describes it, with one difference: every file has the columns of DBN version 3, whatever version it was downloaded in, so that the files of a schema read as one table. A view's first column is `ts_recv` (`ts_event` for OHLCV bars) and its last is `symbol`, which is null for a record whose instrument has no symbol.

Entries cached by v0.11.0 and earlier have no retained DBN and are used as they are. A cached file with no usable manifest cannot be matched to a query, so `fetch_range` reports it as unverified and asks for `force=true`. The forced fetch does not overwrite or delete that file: it is renamed to end in `.parquet.unverified`, which keeps it on disk but out of the views. `clear_cache` removes these files with the rest of the directory.

If the files of one `{dataset}/{schema}` directory cannot be read (a corrupt `.parquet` file, for example), that directory's views are left out and the reason is reported as `view_error` by `list_cache` and `error` by `describe_cache`. The other views are unaffected.

## Installation

### Claude Desktop

Add `dbn-go-mcp-data` to your Claude Desktop configuration file:

{{< tabs "claude-desktop" >}}
{{% tab "macOS" %}}
Edit `~/Library/Application Support/Claude/claude_desktop_config.json`:
{{% /tab %}}
{{% tab "Windows" %}}
Edit `%APPDATA%\Claude\claude_desktop_config.json`:
{{% /tab %}}
{{< /tabs >}}

```json
{
  "mcpServers": {
    "dbn": {
      "command": "dbn-go-mcp-data",
      "args": [
        "--key-file", "/path/to/databento_api_key.txt",
        "--max-cost", "1.50"
      ]
    }
  }
}
```

Restart Claude Desktop to load the new MCP server.

---

### Claude Code

```bash
claude mcp add --transport stdio dbn -- dbn-go-mcp-data --key-file /path/to/databento_api_key.txt
claude mcp list
```

---

### Gemini CLI

```bash
gemini mcp add --transport stdio dbn -- dbn-go-mcp-data --key-file /path/to/databento_api_key.txt
gemini mcp list
```

---

### GitHub Copilot CLI

{{< tabs "copilot-cli" >}}
{{% tab "macOS/Linux" %}}
Edit `~/.config/github-copilot/mcp.json`:
{{% /tab %}}
{{% tab "Windows" %}}
Edit `%USERPROFILE%\.config\github-copilot\mcp.json`:
{{% /tab %}}
{{< /tabs >}}

```json
{
  "mcpServers": {
    "dbn": {
      "command": "dbn-go-mcp-data",
      "args": [
        "--key-file", "/path/to/databento_api_key.txt"
      ]
    }
  }
}
```

---

## HTTP/SSE Mode

For networked deployments, run the MCP server over HTTP with Server-Sent Events:

```bash
dbn-go-mcp-data --sse                                  # localhost only (default 127.0.0.1:8889)
dbn-go-mcp-data --sse --hostport 0.0.0.0:8889          # listen on all interfaces
```

The SSE endpoint refuses requests made by web pages, so a site you visit cannot drive the server. A browser-based client must be allowed by its origin:

```bash
dbn-go-mcp-data --sse --sse-allow-origin http://localhost:6274
```

When listening beyond localhost, require a bearer token. Clients send it as `Authorization: Bearer <token>`:

```bash
dbn-go-mcp-data --sse --hostport 0.0.0.0:8889 --sse-token-file /path/to/sse_token.txt
```

The token can also be set with the `DBN_GO_MCP_SSE_TOKEN` environment variable. SSE is plain HTTP; put it behind TLS if it leaves the machine.

## See Also

- [`dbn-go-mcp-meta`]({{< relref "/dbn-go-mcp-meta" >}}) — Metadata-only MCP server (no billing, no CGO)
- [Databento Documentation](https://databento.com/docs)
- [Model Context Protocol](https://modelcontextprotocol.io) — MCP specification
- [GitHub Repository](https://github.com/NimbleMarkets/dbn-go)
