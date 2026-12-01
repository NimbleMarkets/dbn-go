#!/bin/bash
# Exercises dbn-go-live-server with several dbn-go-live clients at once, each
# its own process: a stream fanned out to every listener, and replay sessions
# running side by side. Every client's output is checked on its own.

set -euo pipefail

DBN_GO_FILE=${DBN_GO_FILE:-./bin/dbn-go-file}
DBN_GO_LIVE=${DBN_GO_LIVE:-./bin/dbn-go-live}
DBN_GO_LIVE_SERVER=${DBN_GO_LIVE_SERVER:-./bin/dbn-go-live-server}

HOST=127.0.0.1
KEY="$(printf 'a%.0s' {1..32})"
MBP1_FILE=tests/data/test_data.mbp-1.v3.dbn.zst     # two mbp-1 records for ESH1, instrument_id 5482
TRADES_FILE=tests/data/test_data.trades.v3.dbn.zst  # two trades for ESH1

WORK_DIR="$(mktemp -d)"
SERVER_PID=""
SERVER_LOG=""
PORT=""
CLIENT_NAMES=()
CLIENT_PIDS=()

stop_clients() {
    local pid
    for pid in ${CLIENT_PIDS[@]+"${CLIENT_PIDS[@]}"}; do
        kill "${pid}" 2>/dev/null || true
        wait "${pid}" 2>/dev/null || true
    done
    CLIENT_NAMES=()
    CLIENT_PIDS=()
}

stop_server() {
    if [ -n "${SERVER_PID}" ]; then
        kill "${SERVER_PID}" 2>/dev/null || true
        wait "${SERVER_PID}" 2>/dev/null || true
        SERVER_PID=""
    fi
}

cleanup() {
    stop_clients
    stop_server
    rm -rf "${WORK_DIR}"
}
trap cleanup EXIT

fail() {
    echo "FAIL: $*" >&2
    if [ -n "${SERVER_LOG}" ] && [ -f "${SERVER_LOG}" ]; then
        echo "--- server log ---" >&2
        cat "${SERVER_LOG}" >&2
    fi
    exit 1
}

# start_server INPUT ARGS... starts the server reading INPUT on stdin and
# listening on an ephemeral port, which it reads back from the server's log so
# the test can't collide with (or connect to) another process.
start_server() {
    local input=$1
    shift
    SERVER_LOG="${WORK_DIR}/server.$#.$RANDOM.log"
    PORT=""
    echo "$ dbn-go-live-server $* -l ${HOST}:0"
    "${DBN_GO_LIVE_SERVER}" "$@" -l "${HOST}:0" <"${input}" >"${SERVER_LOG}" 2>&1 9>&- &
    SERVER_PID=$!
    for _ in $(seq 1 100); do
        kill -0 "${SERVER_PID}" 2>/dev/null || fail "server exited before listening"
        PORT=$(sed -n "s/.*msg=listening addr=${HOST}:\([0-9][0-9]*\).*/\1/p" "${SERVER_LOG}")
        [ -n "${PORT}" ] && return
        sleep 0.1
    done
    fail "server did not report its listen address"
}

# start_client NAME ARGS... starts a client in the background. Its DBN output
# goes to NAME.dbn and what it says to NAME.err.
start_client() {
    local name=$1
    shift
    echo "$ dbn-go-live -d GLBX.MDP3 $*   (${name})"
    "${DBN_GO_LIVE}" -g "${HOST}" -p "${PORT}" -k "${KEY}" -d GLBX.MDP3 -o "${WORK_DIR}/${name}.dbn" "$@" \
        2>"${WORK_DIR}/${name}.err" 9>&- &
    CLIENT_NAMES+=("${name}")
    CLIENT_PIDS+=($!)
}

# wait_client NAME waits for the client and leaves its exit status in
# CLIENT_STATUS. It must run in this shell, which is the client's parent.
CLIENT_STATUS=0
wait_client() {
    local i
    for i in "${!CLIENT_NAMES[@]}"; do
        if [ "${CLIENT_NAMES[$i]}" = "$1" ]; then
            if wait "${CLIENT_PIDS[$i]}"; then CLIENT_STATUS=0; else CLIENT_STATUS=$?; fi
            return
        fi
    done
    fail "no client named $1"
}

# expect_ok NAME MBP1 TRADES: the client exited cleanly, having received
# exactly MBP1 mbp-1 records and TRADES trades, all for instrument_id 5482.
expect_ok() {
    local name=$1
    wait_client "${name}"
    [ "${CLIENT_STATUS}" -eq 0 ] || fail "${name}: exited ${CLIENT_STATUS}: $(cat "${WORK_DIR}/${name}.err")"
    "${DBN_GO_FILE}" json "${WORK_DIR}/${name}.dbn" >"${WORK_DIR}/${name}.json" || fail "${name}: dbn-go-file json failed"
    # The mbp-1 rtype is 1 and the trades rtype is 0; anything else is a
    # symbol mapping or a system message from the gateway.
    local mbp1 trades other
    mbp1=$(grep -c '"rtype":1,.*"instrument_id":5482' "${WORK_DIR}/${name}.json" || true)
    trades=$(grep -c '"rtype":0,.*"instrument_id":5482' "${WORK_DIR}/${name}.json" || true)
    other=$(grep -c -v -e '"rtype":1,.*"instrument_id":5482' -e '"rtype":0,.*"instrument_id":5482' \
        -e '"rtype":22,' -e '"rtype":23,' "${WORK_DIR}/${name}.json" || true)
    [ "${mbp1}" -eq "$2" ] || fail "${name}: expected $2 mbp-1 records, got ${mbp1}"
    [ "${trades}" -eq "$3" ] || fail "${name}: expected $3 trades, got ${trades}"
    [ "${other}" -eq 0 ] || fail "${name}: ${other} records that are neither its data nor the gateway's"
}

# expect_refused NAME TEXT: the client exited with an error that says TEXT,
# and received no data.
expect_refused() {
    local name=$1
    wait_client "${name}"
    [ "${CLIENT_STATUS}" -ne 0 ] || fail "${name}: expected the client to fail, and it exited 0"
    grep -q "$2" "${WORK_DIR}/${name}.err" || fail "${name}: expected an error saying '$2', got: $(cat "${WORK_DIR}/${name}.err")"
    if [ -s "${WORK_DIR}/${name}.dbn" ]; then
        "${DBN_GO_FILE}" json "${WORK_DIR}/${name}.dbn" >"${WORK_DIR}/${name}.json" || fail "${name}: dbn-go-file json failed"
        if grep -q -e '"rtype":1,' -e '"rtype":0,' "${WORK_DIR}/${name}.json"; then
            fail "${name}: a refused client received data"
        fi
    fi
}

# data_records NAME prints the client's data records, without the gateway's own
# messages, whose timestamps are the session's.
data_records() {
    grep -e '"rtype":1,' -e '"rtype":0,' "${WORK_DIR}/$1.json" || true
}

###############################################################################
# Stream: one input, fanned out to every client that is listening.
#
# The input is held back until every client has started its session, so all of
# them are connected at once and none can finish before the others. A live
# stream is not replayed: a client that started late would miss the records.

FIFO="${WORK_DIR}/stream.fifo"
mkfifo "${FIFO}"
exec 9<>"${FIFO}" # hold the FIFO open for writing, without sending anything yet

start_server "${FIFO}" stream -v -z -d GLBX.MDP3 --wait-for-client --at-end close

start_client same1 -s mbp-1 ESH1
start_client same2 -s mbp-1 ESH1
start_client all -s mbp-1 ALL_SYMBOLS
start_client byid -s mbp-1 -i instrument_id 5482
start_client other-schema -s trades ESH1
start_client unknown -s mbp-1 NQH1
NCLIENTS=${#CLIENT_PIDS[@]}

started=0
for _ in $(seq 1 100); do
    started=$(grep -c 'session started' "${SERVER_LOG}" || true)
    [ "${started}" -ge "${NCLIENTS}" ] && break
    sleep 0.1
done
[ "${started}" -eq "${NCLIENTS}" ] || fail "stream: ${started} of ${NCLIENTS} clients started their sessions"

echo "$ cat ${MBP1_FILE} > fifo   (with ${NCLIENTS} clients listening)"
cat "${MBP1_FILE}" >&9
exec 9>&-

expect_ok same1 2 0
expect_ok same2 2 0
expect_ok all 2 0
expect_ok byid 2 0
expect_ok other-schema 0 0 # the stream holds no trades: nothing but the gateway's messages
expect_refused unknown 'Failed to resolve symbols: NQH1'

# Two clients with the same subscription received the same records.
[ "$(data_records same1)" = "$(data_records same2)" ] || fail "stream: two clients with one subscription received different records"

CLIENT_NAMES=()
CLIENT_PIDS=()
stop_server

###############################################################################
# Replay: every client has a session of its own, and gets the whole of what it
# subscribed to whatever the others are doing.

start_server /dev/null replay -f "${MBP1_FILE}" -f "${TRADES_FILE}" -r 0 --at-end close

start_client mbp1 -s mbp-1 ESH1
start_client trades -s trades ESH1
start_client both -s mbp-1 -s trades ESH1
start_client all -s mbp-1 ALL_SYMBOLS
start_client byid -s trades -i instrument_id 5482
start_client unknown -s mbp-1 NQH1
for n in 1 2 3 4 5 6; do
    start_client "burst${n}" -s mbp-1 -s trades ESH1
done
NREPLAY=${#CLIENT_PIDS[@]}

expect_ok mbp1 2 0
expect_ok trades 0 2
expect_ok both 2 2
expect_ok all 2 0
expect_ok byid 0 2
expect_refused unknown 'Failed to resolve symbols: NQH1'
for n in 1 2 3 4 5 6; do
    expect_ok "burst${n}" 2 2
    [ "$(data_records "burst${n}")" = "$(data_records both)" ] || fail "replay: burst${n} received different records from another client with its subscription"
done

CLIENT_NAMES=()
CLIENT_PIDS=()
stop_server

echo "OK: a stream reached ${NCLIENTS} client processes listening at once, and ${NREPLAY} replay sessions side by side each delivered what was asked of it"
