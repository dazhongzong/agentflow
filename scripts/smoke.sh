#!/usr/bin/env bash
set -euo pipefail

binary=$1
log=$(mktemp)
pid=
cleanup() {
    if [[ -n "$pid" ]]; then
        kill -KILL "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    rm -f -- "$log"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

AF_HTTP_ADDR=127.0.0.1:0 "$binary" >"$log" 2>&1 &
pid=$!

addr=
for ((attempt = 0; attempt < 50; attempt++)); do
    addr=$(sed -n 's/.*"msg":"http listening".*"addr":"\(127\.0\.0\.1:[0-9][0-9]*\)".*/\1/p' "$log")
    if [[ -n "$addr" ]]; then
        break
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
        break
    fi
    sleep 0.1
done
if [[ -z "$addr" ]]; then
    cat "$log" >&2
    echo "HTTP smoke: no loopback listener reported" >&2
    exit 1
fi

for path in healthz readyz; do
    status=$(curl --silent --show-error --noproxy '*' --max-time 2 \
        --output /dev/null --write-out '%{http_code}' "http://$addr/$path")
    if [[ "$status" != 200 ]]; then
        echo "HTTP smoke: /$path returned $status" >&2
        exit 1
    fi
done

kill -TERM "$pid"
if wait "$pid"; then
    pid=
else
    status=$?
    pid=
    cat "$log" >&2
    echo "HTTP smoke: unexpected exit status $status" >&2
    exit "$status"
fi
printf 'HTTP smoke: /healthz=200 /readyz=200, SIGTERM exit=0 (%s)\n' "$addr"
