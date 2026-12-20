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

## Fixed-rate Redis broadcast

The [runner](redis-broadcast/run.py) starts a fresh standalone Redis and a fresh server on two loopback ports for each trial. The [driver](redis-broadcast/main.go) schedules HTTP broadcasts independently of outstanding replies, with up to 32 simultaneous requests. Each broadcast carries one JSON value into the same 1,000 channels. There are no subscribers. Two warm-up seconds precede the six timed seconds and drain. Every channel acknowledgement is checked. The history workload additionally requires a stream position in each acknowledgement and checks Redis's history-write count.

Use Go 1.27.4, Python 3.11 or later, and Redis 8.4.0 with `redis-server` and `redis-cli` on PATH. Build each server with the same Go version, target and compiler flags. The historical Cedrazeka builds use `git archive` of `feb7ef6979361875caaa40745609da7d3819eb0f` and `e3a0a36e010df13d422d4c50cd4262e93c577bb3`. The Centrifugo OSS build uses the [official v6.10.3 source revision](https://github.com/centrifugal/centrifugo/tree/4b6d86e23452a6fa1bd424ffe4526862efae85b8). Extract each source tree to its own directory. From each server source root, run `CGO_ENABLED=0 go build -o /path/to/binaries/<revision> .`.

From the repository root, build the local driver and run the four-way controls. Supply the executable and source revision label for the build being evaluated.

```sh
export bench_dir=$(mktemp -d)
export bins=/path/to/binaries
export current_revision=YOUR_REVISION
CGO_ENABLED=0 go build -tags benchmark -o "$bench_dir/driver" ./misc/benchmarking/redis-broadcast

run_redis_broadcast() {
  workload=$1
  blocks=$2
  shift 2
  python3 misc/benchmarking/redis-broadcast/run.py \
    --driver "$bench_dir/driver" --out "$bench_dir/$workload" \
    --workload "$workload" --blocks "$blocks" "$@"
}

run_redis_broadcast 256-no-history 8 \
  "feb7ef6=$bins/feb7ef6" "e3a0a36=$bins/e3a0a36" \
  "$current_revision=$bins/current" "oss-v6.10.3=$bins/oss-v6.10.3"
run_redis_broadcast 256-history 4 \
  "feb7ef6=$bins/feb7ef6" "e3a0a36=$bins/e3a0a36" \
  "$current_revision=$bins/current" "oss-v6.10.3=$bins/oss-v6.10.3"
run_redis_broadcast 4096-no-history 4 "e3a0a36=$bins/e3a0a36" "$current_revision=$bins/current"
run_redis_broadcast 16384-no-history 4 "e3a0a36=$bins/e3a0a36" "$current_revision=$bins/current"
```

The runner balances each executable's position and previous executable across blocks. For the 256-byte tests it offers 100 broadcasts/s with history disabled and 30 broadcasts/s with history enabled. History retains 20 items per channel for 60 seconds. The 4 KiB and 16 KiB tests offer 50 and 30 broadcasts/s, respectively. Payload lengths include the JSON string delimiters.

The CSV includes SHA-256 digests of the driver and executables, start and stop times, acknowledged publication rates, time-to-HTTP-reply percentiles, and percentiles measured from the scheduled send time. Server and Redis CPU are process CPU seconds per wall second based on `ps`. Go allocation counters are sampled through the server's Prometheus endpoint after warm-up and after drain. Heap and resident size are end-of-run samples. Allocation figures include all measured server work, including measurement overhead, and exclude driver and Redis allocations. These workloads measure API acknowledgements and Redis work on a shared host. The 2026-12-05 series used native arm64 servers and driver on macOS, with Redis 8.4.0 running as an x86-64 process under Rosetta. The CSV's OS string reflects the Python runner's architecture. [Timed Redis runs](results/publishing-follow-up-redis.csv) · [128 KiB trial](results/publishing-follow-up-128kib.csv) · [Command limits trial](results/publishing-follow-up-command-cap.csv)

On the Apple M3 Pro, the installed Redis 8.4.0 executable was x86_64. The native control built Redis 8.4.0 at `60ba86f3c8b4e1ec96451171753a0a38e5c45a0c` from source. Check the architecture of both Redis and the server executable with `file`. To reproduce the native comparison after building the driver and candidate above, use a checkout of that Redis revision:

```sh
arch -arm64 /usr/bin/make -C "$redis_src/src" -j2 MALLOC=libc BUILD_TLS=no redis-server redis-cli
export PATH="$redis_src/src:$PATH"
for workload in 256-no-history 256-history; do
  python3 misc/benchmarking/redis-broadcast/run.py \
    --driver "$bench_dir/driver" --out "$bench_dir/native-$workload" \
    --workload "$workload" --blocks 6 \
    "candidate=$bins/current" "oss-v6.10.3=$bins/oss-v6.10.3"
done
```

[Native Redis control results](results/publishing-follow-up-redis-arm64.csv)

The stream-history follow-up uses the same native Redis, driver and workload definitions. Build `feb7ef6` (Phase 6), `f93ea9a` (immediately before grouped history), the candidate, and Centrifugo OSS v6.10.3. With the native Redis directory first on `PATH`, run each workload in four balanced blocks:

```sh
for workload in 256-history 256-no-history; do
  run_redis_broadcast "$workload" 4 \
    "f93ea9a=$bins/f93ea9a" "$current_revision=$bins/current" \
    "oss-v6.10.3=$bins/oss-v6.10.3" "feb7ef6=$bins/feb7ef6"
done
```

The driver checks the position returned for every history destination. The runner checks Redis `XADD` counts including warm-up. Compare builds within each block before taking median ratios. The published PRO ratios use the vendor's own OSS control. [Per-run measurements](results/publishing-history-follow-up-redis-arm64.csv) · [Workload and interpretation](../../docs/plan/phase-7.md#standalone-redis-stream-history-broadcast)

## Single-publish WebSocket control

Run the [phase-wide traffic fixture](../../internal/app/observability_traffic_integration_test.go) in each source tree with `operationsPerWorker` raised to 65,536. Four workers each publish to their own room and wait for both the acknowledgement and subscriber delivery before sending again. Build with `go test -c -tags=integration -o /path/to/variant.test ./internal/app`. The two variants use `e3a0a36` and the candidate. Start the same disposable local ClickHouse instance for both variants.

For a run, change to the matching source tree's `internal/app` and set `CEDRAZEKA_ANALYTICS_TEST_CLICKHOUSE` to the loopback DSN. Execute the binary with `CEDRAZEKA_OBSERVABILITY_MEASURE_TRAFFIC=1 GOMAXPROCS=4` and `-test.v -test.count=1 -test.run '^TestObservabilityExitTraffic$/^disabled$'`. Require 262,144 timed publications in the throughput line and total accounting of 264,192 publications with zero drops. Discard two complete warm-up blocks, then run 12 measured blocks, alternating which variant runs first in each block. Runtime allocation counts include the driver and server in the test process. [Individual measurements](results/publishing-follow-up-ws.csv)

## Redis broadcast encoding comparison

Use the native arm64 Redis build and the `run_redis_broadcast` helper above. Build the baseline at `81f873b`, the candidate at the revision containing these results, the pinned OSS v6.10.3 and Phase 6 at `feb7ef6`, all with `CGO_ENABLED=0 go build -buildvcs=false`. The two larger-payload controls compare the baseline and candidate at 50,000 publications/s (4 KiB) and 30,000/s (16 KiB).

```sh
for workload in 256-history 256-no-history; do
  run_redis_broadcast "$workload" 8 \
    "81f873b=$bins/81f873b" "candidate=$bins/current" \
    "oss-v6.10.3=$bins/oss-v6.10.3" "feb7ef6=$bins/feb7ef6"
done
for workload in 4096-no-history 16384-no-history; do
  run_redis_broadcast "$workload" 4 "81f873b=$bins/81f873b" "candidate=$bins/current"
done
```

[Measured CPU, allocations and latency](../../docs/plan/phase-7.md#redis-broadcast-encoding-and-api-replies)

## Redis history broadcast timing

The [optional timing patch](redis-broadcast/history-timing.patch) measures each Rueidis `Do().ToArray()` separately and returns the spans with the HTTP reply. The patch also extends the existing runner and driver to collect per-request timings and pre/post Redis command counters for both arms. The normal arm uses the original server and the same extended driver. Use the version of the patch archived at `f78139b` in a disposable source tree at `ac97d00` or its merge `62c83fe` for the post-PR #20 baseline. Use `c41bb7d` or its merge `243b76e` to reproduce the earlier measurement.

With native Redis 8.4.0 first on `PATH` and Go 1.27.4, run these commands from the repository root.

```sh
timing_tools="$PWD/misc/benchmarking/redis-broadcast"
timing_dir=$(mktemp -d)
timing_base=ac97d00
mkdir "$timing_dir/source"
git archive "$timing_base" | tar -xf - -C "$timing_dir/source"
(
  cd "$timing_dir/source"
  export CGO_ENABLED=0
  go build -buildvcs=false -o "$timing_dir/normal" .
  git -C "$timing_tools" show f78139b:misc/benchmarking/redis-broadcast/history-timing.patch | git apply --unidiff-zero -
  go build -buildvcs=false -o "$timing_dir/spans" .
  go build -buildvcs=false -o "$timing_dir/driver" misc/benchmarking/redis-broadcast/main.go
  python3 misc/benchmarking/redis-broadcast/run.py \
    --out "$timing_dir/trials" --driver "$timing_dir/driver" \
    --workload 256-history --blocks 4 --warm 2 --seconds 6 \
    "normal=$timing_dir/normal" "spans=$timing_dir/spans"
)
python3 "$timing_tools/history-timing.py" "$timing_dir/trials" > "$timing_dir/history-timing.csv"
```

The driver measures HTTP from immediately before sending through reading and closing the response body. The eight Redis spans begin after building each EVAL command and end when Rueidis returns the decoded outer array. The seven gaps include processing the previous reply and preparing the next command. The first and last handler spans cover entry to the first call and the last call through response encoding. The remaining HTTP time includes transport, middleware, writing the encoded body, and sending the timing header. The instrumented round-trip sum and gaps are calculated for each broadcast before computing their trial statistics.

The 256-byte history workload offers 30,000 destinations per second with zero subscribers. In each measurement, all eight timed trials verified 180 successful broadcasts and 180,000 destinations with no drops or errors, including the validation of each stream position. The command counter deltas exclude the 60 warm-up broadcasts. Each trial recorded exactly 1,440 EVAL calls, 180,000 XADD calls, and zero failed or rejected EVAL calls or EVALSHA calls. Each instrumented broadcast made seven calls covering 128 destinations and one covering 104.

The CSV keeps per-trial wall-time sums in nanoseconds and Redis's aggregate EVAL execution time in microseconds. The EVAL total already includes nested commands. Comparing the EVAL mean with the mean summed Rueidis spans leaves time for queueing, RESP serialization and decoding, loopback transport, and Redis work outside the command timer. The `normal` rows have empty group timing fields.

At `243b76e`, summed round trips averaged 8.421 ms of the 9.569 ms mean HTTP latency. This includes 6.611 ms of EVAL execution and 1.810 ms outside the Redis command timer. The seven gaps averaged 0.357 ms per request. Pooled HTTP p50 was 9.309 ms with timing enabled and 9.274 ms in the normal arm. The paired p50 changes ranged from −2.05% to +1.89%. [Per-trial measurements](results/publishing-history-timing-redis-arm64.csv)

At `ac97d00`, summed round trips averaged 7.940 ms of the 9.014 ms mean HTTP latency, with 6.247 ms of EVAL execution and 1.693 ms outside the Redis command timer. The seven gaps averaged 0.297 ms per request. The handler averaged 0.237 ms before the first call and 0.208 ms from the last reply through response encoding. The remaining HTTP time averaged 0.332 ms. Pooled HTTP p50 was 8.850 ms with timing enabled and 8.807 ms in the normal arm, an increase of 0.48%. The paired p50 increases ranged from 0.07% to 1.53%. [Per-trial measurements](results/publishing-history-timing-post20-redis-arm64.csv)

## Grouped epoch research build

The [optional grouped-epoch patch](redis-broadcast/group-history-epochs.patch) packs the epoch candidates for each grouped Redis call. Build the research binary on a disposable archive of `62c83fe`.

```sh
history_tools="$PWD/misc/benchmarking/redis-broadcast"
history_dir=$(mktemp -d)
mkdir "$history_dir/source"
git archive 62c83fe | tar -xf - -C "$history_dir/source"
(
  cd "$history_dir/source"
  export CGO_ENABLED=0
  go build -buildvcs=false -o "$history_dir/main" .
  git apply --unidiff-zero "$history_tools/group-history-epochs.patch"
  go build -buildvcs=false -o "$history_dir/group" .
)
```

## Concurrent Redis PING during history broadcasts

Use the two research binaries built above, native Redis 8.4.0 on `PATH`, and Go 1.27.4. The probe patch adds the same independent PING workload used during the four-arm experiments. This historical recipe uses the patch version that matches its driver. Apply it in a separate archive to build the driver.

```sh
probe_dir=$(mktemp -d)
mkdir "$probe_dir/base"
git archive 62c83fe | tar -xf - -C "$probe_dir/base"
git show 4e541ea:misc/benchmarking/redis-broadcast/contention-probe.patch > "$probe_dir/probe.patch"
(
  cd "$probe_dir/base"
  git apply --unidiff-zero "$probe_dir/probe.patch"
  CGO_ENABLED=0 go build -buildvcs=false -o "$probe_dir/driver" misc/benchmarking/redis-broadcast/main.go
  python3 misc/benchmarking/redis-broadcast/run.py \
    --out "$probe_dir/trials" --driver "$probe_dir/driver" \
    --workload 256-history --blocks 8 --warm 2 --seconds 6 \
    "main=$history_dir/main" "group=$history_dir/group"
)
```

The probe uses a separate persistent Redis connection at 200 PINGs/s. It records each scheduled slot in the driver's six-second measurement window, including missed sends and errors. The RTT percentile measures send to reply. The scheduled percentile also includes delay before sending. The throughput and acknowledgement counts include draining broadcasts issued during the window. [Per-trial results and interpretation](../../docs/plan/phase-7.md#timing-standalone-redis-history-broadcasts)

## Redis history controls

`256-history-singleton` sends 800 HTTP broadcasts/s to the same history-enabled channel and exercises the single-channel Redis script. `256-history-fresh` sends five HTTP broadcasts/s, each to 1,000 previously unused channels. Both use a 256-byte JSON payload and the fixed-rate runner's history configuration. The fresh-channel driver checks that every acknowledgement returns offset 1 and a nonempty epoch, including warm-up. The runner checks for one XADD per successful destination across the full trial and records EVAL, EVALSHA and HSET counts with warm-up included.

With the native Redis binaries on `PATH` and the fixed-rate driver built above, run four alternating pairs to compare the grouped research build with main on fresh channels.

```sh
run_redis_broadcast 256-history-fresh 4 "main=$history_dir/main" "group=$history_dir/group"
```

Each six-second fresh-channel trial verified 30,000 timed acknowledgements and counted 40,000 XADD and HSET calls with warm-up. The median paired HTTP p50 decreased by 2.18%. HTTP p99 increased in all four pairs, with a median increase of 31.14%. Each trial's p99 is its slowest timed request because the trial contains 30 timed broadcasts. [Grouped research fresh-channel measurements](results/publishing-history-lua-group-fresh-redis-arm64.csv)

For the longer fresh-channel confirmation, use a separate output directory and 30 timed seconds.

```sh
python3 misc/benchmarking/redis-broadcast/run.py \
  --driver "$bench_dir/driver" --out "$bench_dir/256-history-fresh-confirm" \
  --workload 256-history-fresh --blocks 4 --warm 2 --seconds 30 \
  "main=$history_dir/main" "group=$history_dir/group"
```

All eight 30-second trials verified 150,000 timed acknowledgements, with 149,000 completed within the window. The median paired HTTP p50 changed by +0.52%. HTTP p99 decreased in three of four pairs, with a median change of −9.92% and a range from −21.82% to +3.74%. The median trial p99 was 28.398 ms on main and 25.476 ms on the research build. [Longer fresh-channel measurements](results/publishing-history-lua-group-fresh-confirm-redis-arm64.csv)

The discarded prototype also modified the history function shared with the single-channel script. The exploratory comparison used four alternating pairs for each workload. Both the singleton and fresh-channel workloads completed without drops or errors. [Prototype control measurements](results/publishing-history-lua-controls-redis-arm64.csv)

The longer prototype singleton comparison targeted eight alternating pairs and 12 timed seconds per trial.

```sh
python3 misc/benchmarking/redis-broadcast/run.py \
  --driver "$bench_dir/driver" --out "$bench_dir/256-history-singleton-confirm" \
  --workload 256-history-singleton --blocks 8 --warm 2 --seconds 12 \
  "main=$history_dir/main" "prototype=$bins/prototype"
```

Attempt 1 stopped with 30 warm-up drops on main. Attempt 2 stopped with 18 timed drops on the prototype. One pair passed validation in attempt 1 and two passed in attempt 2. Prototype HTTP p99 changed by +5.58%, +37.64% and −38.45% in those three pairs. The CSV retains all ten trials across both attempts and marks which trials and pairs passed validation. [Both longer prototype singleton attempts](results/publishing-history-lua-singleton-confirm-redis-arm64.csv)

## Redis EVAL time before and after the Lua changes

Use the research binaries built above for four alternating pairs at 30,000 destinations per second with native Redis 8.4.0 and Go 1.27.4. The timing driver snapshots Redis command counters after the two-second warm-up and after each six-second window and drain.

```sh
timing_dir=$(mktemp -d)
mkdir "$timing_dir/base"
git archive 62c83fe | tar -xf - -C "$timing_dir/base"
(
  cd "$timing_dir/base"
  git -C "$history_tools" show f78139b:misc/benchmarking/redis-broadcast/history-timing.patch | git apply --unidiff-zero -
  CGO_ENABLED=0 go build -buildvcs=false -o "$timing_dir/driver" misc/benchmarking/redis-broadcast/main.go
  python3 misc/benchmarking/redis-broadcast/run.py \
    --out "$timing_dir/trials" --driver "$timing_dir/driver" \
    --workload 256-history --blocks 4 --warm 2 --seconds 6 \
    "before-uninstrumented=$history_dir/main" "after-group-uninstrumented=$history_dir/group"
)
python3 "$history_tools/history-timing.py" "$timing_dir/trials" \
  --uninstrumented after-group-uninstrumented > "$timing_dir/history-lua-group-eval.csv"
```

Each grouped research trial verified 180 successful broadcasts, 180,000 destinations, 1,440 EVAL calls and 180,000 XADD calls. Redis's aggregate EVAL time per successful request averaged 6,342 µs on main and 6,300 µs with the grouped change. The median paired EVAL time decreased by 0.34%, Redis CPU by 1.58% and HTTP p50 by 1.58%. HTTP p99 increased in all four pairs, with a median increase of 84.62%. [Grouped research EVAL measurements](results/publishing-history-lua-group-eval-redis-arm64.csv)

In the earlier prototype comparison, Redis's aggregate EVAL time per successful request averaged 6,344 µs on main and 5,980 µs on the prototype. The median of the four paired ratios showed decreases of 6.24% for EVAL time, 6.40% for Redis CPU, 4.97% for combined server and Redis CPU, and 4.59% for HTTP p50. [Prototype EVAL measurements](results/publishing-history-lua-eval-redis-arm64.csv)

## Per-broadcast Redis history argument storage

Use the fixed-rate driver and native Redis from the [broadcast benchmark](#fixed-rate-redis-broadcast). Build `$bins/main` from the `c346620` archive and `$bins/reuse` from the candidate checkout with `CGO_ENABLED=0 go build -buildvcs=false -p=2`. For the OSS control, use the pinned v6.10.3 build. Each row in the [observations](results/publishing-history-argument-reuse-redis-arm64.csv) names the series and records the server and driver hashes. The exploratory warm-history and plain series used four pairs with 12-second windows.

```sh
run_history_args() {
  series=$1
  workload=$2
  pairs=$3
  seconds=$4
  shift 4
  python3 misc/benchmarking/redis-broadcast/run.py \
    --driver "$bench_dir/driver" --out "$bench_dir/args-$series" \
    --workload "$workload" --blocks "$pairs" --warm 2 --seconds "$seconds" "$@"
}
run_history_args warm 256-history 6 15 "main=$bins/main" "reuse=$bins/reuse"
run_history_args fresh 256-history-fresh 4 12 "main=$bins/main" "reuse=$bins/reuse"
run_history_args oss 256-history 4 15 "oss-v6.10.3=$bins/oss" "reuse=$bins/reuse"
run_history_args plain 256-no-history 4 6 "main=$bins/main" "reuse=$bins/reuse"
run_history_args fresh-long 256-history-fresh 4 30 "main=$bins/main" "reuse=$bins/reuse"
```

### Matching fresh-channel HTTP RTTs to Redis EVAL timings

For the optional diagnostic, use the same uninstrumented server binaries and apply the [timing patch](redis-broadcast/fresh-history-timing.patch) to a disposable copy of the benchmark driver and runner. It records HTTP RTT by request number and reads the standalone Redis slow log after all requests have drained. Each entry is matched using the request and first channel number in its first declared stream key. The collector requires exactly seven groups of 128 destinations and one of 104 per measured request. It also checks the HTTP sample set and the sum of Redis execution times for each request.

```sh
tail_tools="$PWD/misc/benchmarking/redis-broadcast"
tail_dir=$(mktemp -d)
mkdir "$tail_dir/src"
git archive c346620 | tar -xf - -C "$tail_dir/src"
(
  cd "$tail_dir/src"
  git apply --unidiff-zero "$tail_tools/fresh-history-timing.patch"
  CGO_ENABLED=0 go build -buildvcs=false -o "$tail_dir/driver" misc/benchmarking/redis-broadcast/main.go
  python3 misc/benchmarking/redis-broadcast/run.py \
    --driver "$tail_dir/driver" --out "$tail_dir/results" \
    --workload 256-history-fresh --blocks 4 --warm 2 --seconds 30 \
    "main=$bins/main" "reuse=$bins/reuse"
)
```

The slow log threshold is 100 microseconds. The runner rejects a request if it cannot recover every group. The per-trial `.requests.csv` contains HTTP RTT and the sum and maximum EVAL durations. The companion `.groups.csv` contains each group's first channel index, destination count, Lua argument count, wire format and EVAL duration in microseconds. To inspect p99, sort each trial's 150 requests by HTTP RTT, take the 149th and read its eight rows from the group file. Subtracting those eight durations from HTTP RTT leaves all remaining costs, including client and server work, scheduling, Redis queueing and transport.

Redis 8.4.0 replaces the last slot of a truncated slow-log command with `... (N more arguments)`. The original command length is the number of retained slots minus one plus N. After subtracting the three command fields and the declared key count, a group of D destinations has either 9 + 2D shared arguments or 11D expanded arguments. The collector rejects unknown counts. Both formats use the same Lua script. [Redis slow-log implementation](https://github.com/redis/redis/blob/60ba86f3c8b4e1ec96451171753a0a38e5c45a0c/src/slowlog.c) · [Lua format selection](../../third_party/centrifuge/internal/redis_lua/broker_history_broadcast.lua)

To print the eight EVALs for each trial's p99 request in channel order, run:

```sh
for requests in "$tail_dir"/results/*.requests.csv; do
  id=$(tail -n +2 "$requests" | sort -t, -k2,2n | sed -n '149p' | cut -d, -f1)
  groups="${requests%.requests.csv}.groups.csv"
  echo "$groups"
  awk -F, -v id="$id" 'NR == 1 || $1 == id' "$groups"
done
```

### Controlled replay of Redis history argument formats

From the repository root, put the native Redis 8.4.0 `src` directory first on `PATH` as in the [broadcast benchmark](#fixed-rate-redis-broadcast). Use a new output file. The tagged Go test starts a private Redis on a Unix socket for each of eight blocks.

```sh
replay_dir=$(mktemp -d)
go -C third_party/centrifuge test -c -tags redis_history_replay -o "$replay_dir/replay.test" .
CEDRAZEKA_REPLAY_CSV="$replay_dir/replay.csv" GOMAXPROCS=2 \
  "$replay_dir/replay.test" -test.run '^TestRedisHistoryArgumentReplay$' -test.v
```

Each block warms both formats for ten pairs, then records 150 pairs. Each pair replays both encodings of the same homogeneous group of 128 destinations. Their order alternates in adjacent pairs, and the first pair starts in the opposite order in adjacent blocks. Both commands use the broker's Lua source, 256-byte JSON data, the same encoded publication timestamp and the same per-channel epoch candidates. Each EVAL starts after a synchronous flush of the private database and a check for zero keys. The script cache stays warm.

`command_bytes` includes the complete RESP command. `eval_us` is the increase in Redis's `cmdstat_eval.usec` over exactly one EVAL. `client_rtt_ns` times the Go Redis client's synchronous `Do` on a prebuilt command. Command construction, database reset, counter reads and history checks are outside that interval. After every EVAL the fixture checks every returned offset and epoch, the single stream entry's ID and encoded publication bytes, and the stored offset and epoch. The CSV contains each measured command. For each block and format, sort the 150 values of each metric and take ranks 75 and 149 for p50 and p99. Compute expanded/shared ratios within each block before taking their median. [Replay fixture](../../third_party/centrifuge/broker_redis_history_replay_test.go)

## HTTP broadcast JSON and destination storage

Build the four server variants with the same Go version and `CGO_ENABLED=0 go build -buildvcs=false`. Start from `4e541ea`. The JSON-only variant changes `internal/apiproto` and its generator, the scratch-only variant changes `internal/api`, and the combined variant includes both. Use Centrifugo OSS v6.10.3 built with the same toolchain as a separate reference. The screen used the stock driver (`--blocks 4 --warm 2 --seconds 8`, arguments in the order main, JSON, scratch, combined).

For the confirmation, apply the current PING probe to a temporary copy of the baseline driver. Run the following in the repository root with native Redis 8.4.0 on `PATH` and absolute paths to the four binaries in the named shell variables.

```sh
probe_dir=$(mktemp -d)
tools_dir=misc/benchmarking/redis-broadcast
git archive 4e541ea "$tools_dir" | tar -xf - -C "$probe_dir"
git -C "$probe_dir" apply --unidiff-zero "$PWD/$tools_dir/contention-probe.patch"
CGO_ENABLED=0 go build -buildvcs=false -o "$probe_dir/driver" "$probe_dir/$tools_dir/main.go"
for workload in 256-no-history 256-history; do
  python3 "$probe_dir/$tools_dir/run.py" --workload "$workload" \
    --driver "$probe_dir/driver" --out "$probe_dir/$workload" --blocks 4 --warm 2 --seconds 12 \
    "main=$baseline" "json=$json_only" "both=$combined" "oss=$centrifugo_oss"
done
```

The first-write check used the stock driver with `--workload 256-history-fresh --blocks 4 --warm 2 --seconds 30` and the main and combined binaries in that order. Every timed HTTP response must carry offset 1 and a nonempty epoch for every destination. [All 56 windows](results/publishing-broadcast-api-combined-redis-arm64.csv)

## Redis history connection scheduling

Use `f78139b`, Go 1.27.4, native Redis 8.4.0, and a scratch checkout. Use the same `CGO_ENABLED=0 go build -buildvcs=false` flags for all four server binaries. Save the unmodified binary as `base`. Apply the [connection experiment](redis-broadcast/history-connection.patch) with `git apply --unidiff-zero` as follows.

| Binary | Files included from the patch |
|---|---|
| auto | `--include=third_party/centrifuge/redis_shard.go` |
| dedicated | `--include=third_party/centrifuge/broker_redis_history_broadcast.go` |
| both | Both files |

Build the timing server and driver in another copy of `f78139b` using the current [timing patch](redis-broadcast/history-timing.patch). Run the patched driver and runner with `--workload 256-history --blocks 4 --warm 2 --seconds 6` and binaries `normal`, `spans` in that order. Run the existing `history-timing.py` on the resulting directory. For the connection comparison, use the [200 PING/s probe](redis-broadcast/contention-probe.patch) on a clean driver and runner with `--workload 256-history --blocks 4 --warm 2 --seconds 8` and binaries `base`, `auto`, `dedicated`, `both` in that order. Keep all server and Redis benchmark processes on loopback. The 16-second confirmation used four balanced blocks with arms `base`, `both`, `dedicated`, and Centrifugo OSS v6.10.3, in that order. Neighboring workload controls used four alternating pairs of `base` and `both` with 16-second windows. For the single-channel control, retain the incomplete baseline window at the default 800 requests/s and repeat at 400 requests/s by changing only the rate of `256-history-singleton` in the disposable runner. [Per-window comparisons](results/publishing-history-connection-comparison-redis-arm64.csv)

## First writes on a populated Redis database

Build-tagged tests start a separate Redis server with a private Unix socket for each database-size condition. From the repository root, put native Redis 8.4.0 on `PATH` and use a new CSV path.

```sh
replay_dir=$(mktemp -d)
CEDRAZEKA_REPLAY_DBSIZE_CSV="$replay_dir/dbsize.csv" go -C third_party/centrifuge test \
  -tags=redis_history_replay -count=1 -timeout=8m -run '^TestRedisHistoryReplayDBSize$' .
```

Each of the six blocks uses a different permutation of 0, 50,000 and 150,000 background channels. Seeding writes a one-entry stream and an offset/epoch hash per background channel, both with a one-hour TTL. The same 128 target channels receive one shared-argument EVAL after each reset. Only target keys are deleted between samples. The test verifies DBSIZE before and after each EVAL, every reply, each stream entry and every stored position. It discards ten warm-ups per process and retains 500 samples. Add `-short` to reproduce the 100-sample screening run. Compute nearest-rank p50 and p99 separately for each condition within each block, then take the median of the six within-block ratios against the empty database. This measures a database shortly after seeding.

## Warm stream XADD and Lua reply handling

Use the runtime from `4203237` (same server code as `f78139b`), Go 1.27.4 and native arm64 Redis 8.4.0. Put the native Redis binaries first on PATH. From the repository root, build both servers and the PING driver in a disposable directory.

```sh
bench=$(mktemp -d)
mkdir "$bench/src"
git archive 4203237 | tar -xf - -C "$bench/src"
bench_tools="$PWD/misc/benchmarking/redis-broadcast"
export CGO_ENABLED=0 GOCACHE="$bench/cache"
go build -C "$bench/src" -buildvcs=false -o "$bench/base" .
git -C "$bench/src" apply --unidiff-zero "$bench_tools/history-loop-reply.patch"
go build -C "$bench/src" -buildvcs=false -o "$bench/scalar" .
git -C "$bench/src" apply --unidiff-zero "$bench_tools/contention-probe.patch"
driver_src="$bench/src/misc/benchmarking/redis-broadcast"
go build -buildvcs=false -o "$bench/driver" "$driver_src/main.go"
lua="$bench/src/third_party/centrifuge/internal/redis_lua"
{ cat "$lua/broker_history_add_stream_fn.lua"; echo; cat "$lua/broker_history_broadcast.lua"; } > "$bench/scalar.lua"
python3 "$bench_tools/history-loop-control.py" "$bench/control"
go -C third_party/centrifuge test -tags redis_history_replay -c -o "$bench/replay.test" .
CEDRAZEKA_REPLAY_CANDIDATE_LUA="$bench/scalar.lua" CEDRAZEKA_REPLAY_CSV="$bench/scalar.csv" \
  "$bench/replay.test" -test.run '^TestRedisHistoryWarmReplay$' -test.v
CEDRAZEKA_REPLAY_BASE_LUA="$bench/control/loop-0.lua" CEDRAZEKA_REPLAY_CANDIDATE_LUA="$bench/control/loop-16.lua" \
  CEDRAZEKA_REPLAY_CSV="$bench/loop.csv" "$bench/replay.test" -test.run '^TestRedisHistoryWarmReplay$' -test.v
python3 "$driver_src/run.py" --workload 256-history --driver "$bench/driver" --out "$bench/history" \
  --blocks 6 --warm 2 --seconds 12 "base=$bench/base" "scalar=$bench/scalar"
python3 "$driver_src/run.py" --workload 256-no-history --driver "$bench/driver" --out "$bench/plain" \
  --blocks 4 --warm 2 --seconds 8 "base=$bench/base" "scalar=$bench/scalar"
```

The tagged replay runs 128 identical destinations per EVAL with a fixed encoded publication, key set and epoch candidates. Each arm uses a fresh private Redis, 32 seed writes per channel, 16 warm-ups and 500 timed writes. Redis commandstats deltas isolate XADD. EVAL minus its nested command timers includes Lua, dispatch, conversion and result handling. The loop control runs the real EVAL body once in both arms. One arm additionally repeats the same outer broadcast loop 16 times with a Lua function returning a four-field success table. Divide the difference in mean EVAL time within each block by 16 to estimate one extra 128-channel pass, including its table allocation and reply packing. This diagnostic applies to a homogeneous, successful, warm group. The HTTP comparison uses real server binaries and the usual 1,000-channel workload with seven full groups and a final group of 104.

For the independent delivery check, copy `third_party/centrifuge/broker_redis_history_warm_delivery_test.go` into the candidate archive at the same path. Run the following in both module roots with the native Redis binaries on PATH. The test starts Redis on private Unix sockets and uses a subscribed protobuf test client.

```sh
go test -tags redis_history_replay,integration -count=1 -run '^TestWarmBroadcastDeliveryControl$' -v .
```
