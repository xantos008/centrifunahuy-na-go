#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."

export CEDRAZEKA_REDIS_TOPOLOGY_BIN
CEDRAZEKA_REDIS_TOPOLOGY_BIN=$(mktemp -d)
project="${COMPOSE_PROJECT_NAME:-cedrazeka-redis-topology-$$}"
compose=(docker compose -p "$project" -f test/integration/compose.redis-topology.yml)
cleanup() {
    "${compose[@]}" down -v
    rm -rf "$CEDRAZEKA_REDIS_TOPOLOGY_BIN"
}
trap cleanup EXIT

CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOHOSTARCH) go test -c -tags=integration -o "$CEDRAZEKA_REDIS_TOPOLOGY_BIN/app.test" ./internal/app
"${compose[@]}" run --rm tests
