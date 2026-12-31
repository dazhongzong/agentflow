#!/usr/bin/env bash
set -euo pipefail

# Smoke tests are non-interactive even when make runs in a terminal.
exec </dev/null

mode=$1
binary=$2
log=$(mktemp)
project="agentflow-af01c-$$-${log##*.}"
project=${project,,}
compose=(docker compose --env-file /dev/null -f deploy/compose/compose.yml -p "$project")
pid=
paused=
empty_migrations=

log_contains_credential() {
    { [[ -n "${AF_POSTGRES_PASSWORD:-}" ]] && grep -Fq -- "$AF_POSTGRES_PASSWORD" "$log"; } ||
    { [[ -n "${AF_REDIS_PASSWORD:-}" ]] && grep -Fq -- "$AF_REDIS_PASSWORD" "$log"; }
}

cleanup() {
    local result=$?
    if [[ -n "$pid" ]]; then
        kill -KILL "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    if (( result != 0 )); then
        if log_contains_credential; then
            echo "HTTP smoke: application log suppressed because it contains a credential" >&2
        else
            cat "$log" >&2
        fi
    fi
    if [[ -n "$paused" ]]; then
        timeout 10s "${compose[@]}" unpause "$paused" >/dev/null 2>&1 || true
    fi
    # This project and its volumes exist only for this invocation.
    if ! timeout 20s "${compose[@]}" down --volumes; then
        echo "Could not clean up disposable Compose project $project" >&2
        result=1
    fi
    if [[ -n "$empty_migrations" ]]; then
        rmdir -- "$empty_migrations" || result=1
    fi
    rm -f -- "$log"
    exit "$result"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

export AF_POSTGRES_PASSWORD
AF_POSTGRES_PASSWORD=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
export AF_REDIS_PASSWORD
AF_REDIS_PASSWORD=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
export AF_POSTGRES_PORT=0 AF_REDIS_PORT=0
export AF_DB_CONNECT_TIMEOUT=2s AF_DB_PING_TIMEOUT=500ms
export AF_REDIS_DIAL_TIMEOUT=2s AF_REDIS_READ_TIMEOUT=3s AF_REDIS_WRITE_TIMEOUT=1s
export AF_REDIS_POOL_TIMEOUT=1s AF_REDIS_PING_TIMEOUT=500ms
unset AF_DB_MAX_OPEN_CONNS AF_DB_MAX_IDLE_CONNS AF_DB_CONN_MAX_LIFETIME AF_DB_CONN_MAX_IDLE_TIME
unset AF_REDIS_POOL_SIZE AF_REDIS_MAX_ACTIVE_CONNS AF_REDIS_MAX_IDLE_CONNS

start_dependencies() {
    "${compose[@]}" up -d --wait --wait-timeout 45 "$@"
}

start_dependencies postgres redis
pg_addr=$("${compose[@]}" port postgres 5432)
redis_addr=$("${compose[@]}" port redis 6379)
if [[ ! "$pg_addr" =~ ^127\.0\.0\.1:[0-9]+$ || ! "$redis_addr" =~ ^127\.0\.0\.1:[0-9]+$ ]]; then
    echo "PostgreSQL and Redis must each publish a loopback port" >&2
    exit 1
fi
# Reuse the dynamically assigned ports when Compose brings either service back.
export AF_POSTGRES_PORT="${pg_addr##*:}" AF_REDIS_PORT="${redis_addr##*:}"
export AF_REDIS_ADDR="$redis_addr"
dsn="postgres://agentflow:$AF_POSTGRES_PASSWORD@$pg_addr"
export AF_DATABASE_URL="$dsn/agentflow?sslmode=disable"

psql() {
    "${compose[@]}" exec -T --interactive=false postgres psql \
        -X -v ON_ERROR_STOP=1 -U agentflow -At "$@"
}
printf 'PostgreSQL server: %s\n' "$(psql -d agentflow -c 'SHOW server_version')"

export AF_TEST_BINARY="$(realpath "$binary")"
export AF_TEST_COMPOSE_PROJECT="$project" AF_TEST_COMPOSE_FILE="$(pwd)/deploy/compose/compose.yml"
unset AF_BUSINESS_CONFIG AF_GOVERNANCE AF_TEST_LOAD AF_METRICS_TOKEN AF_MOCK_TENANTS AF_MOCK_ROUTING
unset AF_PLATFORM_ADMIN_ID AF_WEB AF_QWEN_TENANTS AF_QWEN17_TENANTS AF_QWEN4_TENANTS AF_QWEN_DEVICE AF_QWEN_RESIDENT AF_TEST_QWEN
unset AF_TEST_QWEN_PAIR AF_AGENT_BIN
business_test() {
    go test -race -tags=integration -run "^TestBusiness$" -count=1 -timeout=45s -v ./cmd/api
}
if [[ "$mode" == business ]]; then
    "$3" up
    business_test
    exit 0
fi
if [[ "$mode" == agent-demo ]]; then
    "$3" up
    AF_AGENT_BIN="$(realpath bin)" AF_TEST_QWEN_PAIR=1 go test -tags=integration -count=1 -timeout=22m -run "^TestQwenPair$" -v ./internal/governance
    exit 0
fi
if [[ "$mode" == qwen-pair ]]; then
    "$3" up
    go build -o bin/agentflow-mcp ./cmd/mcp
    AF_TEST_MCP="$(realpath bin/agentflow-mcp)" AF_TEST_QWEN_PAIR=1 go test -tags=integration -count=1 -timeout=255s -run "^TestQwenPair$" -v ./internal/governance
    exit 0
fi
if [[ "$mode" == qwen ]]; then
    "$3" up
    AF_TEST_QWEN=1 go test -tags=integration -count=1 -timeout=120s -run "^TestLocalQwen$" -v ./tests/integration
    exit 0
fi
unset AF_QUOTA_GLOBAL_INFLIGHT AF_GATEWAY_MAX_INFLIGHT AF_QUOTA_RPM AF_QUOTA_TPM AF_QUOTA_INFLIGHT AF_MOCK_ENDPOINT_CAPACITY
governance_test() {
    go build -o bin/agentflow-mcp ./cmd/mcp
    AF_TEST_MCP="$(realpath bin/agentflow-mcp)" go test -race -tags=integration -count=1 -timeout=130s -v ./internal/governance
}
if [[ "$mode" == attribution ]]; then
    "$3" up
    AF_TEST_ATTRIBUTION=1 go test -tags=integration -run "^TestLedgerAttribution$" -count=1 -timeout=135s -v ./internal/billing
    exit 0
fi
if [[ "$mode" == isolation ]]; then
    "$3" up
    psql -d agentflow -c 'INSERT INTO route_versions(version,a,b) VALUES(1,2,1)'
    AF_TEST_ISOLATION=1 go test -tags=integration -run '^TestIsolation$' -count=1 -timeout=155s -v ./tests/integration
    exit 0
fi
if [[ "$mode" == governance ]]; then
    "$3" up
    governance_test
    exit 0
fi
if [[ "$mode" == load ]]; then
    "$3" up
    AF_TEST_LOAD=1 go test -tags=integration -count=1 -timeout=120s -v ./tests/integration
    exit 0
fi

if [[ "$mode" == integration ]]; then
    go test -tags=integration -count=1 -timeout=30s -v ./internal/platform/db
    go test -tags=integration -count=1 -timeout=60s -v ./internal/platform/redis
    go test -race -tags=integration -run "^TestQuota" -count=1 -timeout=40s -v ./internal/quota ./internal/httpapi
    "${compose[@]}" stop redis

    "$3" up
    test "$( "$3" version)" = "migration version 9"
    "$3" down
    test "$( "$3" version)" = "migration version 8"
    "$3" down
    test "$( "$3" version)" = "migration version 7"
    test "$(psql -d agentflow -c "SELECT to_regclass('requests_recent') IS NOT NULL")" = t
    "$3" down
    test "$(psql -d agentflow -c "SELECT to_regclass('requests_recent') IS NULL")" = t
    test "$( "$3" version)" = "migration version 6"
    "$3" down
    test "$( "$3" version)" = "migration version 5"
    "$3" down
    test "$( "$3" version)" = "migration version 4"
    "$3" down
    test "$( "$3" version)" = "migration version 3"
    "$3" down
    test "$( "$3" version)" = 'migration version 2'
    "$3" down
    test "$( "$3" version)" = 'migration version 1'
    test "$(psql -d agentflow -c "SELECT bool_and(to_regclass(name) IS NULL)
        FROM unnest(ARRAY['accounts', 'requests', 'reservations', 'usage_records', 'price_versions', 'ledger_entries']) AS name")" = t
    "$3" down
    test "$("$3" version)" = 'no migration version'
    test "$(psql -d agentflow -c "SELECT bool_and(to_regclass(name) IS NULL)
        FROM unnest(ARRAY['tenants', 'users', 'memberships', 'operator_credentials', 'api_keys', 'audit_events']) AS name")" = t
    "$3" up
    test "$("$3" up)" = 'no pending migrations'
    go test -p 1 -tags=integration -count=1 -timeout=45s -v ./internal/auth ./cmd/admin

    psql -d agentflow -c 'CREATE DATABASE af01b_migrations_good'
    psql -d agentflow -c 'CREATE DATABASE af01b_migrations_bad'
    psql -d agentflow -c 'CREATE DATABASE af01b_migrations_bad_down'
    good_url="$dsn/af01b_migrations_good?sslmode=disable"
    bad_url="$dsn/af01b_migrations_bad?sslmode=disable"
    bad_down_url="$dsn/af01b_migrations_bad_down?sslmode=disable"
    migrate_good=("$3" -dir tests/integration/testdata/migrations/good)
    migrate_bad=("$3" -dir tests/integration/testdata/migrations/bad)

    empty_migrations=$(mktemp -d)
    test "$(env -u AF_REDIS_PASSWORD -u AF_REDIS_ADDR AF_DATABASE_URL="$good_url" "$3" -dir "$empty_migrations" up)" = 'no SQL migrations'
    test "$(AF_DATABASE_URL="$good_url" "$3" version)" = 'no migration version'
    env -u AF_REDIS_PASSWORD -u AF_REDIS_ADDR AF_DATABASE_URL="$good_url" "${migrate_good[@]}" up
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
    echo 'Migrations: empty, up, repeated up, down, version and dirty failures verified with Redis offline'
    start_dependencies redis
    go test -race -tags=integration -run "^TestBilling" -count=1 -timeout=45s -v ./internal/billing ./internal/httpapi ./cmd/admin
    governance_test
    business_test
    go test -race -tags=integration -run "^(TestGateway|TestWeb)$" -count=1 -timeout=30s -v ./tests/integration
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
    if log_contains_credential; then
        echo "HTTP smoke: dependency credential appeared in application logs" >&2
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

expect_startup_failure() {
    local reason=$1 startup=0 failed
    failed=$(AF_HTTP_ADDR=127.0.0.1:0 timeout 6s "$binary" 2>&1) || startup=$?
    if [[ "$startup" != 1 || "$failed" == *"http listening"* ||
          "$failed" == *"$AF_POSTGRES_PASSWORD"* || "$failed" == *"$AF_REDIS_PASSWORD"* ||
          "$failed" != *"$reason"* ]]; then
        echo "HTTP smoke: expected bounded, redacted startup failure for $reason" >&2
        exit 1
    fi
}

expect_stalled_probe() {
    local service=$1 result
    paused=$service
    "${compose[@]}" pause "$service"
    expect_status healthz 200
    # Shorter than Redis socket read timeout; proves the request deadline takes effect.
    result=$(curl --silent --show-error --noproxy '*' --max-time 1.5 \
        --output /dev/null --write-out '%{http_code} in %{time_total}s' "http://$addr/readyz")
    if [[ "$result" != 503\ in\ * ]]; then
        echo "HTTP smoke: stalled $service returned $result, expected bounded 503" >&2
        exit 1
    fi
    printf 'HTTP smoke: stalled %s readyz=%s\n' "$service" "$result"
    "${compose[@]}" unpause "$service"
    paused=
    expect_status readyz 200
}

start_api
expect_status healthz 200
expect_status readyz 200
stop_api
echo 'HTTP smoke: normal SIGTERM exit=0'

AF_REDIS_PASSWORD="invalid-$AF_REDIS_PASSWORD" expect_startup_failure 'initialize Redis'
start_api
expect_status readyz 200
expect_stalled_probe postgres
expect_stalled_probe redis

"${compose[@]}" stop postgres
expect_status healthz 200
expect_status readyz 503
expect_startup_failure 'PostgreSQL'
start_dependencies postgres
expect_status readyz 200
if [[ "$mode" == integration ]]; then
    test "$(psql -d af01b_migrations_good -c 'SELECT version, dirty FROM schema_migrations')" = '1|f'
fi
echo 'HTTP smoke: PostgreSQL loss and recovery verified'

"${compose[@]}" stop redis
expect_status healthz 200
expect_status readyz 503
expect_startup_failure 'initialize Redis'
start_dependencies redis
expect_status readyz 200
echo 'HTTP smoke: Redis loss and recovery verified'

"${compose[@]}" stop postgres redis
expect_status healthz 200
expect_status readyz 503
start_dependencies redis
expect_status readyz 503
start_dependencies postgres
expect_status readyz 200
echo 'HTTP smoke: simultaneous outage and recovery verified'

"${compose[@]}" stop redis
expect_status readyz 503
stop_api
echo 'HTTP smoke: SIGTERM exit=0 during dependency outage'
