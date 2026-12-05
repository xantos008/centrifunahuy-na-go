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
