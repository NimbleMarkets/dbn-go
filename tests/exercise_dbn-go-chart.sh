#!/bin/bash
# Exercises dbn-go-chart as a command: every sample file it can chart, each
# output format, the filters, standard input, and what it says when there is
# nothing to chart. Nothing here needs a terminal: output that is not going to
# one is printed once.

set -euo pipefail

DBN_GO_CHART=${DBN_GO_CHART:-./bin/dbn-go-chart}

DATA=tests/data
OHLCV_FILE=${DATA}/test_data.ohlcv-1s.v3.dbn.zst  # two bars for ESH1, at 13:00:00 and 13:00:01
MBP1_FILE=${DATA}/test_data.mbp-1.v3.dbn.zst      # two mbp-1 records for ESH1, instrument_id 5482
TRADES_FILE=${DATA}/test_data.trades.v3.dbn.zst   # two trades for ESH1

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT
OUT="${WORK_DIR}/out"
ERR="${WORK_DIR}/err"

fail() {
    echo "FAIL: $*" >&2
    if [ -s "${ERR}" ]; then
        echo "--- stderr ---" >&2
        cat "${ERR}" >&2
    fi
    exit 1
}

# chart ARGS... runs the command, leaving what it printed in OUT and what it
# said in ERR. It must succeed.
chart() {
    echo "$ dbn-go-chart $*"
    "${DBN_GO_CHART}" "$@" >"${OUT}" 2>"${ERR}" || fail "dbn-go-chart $* exited $?"
}

# chart_fails TEXT ARGS... runs the command, which must fail saying TEXT and
# print no chart.
chart_fails() {
    local text=$1
    shift
    echo "$ dbn-go-chart $*   (must fail)"
    if "${DBN_GO_CHART}" "$@" >"${OUT}" 2>"${ERR}"; then
        fail "dbn-go-chart $* succeeded, and should have failed saying '${text}'"
    fi
    grep -q -e "${text}" "${ERR}" || fail "dbn-go-chart $* did not say '${text}'"
    [ ! -s "${OUT}" ] || fail "dbn-go-chart $* failed and still printed something"
}

# expect_out TEXT and expect_err TEXT: the last run printed or said TEXT.
expect_out() { grep -q -e "$1" "${OUT}" || fail "expected the output to hold '$1'"; }
expect_err() { grep -q -e "$1" "${ERR}" || fail "expected the command to say '$1'"; }

# expect_quiet: the last run said nothing, so the chart drew without warnings.
expect_quiet() { [ ! -s "${ERR}" ] || fail "expected nothing on stderr"; }

# expect_points N: the last run's flint document holds N rows.
expect_points() {
    local n
    n=$(grep -o '"time":' "${OUT}" | wc -l | tr -d ' ')
    [ "${n}" -eq "$1" ] || fail "expected $1 points, got ${n}"
}

###############################################################################
# Every sample file that holds something to chart draws, in every DBN version,
# at the size asked for. A sample added later is covered too.

charted=0
for file in "${DATA}"/test_data.*.dbn "${DATA}"/test_data.*.dbn.zst; do
    case "${file}" in
    *.definition.* | *.status.* | *.ohlcv-1d.*) continue ;; # nothing to chart: see the end
    esac
    chart -W 60 -H 12 "${file}"
    expect_quiet
    lines=$(wc -l <"${OUT}" | tr -d ' ')
    [ "${lines}" -eq 12 ] || fail "${file}: asked for 12 rows, got ${lines}"
    charted=$((charted + 1))
done
[ "${charted}" -ge 39 ] || fail "only ${charted} sample files were charted"

###############################################################################
# What is drawn: candlesticks for OHLCV, lines for the rest, or the fields
# asked for.

chart -f flint "${OHLCV_FILE}"
expect_out '"chartType":"Candlestick Chart"'
expect_out '"title":"GLBX.MDP3 ohlcv-1s ESH1"'
expect_points 2

chart -f flint -c line "${OHLCV_FILE}"
expect_out '"chartType":"Line Chart"'

chart -f flint "${MBP1_FILE}"
expect_out '"chartType":"Line Chart"'
expect_out '"series":"bid"'
expect_out '"series":"ask"'

chart -f flint -F mid,spread -t 'A title' "${MBP1_FILE}"
expect_out '"series":"mid"'
expect_out '"series":"spread"'
expect_out '"title":"A title"'

chart_fails 'candlestick charts need OHLCV records' -f flint -c candle "${MBP1_FILE}"
chart_fails 'unknown field "nope"' -f flint -F nope "${MBP1_FILE}"
chart_fails 'unknown format "nope"' -f nope "${MBP1_FILE}"

###############################################################################
# Which records are drawn.

chart -f flint -s ESH1 -i 5482 "${OHLCV_FILE}"
expect_points 2

chart -f flint --start 2020-12-28T13:00:01 "${OHLCV_FILE}"
expect_points 1
expect_out '"time":"2020-12-28T13:00:01.000Z"'

chart -f flint --end 2020-12-28T13:00:01 "${OHLCV_FILE}"
expect_points 1
expect_out '"time":"2020-12-28T13:00:00.000Z"'

chart -f flint -n 1 "${OHLCV_FILE}"
expect_points 1
expect_err 'stopped at --limit 1 records'

chart -v -f flint "${MBP1_FILE}"
expect_err '2 of 2 records matched'

###############################################################################
# The output formats that are files.

chart -f raster -o "${WORK_DIR}/chart.png" "${OHLCV_FILE}"
[ "$(head -c 4 "${WORK_DIR}/chart.png" | tail -c 3)" = 'PNG' ] || fail "chart.png is not a PNG"

chart -f echarts -o "${WORK_DIR}/chart.html" "${OHLCV_FILE}"
grep -q '<!doctype html>' "${WORK_DIR}/chart.html" || fail "chart.html is not an HTML page"
grep -q 'echarts.min.js' "${WORK_DIR}/chart.html" || fail "chart.html does not load ECharts"
if grep -q 'Volume' "${WORK_DIR}/chart.html"; then fail "a volume panel was drawn without --volume"; fi

chart -f echarts --volume -o "${WORK_DIR}/chart.js" "${OHLCV_FILE}"
grep -q '^const option = {' "${WORK_DIR}/chart.js" || fail "chart.js does not define the option"
grep -q 'Volume' "${WORK_DIR}/chart.js" || fail "--volume drew no volume panel"

chart -f echarts -o "${WORK_DIR}/chart.json" "${MBP1_FILE}"
[ "$(head -c 1 "${WORK_DIR}/chart.json")" = '{' ] || fail "chart.json is not a JSON object"

chart -f echarts "${MBP1_FILE}" # with no --output, the page goes to stdout
expect_out '<!doctype html>'

chart -f flint --volume "${MBP1_FILE}"
expect_err 'volume applies only to candlestick charts'

chart -f raster -o - "${OHLCV_FILE}" # '-' is stdout, here a file: the PNG goes to it
[ "$(head -c 4 "${OUT}" | tail -c 3)" = 'PNG' ] || fail "-f raster -o - did not write a PNG to stdout"

chart_fails 'raster output needs a terminal' -f raster "${OHLCV_FILE}"
chart_fails '--print cannot print a raster chart' -f raster --print "${OHLCV_FILE}"

###############################################################################
# Standard input, plain and zstd.

echo "$ dbn-go-chart -f flint - < ${DATA}/test_data.trades.dbn"
"${DBN_GO_CHART}" -f flint - <"${DATA}/test_data.trades.dbn" >"${OUT}" 2>"${ERR}" || fail "reading DBN from standard input failed"
expect_points 2

echo "$ dbn-go-chart -z -f flint - < ${TRADES_FILE}"
"${DBN_GO_CHART}" -z -f flint - <"${TRADES_FILE}" >"${OUT}" 2>"${ERR}" || fail "reading zstd DBN from standard input failed"
expect_points 2

###############################################################################
# Nothing to chart: the command says why, and names only the filters given.

chart_fails 'test_data.ohlcv-1d.v3.dbn.zst has no records' "${DATA}/test_data.ohlcv-1d.v3.dbn.zst"
chart_fails 'none of its 2 records (schema definition)' "${DATA}/test_data.definition.v3.dbn.zst"
chart_fails 'none of its 4 records (schema status)' "${DATA}/test_data.status.v3.dbn.zst"

chart_fails 'matched --symbol NQH1; the file has ESH1' -s NQH1 "${MBP1_FILE}"
chart_fails 'matched --start 2030-01-01; the file has ESH1, from 2020-12-28T13:00:00' --start 2030-01-01 "${MBP1_FILE}"

chart_fails 'no such file' "${DATA}/no-such-file.dbn"

###############################################################################
# The version says what the command was built from, as the other commands' do.

chart --version
expect_out '^dbn-go-chart version '
expect_out 'revision:'
expect_out 'go version:'

###############################################################################
# Every flag the command has is documented. Only the names are compared: how
# the help text is laid out changes with the flag library.

: >"${ERR}"
flags=$("${DBN_GO_CHART}" --help | sed -n '/^Flags:$/,$p' | grep -o -e '--[a-z][a-z-]*' | sort -u)
[ "$(echo "${flags}" | wc -l | tr -d ' ')" -ge 20 ] || fail "dbn-go-chart --help lists too few flags"
for doc in cmd/README.md docs/hugo/content/dbn-go-chart/_index.md; do
    echo "$ dbn-go-chart --help   (flags looked for in ${doc})"
    for flag in ${flags}; do
        grep -q -e "${flag}" "${doc}" || fail "${doc} does not mention ${flag}"
    done
done

echo "OK: ${charted} sample files charted, with every file format, filter and failure checked"
