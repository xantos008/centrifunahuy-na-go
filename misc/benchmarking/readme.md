Various helpers for benchmarking Centrifugo.

## Redis Cluster sharded Pub/Sub

The [broker benchmark](../../third_party/centrifuge/redis_cluster_pubsub_bench_test.go) uses the isolated library fixture with three Redis 8.10.3 primaries. It compares grouped and per-partition modes with 128 precomputed partitions and one subscribed channel per partition. A single worker cycles through all channels, writing 128-byte payloads and waiting for each matching publication callback before publishing again. Both cases write bounded history. The map case also updates a single key per channel. Each trial warms up with 512 deliveries and reports throughput, p99 delivery latency, allocations and physical sharded Pub/Sub connections from Redis `CLIENT LIST`.

From the repository root, build both benchmark binaries with the same Go toolchain and flags. The `feb7ef6` library already has the per-partition path and precomputed tags. Its configuration lacks the grouping field, so remove those two field assignments from the archived fixture and select the `Partition` runs.

```sh
bench_dir=$(mktemp -d)
mkdir -p "$bench_dir/base" "$bench_dir/out"
git archive feb7ef6 third_party/centrifuge | tar -xf - -C "$bench_dir/base"
fixture=redis_cluster_pubsub_bench_test.go
sed '/GroupShardedPubSubByNode:/d' "third_party/centrifuge/$fixture" \
  > "$bench_dir/base/third_party/centrifuge/$fixture"
GOMAXPROCS=2 GOFLAGS=-p=1 GOOS=linux CGO_ENABLED=0 go \
  -C "$bench_dir/base/third_party/centrifuge" test -tags integration -c -o "$bench_dir/out/baseline.test" .
GOMAXPROCS=2 GOFLAGS=-p=1 GOOS=linux CGO_ENABLED=0 go \
  -C third_party/centrifuge test -tags integration -c -o "$bench_dir/out/current.test" .

export HOSTMOD=$(go env GOMODCACHE)
export LIBRARY_OUT_DIR="$bench_dir/out"
export LIBRARY_VERSION=v0.40.2-0.20261031074606-ae446d43faf0
export LIBRARY_COMMIT=ae446d43faf0e6f34619e42c11935340257669a7
bench_compose() {
  docker compose -p cedrazeka-redis-bench -f test/library/compose.isolated.yml "$@"
}
bench_compose up -d --wait cluster
bench_compose --profile tests run --rm -T -e GOMAXPROCS=2 tests bash -ec '
  baseline() {
    /out/baseline.test -test.run=^$ -test.bench="^BenchmarkRedisClusterPubSub$/^Partition$/^." -test.benchmem -test.benchtime=20000x -test.cpu=2
  }
  current() {
    /out/current.test -test.run=^$ -test.bench="^BenchmarkRedisClusterPubSub$/./." -test.benchmem -test.benchtime=20000x -test.cpu=2
  }
  baseline && current && current && baseline && baseline && current
'
bench_compose --profile tests down -v
```

## PostgreSQL outbox polling

Measure SQL load from two idle mounted servers, each serving one stream and one map shard with a 50 ms polling interval. The test samples the actual batch queries in `pg_stat_statements` for two seconds after a one-second warmup. Build the baseline and phase binaries with the same Go version. The baseline uses direct polling.

```sh
export bench_dir=$(mktemp -d)
mkdir -p "$bench_dir/base"
git archive feb7ef6 | tar -xf - -C "$bench_dir/base"
cp internal/app/postgres_polling_integration_test.go "$bench_dir/base/internal/app/"
GOMAXPROCS=4 GOFLAGS=-p=1 go -C "$bench_dir/base" test -c -tags=integration -o "$bench_dir/base.test" ./internal/app
GOMAXPROCS=4 GOFLAGS=-p=1 go test -c -tags=integration -o "$bench_dir/phase.test" ./internal/app
bash test/integration/run-postgres-topology.sh bash -ec '
  export GOMAXPROCS=4
  for trial in 1 2 3; do
    CEDRAZEKA_TEST_PG_POLL_MODE=direct "$bench_dir/base.test" -test.v -test.run "^TestPostgresTopologyPollBenchmark$" -test.cpu=4 -test.count=1
    for mode in direct redis nats; do
      CEDRAZEKA_TEST_PG_POLL_MODE="$mode" "$bench_dir/phase.test" -test.v -test.run "^TestPostgresTopologyPollBenchmark$" -test.cpu=4 -test.count=1
    done
  done
'
```

The feature database benchmark measures Prometheus gathering cost with zero and two shared PostgreSQL pools. Run `go test ./internal/database -run '^$' -bench '^BenchmarkGatherPostgresPoolMetrics' -benchmem -count=3 -cpu 1`.
