#!/usr/bin/env bash
set -euo pipefail

mode=$1
binary=$2
log=$(mktemp)
project="agentflow-af01b-$$-${log##*.}"
project=${project,,}
compose=(docker compose --env-file /dev/null -f deploy/compose/compose.yml -p "$project")
pid=

cleanup() {
    local result=$?
    if [[ -n "$pid" ]]; then
        kill -KILL "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    if (( result != 0 )); then
        if [[ -n "${AF_POSTGRES_PASSWORD:-}" ]] && grep -Fq -- "$AF_POSTGRES_PASSWORD" "$log"; then
            echo "HTTP smoke: application log suppressed because it contains a credential" >&2
        else
            cat "$log" >&2
        fi
    fi
    # This project and its volume exist only for this invocation.
    if ! timeout 20s "${compose[@]}" down --volumes; then
        echo "Could not clean up disposable PostgreSQL project $project" >&2
        result=1
    fi
    rm -f -- "$log"
    exit "$result"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

export AF_POSTGRES_PASSWORD
AF_POSTGRES_PASSWORD=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
export AF_POSTGRES_PORT=0
export AF_DB_CONNECT_TIMEOUT=2s AF_DB_PING_TIMEOUT=500ms
unset AF_DB_MAX_OPEN_CONNS AF_DB_MAX_IDLE_CONNS AF_DB_CONN_MAX_LIFETIME AF_DB_CONN_MAX_IDLE_TIME

"${compose[@]}" up -d --wait --wait-timeout 45
pg_addr=$("${compose[@]}" port postgres 5432)
if [[ ! "$pg_addr" =~ ^127\.0\.0\.1:[0-9]+$ ]]; then
    echo "PostgreSQL must publish a loopback port" >&2
    exit 1
fi
# Reuse the assigned port when Compose brings PostgreSQL back.
export AF_POSTGRES_PORT="${pg_addr##*:}"
dsn="postgres://agentflow:$AF_POSTGRES_PASSWORD@$pg_addr"
export AF_DATABASE_URL="$dsn/agentflow?sslmode=disable"

psql() {
    "${compose[@]}" exec -T postgres psql -X -v ON_ERROR_STOP=1 -U agentflow -At "$@"
}
printf 'PostgreSQL server: %s\n' "$(psql -d agentflow -c 'SHOW server_version')"

if [[ "$mode" == integration ]]; then
    go test -tags=integration -count=1 -timeout=30s -v ./internal/platform/db

    psql -d agentflow -c 'CREATE DATABASE af01b_migrations_good'
    psql -d agentflow -c 'CREATE DATABASE af01b_migrations_bad'
    psql -d agentflow -c 'CREATE DATABASE af01b_migrations_bad_down'
    good_url="$dsn/af01b_migrations_good?sslmode=disable"
    bad_url="$dsn/af01b_migrations_bad?sslmode=disable"
    bad_down_url="$dsn/af01b_migrations_bad_down?sslmode=disable"
    migrate_good=("$3" -dir tests/integration/testdata/migrations/good)
    migrate_bad=("$3" -dir tests/integration/testdata/migrations/bad)

    test "$(AF_DATABASE_URL="$good_url" "$3" up)" = 'no SQL migrations'
    test "$(AF_DATABASE_URL="$good_url" "$3" version)" = 'no migration version'
    AF_DATABASE_URL="$good_url" "${migrate_good[@]}" up
    test "$(AF_DATABASE_URL="$good_url" "${migrate_good[@]}" up)" = 'no pending migrations'
    test "$(AF_DATABASE_URL="$good_url" "${migrate_good[@]}" version)" = 'migration version 1'
    test "$(psql -d af01b_migrations_good -c 'SELECT version, dirty FROM schema_migrations')" = '1|f'
    test "$(psql -d af01b_migrations_good -c "SELECT to_regclass('af01b_migration_probe')")" = af01b_migration_probe
    AF_DATABASE_URL="$good_url" "${migrate_good[@]}" down
    test "$(AF_DATABASE_URL="$good_url" "${migrate_good[@]}" version)" = 'no migration version'
    test "$(AF_DATABASE_URL="$good_url" "${migrate_good[@]}" down)" = 'no migration to roll back'
    test "$(psql -d af01b_migrations_good -c "SELECT to_regclass('af01b_migration_probe') IS NULL")" = t
    AF_DATABASE_URL="$good_url" "${migrate_good[@]}" up

    expect_dirty() {
        local url=$1 operation=$2 version=$3 code=0 failed
        failed=$(AF_DATABASE_URL="$url" "${migrate_bad[@]}" "$operation" 2>&1) || code=$?
        if [[ "$code" != 1 || "$failed" != *"migration version $version is dirty"* ||
              "$failed" == *"$AF_POSTGRES_PASSWORD"* ]]; then
            echo "Expected $operation to report dirty version $version without credentials" >&2
            exit 1
        fi
    }
    expect_dirty "$bad_url" up 1
    expect_dirty "$bad_url" up 1
    expect_dirty "$bad_url" version 1
    test "$(psql -d af01b_migrations_bad -c 'SELECT version, dirty FROM schema_migrations')" = '1|t'
    AF_DATABASE_URL="$bad_down_url" "${migrate_good[@]}" up
    expect_dirty "$bad_down_url" down -1
    expect_dirty "$bad_down_url" version -1
    test "$(psql -d af01b_migrations_bad_down -c 'SELECT version, dirty FROM schema_migrations')" = '-1|t'
    echo 'Migrations: empty directory, up, repeated up, down, version and dirty failures verified'
fi

start_api() {
    local attempt
    AF_HTTP_ADDR=127.0.0.1:0 "$binary" >"$log" 2>&1 &
    pid=$!
    addr=
    for ((attempt = 0; attempt < 50; attempt++)); do
        addr=$(sed -n 's/.*"msg":"http listening".*"addr":"\(127\.0\.0\.1:[0-9][0-9]*\)".*/\1/p' "$log")
        if [[ -n "$addr" ]]; then
            return
        fi
        if ! kill -0 "$pid" 2>/dev/null; then
            break
        fi
        sleep 0.1
    done
    echo "HTTP smoke: no loopback listener reported" >&2
    exit 1
}

stop_api() {
    local status=0
    kill -TERM "$pid"
    wait "$pid" || status=$?
    pid=
    if (( status != 0 )); then
        echo "HTTP smoke: unexpected exit status $status" >&2
        exit "$status"
    fi
    if grep -Fq -- "$AF_POSTGRES_PASSWORD" "$log"; then
        echo "HTTP smoke: database credential appeared in application logs" >&2
        exit 1
    fi
}

expect_status() {
    local path=$1 want=$2 status=
    for ((attempt = 0; attempt < 20; attempt++)); do
        status=$(curl --silent --noproxy '*' --max-time 2 \
            --output /dev/null --write-out '%{http_code}' "http://$addr/$path") || true
        if [[ "$status" == "$want" ]]; then
            return
        fi
        sleep 0.1
    done
    echo "HTTP smoke: /$path returned $status, expected $want" >&2
    exit 1
}

start_api
expect_status healthz 200
expect_status readyz 200
stop_api
echo 'HTTP smoke: normal SIGTERM exit=0'

start_api
expect_status healthz 200
expect_status readyz 200
"${compose[@]}" stop postgres
expect_status healthz 200
expect_status readyz 503

startup=0
failed=$(AF_HTTP_ADDR=127.0.0.1:0 timeout 5s "$binary" 2>&1) || startup=$?
if [[ "$startup" != 1 || "$failed" == *"http listening"* || "$failed" == *"$AF_POSTGRES_PASSWORD"* ]] ||
   [[ "$failed" != *"connect to PostgreSQL failed"* && "$failed" != *"Ping PostgreSQL"* ]]; then
    echo "HTTP smoke: expected bounded, redacted startup failure with PostgreSQL stopped" >&2
    exit 1
fi

"${compose[@]}" up -d --wait --wait-timeout 45
expect_status readyz 200
if [[ "$mode" == integration ]]; then
    test "$(psql -d af01b_migrations_good -c 'SELECT version, dirty FROM schema_migrations')" = '1|f'
fi
"${compose[@]}" stop postgres
expect_status readyz 503

stop_api
printf 'HTTP smoke: healthz=200, readyz=200 -> 503 -> 200 -> 503, SIGTERM exit=0 during outage (%s)\n' "$addr"
