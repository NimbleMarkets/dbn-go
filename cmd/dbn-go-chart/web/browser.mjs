// Copyright (c) 2026 Neomantra Corp
//
// Opens the built chart page in headless Chrome and gives it files the two
// ways a person does: through the file input, and by dropping them on the
// page. smoke.mjs covers what the WebAssembly makes of a file; this covers
// the page getting the file to it.
//
// Usage: node browser.mjs WEB_DIR DATA_DIR
//   WEB_DIR   the built page, as web/build.sh leaves it
//   DATA_DIR  the repository's tests/data
// Chrome is found at $CHROME, or where it is usually installed.

import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";

const [webDir, dataDir] = process.argv.slice(2);
if (!webDir || !dataDir) {
  console.error("usage: node browser.mjs WEB_DIR DATA_DIR");
  process.exit(2);
}

function findChrome() {
  const candidates = [
    process.env.CHROME,
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/Applications/Chromium.app/Contents/MacOS/Chromium",
    "google-chrome",
    "google-chrome-stable",
    "chromium",
    "chromium-browser",
  ].filter(Boolean);
  for (const candidate of candidates) {
    if (candidate.includes("/") ? fs.existsSync(candidate) : spawnSync("which", [candidate]).status === 0) return candidate;
  }
  console.error("no Chrome found: set CHROME to its path");
  process.exit(2);
}

let failures = 0;
function check(what, ok, detail = "") {
  if (ok) return;
  failures++;
  console.error(`FAIL: ${what}${detail ? `: ${detail}` : ""}`);
}
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// The page is served from here. chart.wasm is held back for a moment, so that
// there is a time when the page is up and cannot chart yet.
const WASM_DELAY_MS = 1500;
const types = { ".html": "text/html", ".js": "text/javascript", ".wasm": "application/wasm" };
const server = http.createServer((request, response) => {
  const name = decodeURIComponent(new URL(request.url, "http://localhost").pathname).replace(/^\/+/, "") || "index.html";
  const file = path.join(webDir, name);
  if (!path.resolve(file).startsWith(path.resolve(webDir)) || !fs.existsSync(file) || fs.statSync(file).isDirectory()) {
    response.writeHead(404).end();
    return;
  }
  const send = () => {
    response.writeHead(200, { "Content-Type": types[path.extname(file)] ?? "application/octet-stream" });
    fs.createReadStream(file).pipe(response);
  };
  if (name === "chart.wasm") setTimeout(send, WASM_DELAY_MS);
  else send();
});
await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
const base = `http://127.0.0.1:${server.address().port}`;

const profile = fs.mkdtempSync(path.join(os.tmpdir(), "dbn-go-chart-browser-"));
const scratch = fs.mkdtempSync(path.join(os.tmpdir(), "dbn-go-chart-files-")); // files made for a test
const chrome = spawn(findChrome(), [
  "--headless=new", "--no-first-run", "--no-default-browser-check", "--disable-gpu",
  `--user-data-dir=${profile}`, "--remote-debugging-port=0", "--window-size=1400,900", "about:blank",
], { stdio: "ignore" });
async function finish(code) {
  // Chrome writes to its profile until it has gone.
  const gone = new Promise((resolve) => chrome.once("exit", resolve));
  chrome.kill();
  await Promise.race([gone, sleep(3000)]);
  server.close();
  try {
    fs.rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    fs.rmSync(scratch, { recursive: true, force: true });
  } catch {}
  process.exit(code);
}

// Chrome writes the port it chose for the DevTools protocol into its profile.
let port = 0;
for (let i = 0; i < 100 && !port; i++) {
  await sleep(100);
  try {
    port = Number(fs.readFileSync(path.join(profile, "DevToolsActivePort"), "utf8").split("\n")[0]);
  } catch {}
}
if (!port) {
  console.error("FAIL: Chrome did not start");
  await finish(1);
}
const targets = await (await fetch(`http://127.0.0.1:${port}/json`)).json();
const socket = new WebSocket(targets.find((target) => target.type === "page").webSocketDebuggerUrl);
await new Promise((resolve) => (socket.onopen = resolve));
let lastId = 0;
const waiting = new Map();
socket.onmessage = (message) => {
  const data = JSON.parse(message.data);
  if (data.id && waiting.has(data.id)) {
    waiting.get(data.id)(data);
    waiting.delete(data.id);
  }
};
const send = (method, params = {}) => new Promise((resolve) => {
  waiting.set(++lastId, resolve);
  socket.send(JSON.stringify({ id: lastId, method, params }));
});
async function evaluate(expression) {
  const reply = await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true });
  if (reply.result.exceptionDetails) throw new Error(JSON.stringify(reply.result.exceptionDetails));
  return reply.result.result.value;
}

// state is what the page shows: the info line, the error, and what is drawn.
const state = async () => JSON.parse(await evaluate(`JSON.stringify({
  ready: !!globalThis.dbnGoChart,
  status: document.getElementById("status").textContent,
  info: document.getElementById("info").hidden ? "" : document.getElementById("info").textContent,
  error: document.getElementById("error").hidden ? "" : document.getElementById("error").textContent,
  series: (globalThis.echarts?.getInstanceByDom(document.getElementById("chart"))?.getOption()?.series ?? []).map((s) => s.type + ":" + s.data.length),
  dragging: document.body.classList.contains("dragging"),
  symbols: [...document.forms.controls.elements.symbols.options].map((o) => o.value + "=" + o.textContent),
  symbol: document.forms.controls.elements.symbols.value,
  command: document.getElementById("command").textContent,
})`));
// settled waits until the page has charted name, or says why it could not.
async function settled(name) {
  let now;
  for (let i = 0; i < 100; i++) {
    await sleep(100);
    now = await state();
    if (now.status === "" && (now.info.startsWith(name) || now.error.includes(name))) return now;
  }
  return now;
}
async function load() {
  await send("Page.navigate", { url: `${base}/index.html` });
  for (let i = 0; i < 100; i++) {
    await sleep(50);
    if (await evaluate(`document.readyState !== "loading" && !!document.getElementById("file")`)) return;
  }
}
async function ready() {
  for (let i = 0; i < 200; i++) {
    await sleep(50);
    const now = await state();
    if (now.ready && now.status === "") return;
  }
}
// drop drags a file from outside the browser onto the page, as Chrome sees it.
async function drop(file, x = 700, y = 500) {
  const data = { items: [], files: [file], dragOperationsMask: 1 };
  for (const type of ["dragEnter", "dragOver", "drop"]) {
    const reply = await send("Input.dispatchDragEvent", { type, x, y, data });
    if (reply.error) throw new Error(`${type}: ${JSON.stringify(reply.error)}`);
  }
}
async function choose(file) {
  const root = (await send("DOM.getDocument")).result.root.nodeId;
  const input = (await send("DOM.querySelector", { nodeId: root, selector: "#file" })).result.nodeId;
  await send("DOM.setFileInputFiles", { nodeId: input, files: [file] });
}
const data = (name) => path.resolve(dataDir, name);

await send("Page.enable");
await send("DOM.enable");
await send("Runtime.enable");

// The file dialog must offer every file. A list of extensions is the system's
// to interpret, and it can leave a .dbn.zst file greyed out.
await load();
const accept = await evaluate(`document.getElementById("file").getAttribute("accept")`);
check("the file input offers every file", accept === null, `accept="${accept}"`);

// Chosen through the file input: zstd, and plain.
await ready();
let now;
for (const [name, series] of [
  ["test_data.ohlcv-1s.v3.dbn.zst", "candlestick:2,bar:2"],
  ["test_data.mbp-1.v3.dbn.zst", "line:2,line:2"],
  ["test_data.ohlcv-1s.v1.dbn", "candlestick:2,bar:2"],
]) {
  await choose(data(name));
  now = await settled(name);
  check(`chosen ${name}: charted`, now.info.startsWith(name) && now.series.join(",") === series, JSON.stringify(now));
}

// The symbol field is a list of the file's symbols, to choose one from. It
// stays when the choice leaves nothing to chart.
check("the symbol list: all, then the file's symbols", now.symbols.join("|") === "=all|ESH1=ESH1 (2 records)", now.symbols.join("|"));
await evaluate(`(() => { const el = document.forms.controls.elements.symbols; el.value = "ESH1"; el.dispatchEvent(new Event("change", { bubbles: true })); })()`);
await sleep(1500);
now = await state();
check("a symbol chosen from the list: charted", now.series.join(",") === "candlestick:2,bar:2" && now.symbol === "ESH1" && now.error === "", JSON.stringify(now));
await evaluate(`(() => { const el = document.forms.controls.elements.start; el.value = "2030-01-01"; el.dispatchEvent(new Event("change", { bubbles: true })); })()`);
await sleep(1500);
now = await state();
check("nothing to chart: the error, with the list and the choice kept", now.error.includes("--start 2030-01-01") && now.symbols.length === 2 && now.symbol === "ESH1" && now.info.startsWith("test_data.ohlcv-1s.v1.dbn"), JSON.stringify(now));

// The page shows the command that draws the same chart. It must be safe to
// paste: a file whose name starts with "-" would be read as a flag.
check("the command line: the choices made, then the file", now.command.includes(" -s ESH1 --start 2030-01-01 ") && now.command.endsWith(" test_data.ohlcv-1s.v1.dbn"), now.command);
for (const [name, shown] of [
  ["-trades.dbn", "./-trades.dbn"],
  ["-my trades.dbn", "'./-my trades.dbn'"],
]) {
  fs.copyFileSync(data("test_data.trades.dbn"), path.join(scratch, name));
  await choose(path.join(scratch, name));
  now = await settled(name);
  check(`the command line for ${name}: a file, not a flag`, now.command.endsWith(` ${shown}`), now.command);
}

// Dropped on the page: zstd and plain, on the chart and on a text field.
for (const [name, series, x, y] of [
  ["test_data.bbo-1m.v3.dbn.zst", "line:4,line:4", 700, 500],
  ["test_data.trades.v3.dbn.zst", "line:2", 300, 196],
  ["test_data.trades.dbn", "line:2", 700, 500],
]) {
  await drop(data(name), x, y);
  now = await settled(name);
  check(`dropped ${name}: charted`, now.info.startsWith(name) && now.series.join(",") === series, JSON.stringify(now));
  check(`dropped ${name}: the page is no longer marked as dragged over`, now.dragging === false);
  check(`dropped ${name}: the last file's choice of symbol is forgotten`, now.symbol === "", now.symbol);
}

// A dropped file that cannot be charted says why.
await drop(data("test_data.definition.v3.dbn.zst"));
now = await settled("test_data.definition.v3.dbn.zst");
check("dropped definitions: says why", now.error.includes("none of its 2 records"), JSON.stringify(now));

// A file given before the page can chart is charted once it can. The page
// says it has the file in the meantime.
await load();
now = await state();
check("the page is up before it can chart", now.ready === false, JSON.stringify(now));
await drop(data("test_data.bbo-1m.v3.dbn.zst"));
await sleep(100);
now = await state();
check("an early drop: the page says it has the file", now.status.includes("test_data.bbo-1m.v3.dbn.zst"), JSON.stringify(now));
now = await settled("test_data.bbo-1m.v3.dbn.zst");
check("an early drop: charted once the page can", now.series.join(",") === "line:4,line:4", JSON.stringify(now));

await load();
await choose(data("test_data.ohlcv-1s.v3.dbn.zst"));
now = await settled("test_data.ohlcv-1s.v3.dbn.zst");
check("an early choice: charted once the page can", now.series.join(",") === "candlestick:2,bar:2", JSON.stringify(now));

if (failures) {
  console.error(`${failures} check(s) failed`);
  await finish(1);
}
console.log("OK: the page charted .dbn and .dbn.zst files chosen and dropped in Chrome, before and after it was ready");
await finish(0);
