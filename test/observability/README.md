# Observability fixture

The Prometheus rule tests cover both naming modes, classic and native flush count queries, healthy and missing metrics, enforced and dry-run hits, and deployment scoping. From the repository root, run:

```sh
docker run --rm --entrypoint /bin/promtool -v "$PWD:/repo:ro" \
  prom/prometheus:v3.5.0@sha256:63805ebb8d2b3920190daf1cb14a60871b16fd38bed42b857a3182bc621f4996 \
  test rules /repo/test/observability/alerts.test.yml
```

Generate the mounted Cedrazeka scrape pairs and capture the channel-state queue while it is idle, retrying and drained. The Redis port is assigned dynamically on loopback. Run these commands from the repository root in Bash.

```sh
export OBSERVABILITY_FIXTURES_DIR="$(mktemp -d)"
export CEDRAZEKA_OBSERVABILITY_FIXTURE_DIR="$OBSERVABILITY_FIXTURES_DIR"
test/analytics/run.sh

state_redis=$(docker run --rm -d -p 127.0.0.1::6379 \
  redis:8.10.3-alpine@sha256:7958cfbb9d152f87dadfbc89f1b0b15938f0b81ff8982feb327476f4911935c3)
trap 'docker stop "$state_redis" >/dev/null' EXIT
until docker exec "$state_redis" redis-cli ping | rg -q PONG; do sleep 1; done
state_redis_addr=$(docker port "$state_redis" 6379/tcp)
CEDRAZEKA_TEST_STATE_REDIS_PORT="${state_redis_addr##*:}" \
  go test -tags=integration -count=1 -v ./internal/app -run '^TestChannelStateMetricScrape$'
docker stop "$state_redis" >/dev/null
trap - EXIT

for prefix in cedrazeka centrifugo; do
  rg 'channel_state_events_queue_consuming_lag_milliseconds' \
    "$OBSERVABILITY_FIXTURES_DIR/$prefix.state-idle.prom" > "$OBSERVABILITY_FIXTURES_DIR/$prefix.state.before.prom"
  rg 'channel_state_events_queue_consuming_lag_milliseconds' \
    "$OBSERVABILITY_FIXTURES_DIR/$prefix.state-retry.prom" > "$OBSERVABILITY_FIXTURES_DIR/$prefix.state.after.prom"
done
```

The replay uses these files. The state targets only replay the lag family and the worker targets supply the other families.

| Files per prefix (`cedrazeka`, `centrifugo`) | Contents |
| --- | --- |
| `<prefix>.before.prom`, `<prefix>.after.prom` | Mounted server text scrapes with classic histograms |
| `<prefix>.native.before.pb`, `<prefix>.native.after.pb` | Mounted server delimited protobuf scrapes with native histograms |
| `<prefix>.state.before.prom`, `<prefix>.state.after.prom` | Channel-state partition lag in text format |

Set `OBSERVABILITY_FIXTURES_DIR` to the absolute directory holding those files. Write `before` to its `phase` file, then start the isolated stack.

```sh
printf '%s\n' before > "$OBSERVABILITY_FIXTURES_DIR/phase"
docker compose -p cedrazeka-observability -f test/observability/compose.yml up -d
docker compose -p cedrazeka-observability -f test/observability/compose.yml port grafana 3000
docker compose -p cedrazeka-observability -f test/observability/compose.yml port prometheus 9090
```

After several successful two-second scrape intervals, switch the phase file and capture both sides of the transition. The query verifier expects the first timestamp before the switch and both timestamps in Unix milliseconds.

```sh
grafana_addr=$(docker compose -p cedrazeka-observability -f test/observability/compose.yml port grafana 3000)
prometheus_addr=$(docker compose -p cedrazeka-observability -f test/observability/compose.yml port prometheus 9090)
start_ms=$(($(date +%s) * 1000))
sleep 10
printf '%s\n' after > "$OBSERVABILITY_FIXTURES_DIR/next"
mv "$OBSERVABILITY_FIXTURES_DIR/next" "$OBSERVABILITY_FIXTURES_DIR/phase"
sleep 10
end_ms=$(($(date +%s) * 1000))
python3 test/observability/verify.py "http://$grafana_addr" "http://$prometheus_addr" "$start_ms" "$end_ms"
```

Open `/d/cedrazeka-observability?from=$start_ms&to=$end_ms` on the printed Grafana address, substituting the recorded timestamps. Select each deployment and scrape job. The query verifier checks for data in every chart and a positive sample during the replay. The `missing` deployment simulates a discovered target returning HTTP 404. Its availability should be zero and the other charts should have no samples. The verifier also evaluates the loaded alert expressions against the replayed data. The separate promtool tests exercise the alert hold durations.

```sh
docker compose -p cedrazeka-observability -f test/observability/compose.yml down -v
```
