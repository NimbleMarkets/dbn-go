# `dbn-go-wasm-bench`

A development tool that measures how fast `dbn-go` decodes DBN inside a browser. It is not part of a release.

It serves a page. The page loads the decoder as WebAssembly, fetches a DBN file into memory, decodes it several times, and posts what it measured back to the server, which prints a summary. One run reports megabytes and records per second, and how much WebAssembly memory the page ended up with.

## Run it in headless Chrome

```
$ task wasm-bench -- --chrome
serving synthetic-mbo-2000000.dbn.zst (40197266 bytes, 2000000 records), 5 runs per visit
  open http://127.0.0.1:8080/
running headless /Applications/Google Chrome.app/Contents/MacOS/Google Chrome
result from Mozilla/5.0 (...) HeadlessChrome/158.0.0.0 Safari/537.36
  input   synthetic-mbo-2000000.dbn.zst: 40.2 MB compressed, 112.0 MB of DBN, 2000000 records
  best    0.453 s of 5 runs (median 0.453 s)
  speed   247.5 MB/s of DBN, 4419890 records/s
  memory  54.0 MB after the first run, 91.0 MB after the last; the binary is 4.0 MB
```

`task wasm-bench` builds the server (`bin/dbn-go-wasm-bench`) and the page's files (`bin/wasm-bench/bench.wasm` and Go's `wasm_exec.js`), then runs the server with the flags after `--`. With `--chrome` it starts a headless Chrome on the page, waits for one result, and exits; the exit code is non-zero if the page reported an error. Pass a path (`--chrome=/path/to/chrome`) if it does not find one.

## Run it with TinyGo

The decoder also builds with [TinyGo](https://tinygo.org) (`-gc=boehm`), which makes a much smaller binary:

```
$ task wasm-bench-tinygo -- --chrome
...
  best    0.375 s of 5 runs (median 0.386 s)
  speed   298.3 MB/s of DBN, 5327651 records/s
  memory  58.5 MB after the first run, 58.5 MB after the last; the binary is 0.7 MB
```

That builds into `bin/wasm-bench-tinygo` and runs the same server with `--wasm-dir` pointing there, so every flag below works the same way. On one machine, on the same input, in headless Chrome 158:

| | Go 1.27 | TinyGo 0.44 `-gc=boehm -opt=2` | TinyGo 0.44 `-gc=boehm -opt=z` |
| --- | --- | --- | --- |
| Binary | 3.98 MB | 0.70 MB | 0.54 MB |
| Binary, gzipped | 1.11 MB | 0.24 MB | 0.19 MB |
| Decode speed | 244 MB/s | 298 MB/s | 252 MB/s |
| Records per second | 4.4 million | 5.3 million | 4.5 million |
| Memory, 40 MB input, first run | 54 MB | 59 MB | 59 MB |
| Memory, 40 MB input, fifth run | 91 MB | 59 MB | 59 MB |
| Memory, 10 MB input, first run | 24 MB | 24 MB | |
| Memory, 10 MB input, fifth run | 51 MB | 24 MB | |

With `-gc=boehm`, TinyGo collects the previous run's garbage before it asks for more memory, so the 40 MB input stays at 59 MB from the first run through the fifth (TinyGo's default `precise` collector jumps to 101 MB on the first run).

Which build decodes faster depends on the browser. In Safari 27 on the same machine the order is the other way round:

| | Go 1.27 | TinyGo 0.44 `-opt=2` |
| --- | --- | --- |
| Headless Chrome 158 | 244 MB/s | 302 MB/s |
| Safari 27 | 330 MB/s | 186 MB/s |

So measure in the browser you ship to.

## What it measures

By default the input is a synthetic stream of MBO records (`--records`, 2,000,000 by default), compressed with zstd. It describes no real market, and it compresses less well than real order data, so treat its megabytes per second as a floor for the decompression half. To measure a real file, pass `--file`. The file is read into memory and served as it is, plain or zstd.

The page copies the file into the WebAssembly program once, then times each decode: detect zstd, decompress, and scan every record. The server counts the records natively first, and the page fails the run if it decodes a different number.

Megabytes are 10^6 bytes, and megabytes per second counts decompressed DBN.

**Memory.** WebAssembly memory never shrinks, so its size after a run is the peak so far. It grows from run to run because each decode allocates a fresh zstd window (about 9 MB for a stream compressed at the highest level) and Go collects the old ones only when the heap has doubled. The figure after the first run is the cost of holding the file and decoding it once.

| Flag | |
| --- | --- |
| `-l`, `--listen` | Address to serve on. Default `127.0.0.1:8080`. |
| `-f`, `--file` | DBN file to decode, plain or zstd. A synthetic stream when not set. |
| `--records` | Records in the synthetic stream. Default 2,000,000. |
| `--runs` | Times the page decodes the input. Default 5. |
| `--cert`, `--key` | TLS certificate and key. Serves HTTPS when both are set. |
| `-o`, `--out` | Append each result to this file, one line of JSON per result. |
| `--once` | Exit after the first result. |
| `--chrome` | Run the page in headless Chrome and exit. |
| `--timeout` | Give up when no result arrives in this long. |
| `--wasm-dir` | Where `bench.wasm` and `wasm_exec.js` are. Default `bin/wasm-bench`. |

## Run it on an iPhone

The phone opens the page from your computer over the local network. These steps serve it over HTTPS with a certificate the phone trusts.

1. **Build.** `task build-wasm-bench`

2. **Make a certificate** for the name or address the phone will use. Either:

   - **[mkcert](https://github.com/FiloSottile/mkcert)**, for a computer and phone on the same Wi-Fi:

     ```
     $ mkcert -install
     $ mkcert -cert-file bench-cert.pem -key-file bench-key.pem 192.168.1.20
     ```

     Use your computer's address in place of `192.168.1.20`. Then make the phone trust mkcert's root certificate: send `rootCA.pem` from the directory `mkcert -CAROOT` prints to the phone (AirDrop works), install the profile under Settings > General > VPN & Device Management, and switch it on under Settings > General > About > Certificate Trust Settings.

   - **[Tailscale](https://tailscale.com/kb/1153/enabling-https)**, if both are on your tailnet. `tailscale cert your-machine.your-tailnet.ts.net` writes a certificate the phone already trusts, with nothing to install.

3. **Serve** on all interfaces, and keep the results:

   ```
   $ ./bin/dbn-go-wasm-bench --listen 0.0.0.0:8443 \
       --cert bench-cert.pem --key bench-key.pem --out results.jsonl
   serving synthetic-mbo-2000000.dbn.zst (40197266 bytes, 2000000 records), 5 runs per visit
     open https://127.0.0.1:8443/
     open https://192.168.1.20:8443/
   ```

4. **Open the address** it prints in Safari on the phone. The page shows each run as it finishes and ends with "Done. Results sent." The summary appears in the terminal, and the whole result, including the phone's user agent and every run, is a line in `results.jsonl`.

5. **Reload** the page to measure again. Stop the server with Ctrl-C.

Things that change the numbers: Low Power Mode, a warm phone, and other open tabs. If Safari reloads or blanks the page, it ran out of memory; the default input needs about 55 MB to decode once and about 90 MB by the fifth run, so try `--records 500000`.

Anyone who can reach the port can download the input. Market data is usually licensed, so do not serve a real file on a network you do not control, and stop the server when you are done.

### It has to be HTTPS

The page loads over plain `http://` too, and in Safari the numbers it then gives are wrong. Safari runs WebAssembly many times slower on a page that is not a secure context, which is any page served over plain HTTP from an address other than localhost. Measured in Safari on one Mac, same input, same binary:

| Address | Go build | TinyGo build |
| --- | --- | --- |
| `http://127.0.0.1` or `https://` | 0.35 s | 0.60 s |
| `http://` to the machine's LAN address | 10.7 s | 9.0 s |

An iPhone shows the same gap. Chrome does not. The page says so when it is not a secure context, and the server's summary carries a warning.

If a certificate is more trouble than it is worth, [Tailscale Serve](https://tailscale.com/kb/1312/serve) gives the phone an `https://` address with none: run the benchmark server on plain HTTP on localhost, and `tailscale serve --bg 8080` in another terminal.
