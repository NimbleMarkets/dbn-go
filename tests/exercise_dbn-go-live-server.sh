#!/bin/bash
# Exercises dbn-go-live-server end to end: serves a test file at full speed
# and subscribes to it with dbn-go-live.

set -euo pipefail

DBN_GO_FILE=${DBN_GO_FILE:-./bin/dbn-go-file}
DBN_GO_LIVE=${DBN_GO_LIVE:-./bin/dbn-go-live}
DBN_GO_LIVE_SERVER=${DBN_GO_LIVE_SERVER:-./bin/dbn-go-live-server}

HOST=127.0.0.1
PORT=""
DATA_FILE=tests/data/test_data.mbp-1.v3.dbn.zst

WORK_DIR="$(mktemp -d)"
OUT="${WORK_DIR}/live.dbn"
SERVER_PID=""

cleanup() {
    if [ -n "${SERVER_PID}" ]; then
        kill "${SERVER_PID}" 2>/dev/null || true
        wait "${SERVER_PID}" 2>/dev/null || true
    fi
    rm -rf "${WORK_DIR}"
}
trap cleanup EXIT

fail() {
    echo "FAIL: $*" >&2
    if [ -f "${WORK_DIR}/server.log" ]; then
        echo "--- server log ---" >&2
        cat "${WORK_DIR}/server.log" >&2
    fi
    exit 1
}

# Listen on an ephemeral port and read the one chosen from the server's log,
# so the test can't collide with (or connect to) another process.
echo "$ dbn-go-live-server -f '${DATA_FILE}' -r 0 --at-end close -l ${HOST}:0"
"${DBN_GO_LIVE_SERVER}" -f "${DATA_FILE}" -r 0 --at-end close -l "${HOST}:0" >"${WORK_DIR}/server.log" 2>&1 &
SERVER_PID=$!

# Wait up to 10s for the server to listen.
for _ in $(seq 1 100); do
    if ! kill -0 "${SERVER_PID}" 2>/dev/null; then
        fail "server exited before listening"
    fi
    PORT=$(sed -n "s/.*msg=listening addr=${HOST}:\([0-9][0-9]*\).*/\1/p" "${WORK_DIR}/server.log")
    [ -n "${PORT}" ] && break
    sleep 0.1
done
[ -n "${PORT}" ] || fail "server did not report its listen address"

echo "$ dbn-go-live -g ${HOST} -p ${PORT} -d GLBX.MDP3 -s mbp-1 -o ${OUT} ESH1"
"${DBN_GO_LIVE}" -g "${HOST}" -p "${PORT}" -k "$(printf 'a%.0s' {1..32})" -d GLBX.MDP3 -s mbp-1 -o "${OUT}" ESH1 \
    || fail "dbn-go-live failed"

echo "$ dbn-go-file json ${OUT}"
"${DBN_GO_FILE}" json "${OUT}" > "${WORK_DIR}/live.json" || fail "dbn-go-file json failed"

# The mbp-1 rtype is 1; both records are for ESH1's instrument_id 5482.
nrecords=$(grep -c '"rtype":1,' "${WORK_DIR}/live.json" || true)
nmatching=$(grep -c '"rtype":1,.*"instrument_id":5482' "${WORK_DIR}/live.json" || true)
[ "${nrecords}" -eq 2 ] || fail "expected 2 mbp-1 records, got ${nrecords}"
[ "${nmatching}" -eq 2 ] || fail "expected 2 records with instrument_id 5482, got ${nmatching}"

kill "${SERVER_PID}" 2>/dev/null || true
wait "${SERVER_PID}" 2>/dev/null || true
SERVER_PID=""

# Exercise 'stream' subcommand reading a zstd DBN stream from stdin
STREAM_OUT="${WORK_DIR}/stream.dbn"
PORT=""
echo "$ dbn-go-live-server stream -z --at-end close -l ${HOST}:0 < '${DATA_FILE}'"
"${DBN_GO_LIVE_SERVER}" stream -z --at-end close -l "${HOST}:0" <"${DATA_FILE}" >"${WORK_DIR}/stream_server.log" 2>&1 &
SERVER_PID=$!

for _ in $(seq 1 100); do
    if ! kill -0 "${SERVER_PID}" 2>/dev/null; then
        cat "${WORK_DIR}/stream_server.log" >&2 || true
        fail "stream server exited before listening"
    fi
    PORT=$(sed -n "s/.*msg=listening addr=${HOST}:\([0-9][0-9]*\).*/\1/p" "${WORK_DIR}/stream_server.log")
    [ -n "${PORT}" ] && break
    sleep 0.1
done
[ -n "${PORT}" ] || fail "stream server did not report its listen address"

echo "$ dbn-go-live -g ${HOST} -p ${PORT} -d GLBX.MDP3 -s mbp-1 -o ${STREAM_OUT} ESH1"
"${DBN_GO_LIVE}" -g "${HOST}" -p "${PORT}" -k "$(printf 'a%.0s' {1..32})" -d GLBX.MDP3 -s mbp-1 -o "${STREAM_OUT}" ESH1 \
    || fail "dbn-go-live against stream server failed"

echo "$ dbn-go-file json ${STREAM_OUT}"
"${DBN_GO_FILE}" json "${STREAM_OUT}" > "${WORK_DIR}/stream.json" || fail "dbn-go-file json failed"

nrecords=$(grep -c '"rtype":1,' "${WORK_DIR}/stream.json" || true)
nmatching=$(grep -c '"rtype":1,.*"instrument_id":5482' "${WORK_DIR}/stream.json" || true)
[ "${nrecords}" -eq 2 ] || fail "stream: expected 2 mbp-1 records, got ${nrecords}"
[ "${nmatching}" -eq 2 ] || fail "stream: expected 2 records with instrument_id 5482, got ${nmatching}"

kill "${SERVER_PID}" 2>/dev/null || true
wait "${SERVER_PID}" 2>/dev/null || true
SERVER_PID=""

# Verify SIGTERM shuts down 'stream' promptly even when stdin is a quiet pipe
FIFO="${WORK_DIR}/quiet.fifo"
mkfifo "${FIFO}"
# Keep write end open in a background sleep so stdin never produces EOF
sleep 30 >"${FIFO}" &
WRITER_PID=$!
"${DBN_GO_LIVE_SERVER}" stream -d GLBX.MDP3 -l "${HOST}:0" <"${FIFO}" >"${WORK_DIR}/quiet.log" 2>&1 &
SERVER_PID=$!
sleep 0.2
kill -TERM "${SERVER_PID}" 2>/dev/null || true
for _ in $(seq 1 30); do
    if ! kill -0 "${SERVER_PID}" 2>/dev/null; then
        break
    fi
    sleep 0.1
done
if kill -0 "${SERVER_PID}" 2>/dev/null; then
    kill -9 "${SERVER_PID}" 2>/dev/null || true
    kill "${WRITER_PID}" 2>/dev/null || true
    fail "stream server hung on SIGTERM with quiet stdin pipe"
fi
wait "${SERVER_PID}" 2>/dev/null || true
SERVER_PID=""
kill "${WRITER_PID}" 2>/dev/null || true
wait "${WRITER_PID}" 2>/dev/null || true

# A client can connect before any stream metadata has arrived: 'stream' listens
# first, and the client's subscription is resolved once the input shows up.
LATE_FIFO="${WORK_DIR}/late.fifo"
LATE_OUT="${WORK_DIR}/late.dbn"
LATE_LOG="${WORK_DIR}/late_server.log"
mkfifo "${LATE_FIFO}"
# Hold the FIFO open for writing, without sending anything yet.
exec 9<>"${LATE_FIFO}"
PORT=""
echo "$ dbn-go-live-server stream -z -d GLBX.MDP3 --wait-for-client --at-end close -l ${HOST}:0 < fifo (no input yet)"
"${DBN_GO_LIVE_SERVER}" stream -z -d GLBX.MDP3 --wait-for-client --at-end close -l "${HOST}:0" \
    <"${LATE_FIFO}" >"${LATE_LOG}" 2>&1 9>&- &
SERVER_PID=$!

for _ in $(seq 1 50); do
    if ! kill -0 "${SERVER_PID}" 2>/dev/null; then
        cat "${LATE_LOG}" >&2 || true
        fail "stream server exited before listening"
    fi
    PORT=$(sed -n "s/.*msg=listening addr=${HOST}:\([0-9][0-9]*\).*/\1/p" "${LATE_LOG}")
    [ -n "${PORT}" ] && break
    sleep 0.1
done
if [ -z "${PORT}" ]; then
    cat "${LATE_LOG}" >&2 || true
    fail "stream server did not listen before its input arrived"
fi

echo "$ dbn-go-live -g ${HOST} -p ${PORT} -d GLBX.MDP3 -s mbp-1 -o ${LATE_OUT} ESH1   (before any input)"
"${DBN_GO_LIVE}" -g "${HOST}" -p "${PORT}" -k "$(printf 'a%.0s' {1..32})" -d GLBX.MDP3 -s mbp-1 -o "${LATE_OUT}" ESH1 9>&- &
CLIENT_PID=$!
# Give the client time to connect, subscribe and start, then send the input.
sleep 0.5
kill -0 "${CLIENT_PID}" 2>/dev/null || { cat "${LATE_LOG}" >&2 || true; fail "client was refused before the input arrived"; }
cat "${DATA_FILE}" >&9
exec 9>&-
wait "${CLIENT_PID}" || { cat "${LATE_LOG}" >&2 || true; fail "dbn-go-live against the late-input stream server failed"; }

"${DBN_GO_FILE}" json "${LATE_OUT}" > "${WORK_DIR}/late.json" || fail "dbn-go-file json failed"
nmatching=$(grep -c '"rtype":1,.*"instrument_id":5482' "${WORK_DIR}/late.json" || true)
[ "${nmatching}" -eq 2 ] || { cat "${LATE_LOG}" >&2 || true; fail "late input: expected 2 records with instrument_id 5482, got ${nmatching}"; }

kill "${SERVER_PID}" 2>/dev/null || true
wait "${SERVER_PID}" 2>/dev/null || true
SERVER_PID=""

echo "OK: replay and stream both delivered 2 mbp-1 records with instrument_id 5482, including to a client that connected before the stream's input"
