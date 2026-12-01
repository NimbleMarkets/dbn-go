// Copyright (c) 2026 Neomantra Corp
//
// Drives the built chart page's WebAssembly under Node, the way the page
// does: it loads wasm_exec.js and the flint shim, starts chart.wasm, opens
// DBN files and asks for charts. What ECharts then draws is not covered.
//
// Usage: node smoke.mjs WEB_DIR DATA_DIR
//   WEB_DIR   the built page, as web/build.sh leaves it
//   DATA_DIR  the repository's tests/data

import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const [webDir, dataDir] = process.argv.slice(2);
if (!webDir || !dataDir) {
  console.error("usage: node smoke.mjs WEB_DIR DATA_DIR");
  process.exit(2);
}

let failures = 0;
function check(what, ok, detail = "") {
  if (ok) return;
  failures++;
  console.error(`FAIL: ${what}${detail ? `: ${detail}` : ""}`);
}

globalThis.fs = fs;
globalThis.path = path;
await import(pathToFileURL(path.join(webDir, "wasm_exec.js")));
await import(pathToFileURL(path.join(webDir, "ntshim/flintchart/flintchart-shim.js")));

const go = new Go();
const wasm = await WebAssembly.instantiate(fs.readFileSync(path.join(webDir, "chart.wasm")), go.importObject);
go.run(wasm.instance);
for (let i = 0; i < 100 && !globalThis.dbnGoChart; i++) {
  await new Promise((resolve) => setTimeout(resolve, 10));
}
const api = globalThis.dbnGoChart;
if (!api) {
  console.error("FAIL: chart.wasm did not set dbnGoChart");
  process.exit(1);
}

const open = (name) => api.open(new Uint8Array(fs.readFileSync(path.join(dataDir, name))), name);
const chart = async (options = {}) => JSON.parse(await api.chart(JSON.stringify({ width: 1200, height: 700, ...options })));
// fails returns what the page is told when there is no chart. A file that was
// read and had nothing to chart is described all the same; one that could not
// be read is an Error.
const fails = async (options = {}) => {
  try {
    const res = await chart(options);
    if (res.option) return "";
    lastInfo = res.info;
    return res.error ?? "";
  } catch (err) {
    lastInfo = null;
    return String(err.message ?? err);
  }
};
let lastInfo = null;
const seriesOf = (res) => [].concat(res.option.series ?? []);

// OHLCV is drawn as candlesticks, and the page is told what the file holds.
open("test_data.ohlcv-1s.v3.dbn.zst");
let res = await chart();
check("ohlcv: one candlestick series", seriesOf(res).length === 1 && seriesOf(res)[0].type === "candlestick", JSON.stringify(seriesOf(res).map((s) => s.type)));
check("ohlcv: two candles", seriesOf(res)[0]?.data?.length === 2);
check("ohlcv: info names the dataset", res.info.dataset === "GLBX.MDP3", JSON.stringify(res.info));
check("ohlcv: info names the schema", res.info.schema === "ohlcv-1s");
check("ohlcv: info lists the symbols and how many records each has", JSON.stringify(res.info.symbols) === '[{"symbol":"ESH1","records":2}]', JSON.stringify(res.info.symbols));
check("ohlcv: info says how many symbols there are in all", res.info.symbolCount === 1, String(res.info.symbolCount));
check("ohlcv: info counts the records", res.info.records === 2 && res.info.charted === 2);
check("ohlcv: info gives the span", res.info.start === "2020-12-28T13:00:00.000000000Z" && res.info.end === "2020-12-28T13:00:01.000000000Z", `${res.info.start} ${res.info.end}`);
check("ohlcv: a title", res.info.title === "GLBX.MDP3 ohlcv-1s ESH1", res.info.title);

// A volume panel is added on request.
res = await chart({ volume: true });
check("volume: a Volume bar series", seriesOf(res).some((s) => s.type === "bar" && s.name === "Volume"));

// The filters apply.
res = await chart({ start: "2020-12-28T13:00:01" });
check("start: one candle", seriesOf(res)[0]?.data?.length === 1);
res = await chart({ chart: "line" });
check("chart type: a line", seriesOf(res).every((s) => s.type === "line"), JSON.stringify(seriesOf(res).map((s) => s.type)));
res = await chart({ limit: 1 });
check("limit: one candle and a note", seriesOf(res)[0]?.data?.length === 1 && res.notes.some((n) => n.includes("--limit 1")), JSON.stringify(res.notes));

// Quotes are drawn as a bid line and an ask line. This file is zstd; the next is not.
open("test_data.mbp-1.v3.dbn.zst");
res = await chart();
check("mbp-1: bid and ask lines", JSON.stringify(seriesOf(res).map((s) => `${s.type}:${s.name}`)) === '["line:bid","line:ask"]', JSON.stringify(seriesOf(res).map((s) => `${s.type}:${s.name}`)));
res = await chart({ fields: "mid,spread" });
check("fields: mid and spread lines", JSON.stringify(seriesOf(res).map((s) => s.name)) === '["mid","spread"]');

open("test_data.ohlcv-1s.v1.dbn");
res = await chart();
check("plain dbn: candlesticks", seriesOf(res).length === 1 && seriesOf(res)[0].type === "candlestick");
check("plain dbn: version 1", res.info.version === 1, String(res.info.version));

// Nothing to chart is an error that says why.
open("test_data.mbp-1.v3.dbn.zst");
let message = await fails({ symbols: "NQH1" });
check("unknown symbol: says what the file has", message.includes("matched --symbol NQH1; the file has ESH1"), message);
check("unknown symbol: the file is still described", JSON.stringify(lastInfo?.symbols) === '[{"symbol":"ESH1","records":2}]' && lastInfo?.records === 2, JSON.stringify(lastInfo));
open("test_data.definition.v3.dbn.zst");
message = await fails();
check("definitions: says they are not charted", message.includes("none of its 2 records (schema definition)"), message);
api.open(new TextEncoder().encode("this is not a DBN file"), "notes.txt");
message = await fails();
check("not DBN: says so, and describes nothing", message.includes("notes.txt") && lastInfo === null, message);

// Opening a file lets go of the one before it. WebAssembly memory only ever
// grows, and a tab has 4 GiB of it at most, so a second large file must take
// the room of the first and not room of its own beside it.
{
  const MiB = 1024 * 1024;
  const memory = () => wasm.instance.exports.mem.buffer.byteLength;
  const large = new Uint8Array(32 * MiB);
  api.open(large, "large.dbn");
  const withOne = memory();
  for (let i = 0; i < 3; i++) api.open(large, "large.dbn");
  const grew = (memory() - withOne) / MiB;
  check("opening large files again: takes no more memory than one of them", grew < 16, `grew by ${grew} MiB over three more opens of 32 MiB`);
}

// The built-in samples chart without a file.
check("samples: listed", Array.isArray(JSON.parse(api.samples())) && JSON.parse(api.samples()).length >= 2, api.samples());
for (const sample of JSON.parse(api.samples())) {
  api.openSample(sample.id);
  // The page leaves volume on: it means a volume panel where there are candles.
  res = await chart({ volume: true });
  check(`sample ${sample.id}: says whether it is candles`, res.info.candles === (sample.id === "bars"), String(res.info.candles));
  check(`sample ${sample.id}: times in UTC`, res.option.useUTC === true);
  check(`sample ${sample.id}: draws`, seriesOf(res).length > 0 && seriesOf(res)[0].data.length > 100, String(seriesOf(res)[0]?.data?.length));
  check(`sample ${sample.id}: no warnings`, res.notes.length === 0, JSON.stringify(res.notes));
}

if (failures) {
  console.error(`${failures} check(s) failed`);
  process.exit(1);
}
console.log(`OK: chart.wasm (${api.version}) charted DBN files and samples under Node`);
process.exit(0);
