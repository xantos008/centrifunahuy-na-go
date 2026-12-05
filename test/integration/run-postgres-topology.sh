#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."

export CEDRAZEKA_TEST_PG_PROJECT="${COMPOSE_PROJECT_NAME:-cedrazeka-postgres-topology-$$}"
export CEDRAZEKA_TEST_PG_COMPOSE="$PWD/test/integration/compose.postgres-topology.yml"
compose=(docker compose -p "$CEDRAZEKA_TEST_PG_PROJECT" -f "$CEDRAZEKA_TEST_PG_COMPOSE")
cleanup() {
    exit_code=$?
    if [ "$exit_code" -ne 0 ]; then
        "${compose[@]}" logs --no-color --tail=80
    fi
    "${compose[@]}" down -v
}
trap cleanup EXIT
"${compose[@]}" up -d --wait

export CENTRIFUGE_POSTGRES_URL="postgres://test:test@$("${compose[@]}" port primary 5432)/test?sslmode=disable&connect_timeout=2"
export CEDRAZEKA_TEST_PG_STANDBY="postgres://test:test@$("${compose[@]}" port standby 5432)/test?sslmode=disable&connect_timeout=2"
export CEDRAZEKA_TEST_PG_REDIS_ADDR
CEDRAZEKA_TEST_PG_REDIS_ADDR=$("${compose[@]}" port redis 6379)
export CEDRAZEKA_TEST_PG_NATS_URL="nats://$("${compose[@]}" port nats 4222)"

if [ "$#" -gt 0 ]; then
    "$@"
else
    go test -p=1 -race -tags=integration -count=1 -v -run '^TestPostgresTopology' ./internal/app ./internal/controllers
fi
