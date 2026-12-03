#!/usr/bin/env bash
# Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$root"
tls_dir=$(mktemp -d)
export ANALYTICS_TEST_TLS_DIR="$tls_dir"
project="cedrazeka-analytics-$$"
compose=(docker compose --file test/analytics/compose.yml --project-name "$project")

cleanup() {
    local status=$?
    trap - EXIT
    if (( status != 0 )); then
        "${compose[@]}" logs --no-color >&2 || true
    fi
    "${compose[@]}" down --volumes || status=$?
    rm -rf -- "$tls_dir"
    exit "$status"
}
trap cleanup EXIT

cat > "$tls_dir/openssl.cnf" <<'EOF'
[req]
distinguished_name = subject
x509_extensions = extensions
prompt = no
[subject]
CN = localhost
[extensions]
subjectAltName = DNS:localhost, IP:127.0.0.1
basicConstraints = critical, CA:TRUE
EOF
openssl req -x509 -nodes -days 1 -newkey rsa:2048 -config "$tls_dir/openssl.cnf" \
    -keyout "$tls_dir/server.key" -out "$tls_dir/server.crt" >/dev/null 2>&1
# These one-run test credentials must be readable by the ClickHouse image's user.
chmod 755 "$tls_dir"
chmod 644 "$tls_dir/server.key" "$tls_dir/server.crt"

"${compose[@]}" up --wait --wait-timeout 90
first=$("${compose[@]}" port clickhouse1 9000)
second=$("${compose[@]}" port clickhouse2 9000)
secure=$("${compose[@]}" port clickhouse1 9440)
postgres=$("${compose[@]}" port postgres 5432)
"${compose[@]}" exec -T clickhouse1 clickhouse-client --query 'SELECT version()'
"${compose[@]}" exec -T postgres psql --tuples-only -U postgres -d snapshots -c 'SHOW server_version'

export CEDRAZEKA_ANALYTICS_TEST_CLICKHOUSE="tcp://$first,tcp://$second"
export CEDRAZEKA_ANALYTICS_TEST_TLS_DSN="tcp://$secure"
export CEDRAZEKA_ANALYTICS_TEST_TLS_CA="$tls_dir/server.crt"
export CEDRAZEKA_ANALYTICS_TEST_POSTGRES="postgres://postgres:local_test@$postgres/snapshots?sslmode=disable"
export CEDRAZEKA_ANALYTICS_TEST_CLUSTER=analytics_test
export CEDRAZEKA_SNAPSHOT_TEST_POSTGRES="postgres://postgres:local_test@$postgres/snapshots"
export CEDRAZEKA_SNAPSHOT_TEST_CLICKHOUSE_DATABASE=analytics_snapshots
"${compose[@]}" exec -T clickhouse1 clickhouse-client --query \
    'CREATE DATABASE analytics_snapshots ON CLUSTER analytics_test'

# The inherited test provisions and cleans up the snapshot schemas for each topology.
run_snapshots() {
    CEDRAZEKA_SNAPSHOT_TEST_CLICKHOUSE="$1" CEDRAZEKA_SNAPSHOT_TEST_CLICKHOUSE_CLUSTER="$2" \
        go test -tags=integration -count=1 -v ./internal/adminsnapshot -run '^TestSnapshotStorageIntegration$'
}
run_snapshots "tcp://$first" ""
run_snapshots "$CEDRAZEKA_ANALYTICS_TEST_CLICKHOUSE" "$CEDRAZEKA_ANALYTICS_TEST_CLUSTER"

# Re-provision the same snapshot metadata schema for the coexistence scenario.
"${compose[@]}" exec -T postgres psql --set ON_ERROR_STOP=1 -U postgres -d snapshots \
    -c 'CREATE ROLE cedrazeka_snapshot_service NOLOGIN'
"${compose[@]}" exec -T postgres psql --set ON_ERROR_STOP=1 -U postgres -d snapshots \
    < internal/adminsnapshot/storage_postgres_schema.sql
go test -tags=integration -count=1 -v ./internal/analytics
go test -tags=integration -count=1 -v ./internal/app -run '^(TestAnalyticsApp(Startup|Delivery|OutageRecovery|ShutdownDeadline|Dashboard)|TestObservabilityExitMetricFixtures)$'
if [[ ${CEDRAZEKA_OBSERVABILITY_MEASURE_TRAFFIC:-} == 1 ]]; then
    go test -tags=integration -count=3 -v ./internal/app -run '^TestObservabilityExitTraffic$'
fi
