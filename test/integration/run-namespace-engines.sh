#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."

project="${COMPOSE_PROJECT_NAME:-cedrazeka-namespace-engines-$$}"
compose=(docker compose -p "$project" -f test/integration/compose.namespace-engines.yml)
trap '"${compose[@]}" down -v' EXIT
"${compose[@]}" up -d --wait

export CEDRAZEKA_TEST_REDIS_ADDR
CEDRAZEKA_TEST_REDIS_ADDR=$("${compose[@]}" port redis 6379)
export CEDRAZEKA_TEST_STATE_REDIS_PORT="${CEDRAZEKA_TEST_REDIS_ADDR##*:}"
export CEDRAZEKA_TEST_NATS_URL="nats://$("${compose[@]}" port nats 4222)"
export CENTRIFUGE_POSTGRES_URL="postgres://test:test@$("${compose[@]}" port postgres 5432)/test?sslmode=disable"

go test -race -tags=integration -count=1 -v -run '^Test(NamedEnginesIntegration|NamedStatePresenceIntegration|IntegrationIndependentController)$' ./internal/app
