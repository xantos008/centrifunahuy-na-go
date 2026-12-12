# Implementation phase 7 — performance and scalability

Phase 7 starts from `feb7ef6`, the merge of [Phase 6](https://github.com/xantos008/centrifunahuy-na-go/pull/14) into `main`. The [implementation order](../compatibility/feature-matrix.md#implementation-order) defines the scope and requires before/after benchmarks on the same hardware. The [compatibility baseline](../compatibility/baseline.md) and [pinned PRO inventory](../research/pro-feature-inventory.md) define the public behavior to verify. The [Phase 2 engine evidence](phase-2.md) and [Phase 3 transport and subscription evidence](phase-3.md) establish the inherited contracts.

For the publishing investigation, start with the [optimization history and current findings](performance-history.md).

## Sequence and acceptance

| Step | Matrix rows | Evidence required |
|---|---|---|
| 7.0 Benchmark baseline | Phase-wide | Capture the Phase 6 merge results on the hardware and topology used for Phase 7 comparisons. Record workloads and measurement commands in a form that can be rerun at each affected step. |
| 7.1 Singleflight and shared position sync | PRO-20.01–02 | Exercise concurrent equal and unequal history queries, presence and presence stats, and periodic position checks. Verify backend call counts, result equivalence, cancellation, error recovery, cursor and epoch changes, and separate nodes in the same process. Exercise mounted reconnect and recovery with both features on and off. |
| 7.2 Namespace engines and independent control plane | PRO-21.01–02, PRO-22.01, PRO-26.06 | Route publish, history, presence and map operations across named Redis, NATS and PostgreSQL instances as supported by each backend. Verify default and namespace routing, capability and startup validation, isolation and cleanup on failed start and shutdown. Test Redis and NATS control traffic across two nodes with a separate data plane. Exercise discovery and targeted commands during independent controller and broker outages. Retain the inherited PostgreSQL controller coverage. |
| 7.3 Redis replicas and sharded Pub/Sub | PRO-26.05, PRO-32, PRO-32.01–02, PRO-33, PRO-33.01–03 | Verify replica subscription on Sentinel and Cluster and presence reads with the Redis 7.4+ hash-field TTL prerequisite. Measure reads and subscriptions at the intended node. Test stream and map placement with sharded Pub/Sub, tag validation and the supported powers of two for precomputed tags. Exercise Cluster failover and resharding with node grouping disabled and enabled. Check re-subscription, delivery, recovery and bounded topology metrics. |
| 7.4 PostgreSQL replicas, fan-out and storage pools | PRO-26.03–04, PRO-40, PRO-40.01–02, PRO-41 | Use real PostgreSQL replication to verify supported map and stream reads under lag, restart and replica loss, with writes and transactional publishing on the primary. Test Redis and NATS fan-out, advisory lock isolation, duplicate handling, worker takeover and outbox recovery. Verify `database.postgresql.pool_max_size`, `database.postgresql.replica_dsn` and named pool statistics on applicable storage. Document which pool and migrations belong to each consumer. Resolve the controller replica contract before enabling it. |
| 7.5 Connection and channel batching, grouped publications | PRO-23.04, PRO-24.01–06, PRO-31 | Exercise write delay, timer scheduling, queue shrink, frame limits (including `-1`), reply bypass, and channel size and time triggers. Verify per-channel order, reply delivery, slow-client backpressure and shutdown. Check that latest-only batching retains join and leave events, retains the latest map publication per key and rejects the documented delta conflict. Verify default grouping and its namespace opt-out and delay in Redis and memory, ordered per-channel results, and behavior on unsupported brokers. |
| 7.6 Bandwidth controls | PRO-23.01–03 | Verify Fossil deltas for at-most-once delivery with a valid base, initial full payload, reconnect and fallback. Test negotiated channel compaction for each publicly verified encoding with unsupported clients, unsubscribe and reconnect. Verify the advertised debounce interval with the supported JavaScript SDK. Measure wire bytes and CPU for small, medium and large publications, including full-payload fallback. |
| 7.7 Map cache and full-state sync | PRO-26.01–02 | Exercise configured channel and stream bounds, idle eviction, concurrent initial load, sync concurrency, and recovery after missed notifications. Verify two-node state and stream consistency with publications and removals during catch-up. Check the cache and Fossil stream prerequisites and reconstruct successive full-state snapshots in the SDK. Test replica lag and server tags filters through state, stream and live delivery. |
| 7.8 Shared poll | PRO-27.01–04 | Verify versioned instant data, latest data caching, Fossil negotiation and fallback, and notification batching and key routing over Redis and NATS. Exercise two-node operation when notifications are delayed, duplicated or lost, and verify convergence through polling. Check adaptive polling under load and return to the ordinary interval after recovery. Keep the public experimental status and exercise inherited poll flows with the options off. |
| 7.9 Connection runtime, proxy and codecs | PRO-34, PRO-34.01–05 | Verify experimental periodic event batching, read-loop offload with command ordering and shutdown, and bounded compressed WebSocket message reuse across eligible connections. Run the HTTP/1.1 fast-client proxy contract suite across affected endpoints, including deadline, TLS, headers, response size and failure behavior. Use profiles to select codec work and verify JSON and protobuf parity across API, proxies, consumers, JWT and unidirectional gRPC. Compare throughput, CPU, allocations and tail latency. |

Use the inherited engine hooks `GetBroker`, `GetPresenceManager` and `Map.GetMapBroker`. Keep the resolved route and effective backend consistent across live delivery, reads and recovery. Exercise namespace resolution for ordinary, default and pattern-based routes, and describe validation and reload behavior for changes that would move an active channel between backends. Preserve inherited history and recovery semantics and the upstream sync boundary. [Engine registry](../architecture/adr/0006-engines-and-registry.md) · [History and recovery](../architecture/adr/0008-history-recovery.md) · [Upstream sync](../architecture/adr/0029-upstream-sync-and-pro-integration.md)

The bundled library already exposes `UseSingleFlight` and `SharedPositionSync`. Review the six package-level singleflight groups in `node.go` before using them in the server. Verify that coalesced work is scoped to the node, resolved backend, channel and query options as applicable. A canceled waiter, stale epoch or failed backend call must leave other valid requests and later position checks correct. [Node implementation](../../third_party/centrifuge/node.go) · [Known differences](../compatibility/known-differences.md)

Keep migration and write traffic on the PostgreSQL primary. Verify read fallback and failure behavior with controlled lag and observable recovery. Reuse Redis shard and PostgreSQL schema infrastructure where the existing contracts fit. Track Redis node-grouping and PostgreSQL pool metrics with their producers, checking bounded labels, naming modes, Prometheus and OTLP export, and credential redaction. Push-specific pool consumers and queue migrations follow their Phase 8 producers. [Redis decision](../architecture/adr/0009-redis.md) · [PostgreSQL decision](../architecture/adr/0010-postgresql.md) · [Distributed architecture](../architecture/adr/0019-distributed-architecture.md) · [Metric producer inventory](../operations/observability-families.md)

## Benchmark baseline

Capture measurements at `feb7ef6` before changing the affected paths. For each optimization, compare the baseline, the changed revision with the feature disabled where possible, and the changed revision with the feature active. Use the same hardware, Go toolchain, build flags, `GOMAXPROCS`, client version, backend versions and topology, payloads, concurrency, warm-up, sampling duration, and observability settings. Run isolated repeated trials. Report medians and spread with the commands, exact commits and configuration. Use the Phase 6 loopback workload as one repeatable control and the existing component benchmarks to isolate specific costs. [Phase 6 loopback measurement](phase-6.md#realtime-traffic-with-both-exporters-under-load) · [Benchmark helpers](../../misc/benchmarking/readme.md) · [Performance requirements](../../SPEC.md#6-производительность-и-надёжность-измеримые-цели)

The parallel one-channel memory presence benchmark at `feb7ef6` measured 74.69, 74.32 and 75.98 ns/op on an Apple M3 Pro with Go 1.27.4 (darwin/arm64). Each run reported 256 B/op and 2 allocs/op. This measures the presence manager directly. Step 7.1 also needs a paired benchmark through the node entry point to measure coalescing.

```sh
cd third_party/centrifuge
go test -run '^$' -bench '^BenchmarkMemoryPresence_OneChannel_Parallel$' -benchmem -cpu 4 -count 3 .
```

| Workload | Measurements |
|---|---|
| One-to-one, one-to-many and many-to-many mounted publish and delivery with JSON and protobuf, several payload sizes and increasing subscription counts | Acknowledgement and delivery p50/p95/p99, throughput, CPU, RSS, allocations, GC pauses and network bytes. |
| History and presence reads, reconnect storms and recovery over memory and applicable Redis, NATS and PostgreSQL configurations | Backend calls by operation, reconnect and recovery success, missing or duplicate events, and lag or recovery time during backend failover. |
| Batching, grouping, compaction, deltas and runtime changes with slow and healthy clients | Frames and bytes per delivered update, queue depth, drops, maximum delay, throughput and p99. Include an idle connection workload for periodic events and queue memory. |
| Map hot and cold reads, full-state ticks and poll cycles with and without notifications | Backend read counts, cache size and eviction, sync and poll delay, delivery latency, wire bytes, CPU, allocations and convergence after outage. |
| PostgreSQL replicas and fan-out and Redis Cluster routing under load and during topology change | Primary and replica operation counts, pool waits, backend or control-plane traffic, topology convergence and client-visible delivery gap. |

Record which connection and channel counts the test host sustains. SPEC stages larger connection targets and reserves load and soak coverage for release hardening. Set performance budgets after the baseline and before judging deltas. Account for each throughput gain against tail latency, memory, delivery, and the intended delay or loss contract.

## Open questions

- **PRO-OQ-03 / PRO-40.02.** Cedrazeka uses `controller.postgres.replica_dsn` for standby polling. PRO v6.8.0 documents the behavior. Its configuration spelling is unverified at the pinned baseline. See the [7.4 addendum](#controller-read-replica-configuration-addendum).
- **PRO-OQ-06 and PRO-OQ-07 / PRO-23.01–03.** Resolved for WebSocket JSON and Protobuf, with the tested SDK versions and full-payload fallback in [step 7.6](#step-76-results).
- **PRO-OQ-08 and PRO-OQ-20 / PRO-34.** Both WebSocket buffer controls and proxy emulated headers are inherited from OSS. The queue capacity setting has no verified public contract at the pin. See the [research register](../research/open-questions.md).
- Confirm each eligible PostgreSQL replica read, lag or outage fallback, and metric dimension with pinned public sources. Record the dependencies of PRO-41 that require Phase 8 storage consumers. Resolve any documented configuration tension between unbounded sentinels and mandatory resource limits before accepting the affected path.

[Open question register](../research/open-questions.md#d-pro-pro-oq) · [Undocumented PRO scope](../architecture/adr/0024-undocumented-pro-scope.md) · [Pinned baseline](../compatibility/baseline.md)

## Phase exit

Record exact commands, revisions, configurations, benchmark results, and documented limits for each step. Run affected compatibility groups in differential and golden modes using isolated reference and server backends. Verify Phase 7 behavior on mounted transports and real multi-node engine topologies through public SDK and Cedrazeka contract tests. Cover disabled and enabled options, restart, failover, shutdown, bounds and data isolation, with actual delivery, history, and recovery checked independently. Run the pinned library suite and applicable formatting, lint, vet, unit, integration, race, fuzz, vulnerability and license gates.

Keep channel compaction beta and node-grouped Redis Pub/Sub and periodic event batching experimental. Preserve the experimental status of the underlying map and shared poll protocols and the existing scope decision for the WIP relay (PRO-27.05). Use one PR from `phase-7/performance` to `main` after local acceptance. Record local acceptance and remote merge separately. [Compatibility harness](../testing/compatibility-suite.md) · [Repository handoff rules](../../AGENTS.md#local-git-and-handoff)

## Step 7.1 results

The server enables history, presence and presence stats coalescing with `singleflight.enabled`. Each node owns its in-flight groups. History request identity includes the channel, cursor presence, offset, epoch, limit, direction and metadata TTL. Map reads retain their caller contexts. The library's existing `UseSingleFlight` option still covers map reads for library callers. Shared position sync uses the existing channel medium for opted-in namespaces, including pattern routes. Both server settings default to false. [Operator configuration](../operations/read-coalescing.md)

A mounted WebSocket test interrupts broker delivery after the clients receive the first publication. It checks the insufficient-state disconnect, reconnects with the previous cursor, verifies replay of the missing payload, and checks delivery of the next live publication. The library tests exercise overlapping operations, per-node isolation, distinct query keys, backend errors and subsequent retries, and independent map cancellation. [Server scenario](../../internal/app/performance_test.go) · [Library regressions](../../third_party/centrifuge/read_singleflight_test.go)

### Verification commands

Run the server commands at the repository root. The library tests and microbenchmarks use the bundled module. The mounted reconnect test also passed ten consecutive runs during development.

```sh
go test ./internal/app ./internal/config ./internal/configtypes
go test -race ./internal/app ./internal/config ./internal/configtypes
go -C third_party/centrifuge test -race -count=3 -run 'Test(SingleFlight|NodeMapStatsWithSingleFlight|ChannelMediumPositionSync)' .
go test -run='^$' -fuzz=FuzzChannelPatternRouting -fuzztime=30s -parallel=2 ./internal/config
go vet ./...
go -C third_party/centrifuge vet ./...
make lint
make vuln
make licenses-check
```

The routing fuzz run completed 221,779 executions. Both project lint targets reported zero issues. The root vulnerability scan and the advisory check for the pinned upstream module passed.

The pinned library integration suite (`make library-test`) matched all 1,531 baseline results, including the five expected skips. Bundled-module lint passed on changed lines. An unrestricted bundled-module lint run reported three existing unchecked errors in `broker_redis.go` and `client_test.go`. [Library inventory](../testing/baseline-library-tests.md)

With both options at their defaults, the applicable `TestCS_(HIST|REC|PRES)_` scenarios passed in differential and golden modes on `m`, `r`, `r-lists`, `r-opt`, `rs`, `rc`, `rsh`, `n` and `p`. A separate two-node Redis run enabled singleflight on both Cedrazeka nodes and shared position sync for the default and tested history namespaces. The reference ran its pinned OSS configuration. All 13 selected cases passed in both modes (44.501 s differential, 31.577 s golden), including cross-node recovery and presence. The harness verified backend isolation before each run. After starting the Redis stack with those settings, run the following in `test/compat`. [Harness](../testing/compatibility-suite.md)

```sh
for mode in diff golden; do
  COMPAT_PROFILE=r COMPAT_MODE="$mode" go test -count=1 -timeout=5m \
    -run '^TestCS_(HIST_(01|02|04)|REC_0[1-5]|PRES_0[12]|ENG_0[134])$' ./scenarios
done
```

### Paired node benchmarks

Three runs on the same Apple M3 Pro with Go 1.27.4 (darwin/arm64) and four logical CPUs. Each timing is median [min–max] in ns/op. The read fixture issues overlapping identical requests against a memory backend with a simulated 100 µs delay. The position fixture performs 32 checks on a hot channel per interval. Measurements ran after the integration stacks stopped. [Benchmark source](../../third_party/centrifuge/node_read_bench_test.go)

| Operation | Baseline disabled, `feb7ef6` | Step 7.1 disabled | Step 7.1 enabled | Backend calls/op, disabled → enabled | B/op, disabled → enabled |
|---|---:|---:|---:|---:|---:|
| History | 29,371 [29,363–29,555] | 29,357 [29,270–29,479] | 29,728 [29,388–29,919] | 1 → 0.25 | 64 → 176 |
| Presence | 29,290 [29,231–29,309] | 29,324 [29,322–29,343] | 29,462 [29,452–29,464] | 1 → 0.25 | 256 → 84 |
| Presence stats | 29,297 [29,260–29,302] | 29,302 [29,300–29,331] | 29,360 [29,289–29,458] | 1 → 0.25 | 0 → 24 |
| Batch of 32 position checks | 5,319 [5,303–5,323] | 5,307 [5,294–5,367] | 1,731 [1,712–1,736] | 32 → 1 | 0 → 0 |

Singleflight reduced backend calls by 75% with similar throughput in this four-worker case. Shared position sync reduced elapsed time per batch by about 67%. The reported allocs/op changed from 3 to 5 for history, 2 to 0 for presence, and remained at 0 for stats and position. Go displays integer allocs/op, so a displayed zero can include allocations amortized over a group.

```sh
cd third_party/centrifuge
go test -run '^$' -bench '^BenchmarkNode(ReadSingleFlight|SharedPositionSync)$' -benchmem -cpu 4 -count 3 .
```

For the baseline, copy the same fixture into the archived `feb7ef6` module, replace its `UseReadSingleFlight` field name with the original `UseSingleFlight`, and select only the disabled cases with `-bench '^BenchmarkNodeReadSingleFlight$/./^Disabled$|^BenchmarkNodeSharedPositionSync$/^Disabled$'`. Step 7.1 passed local acceptance on 2026-12-05.

## Step 7.2 results

Stream, presence and map operations each resolve their backend through the same namespace lookup used by subscriptions. The configuration accepts named backends in files and environment variables and validates references and NATS capabilities before start. A live reload that could move a subscribed channel between backends requires a restart. [Operator configuration](../operations/engines.md#namespace-routing) · [Routing and reload tests](../../internal/app/named_engines_test.go)

The two-node routing fixture starts Redis, NATS and PostgreSQL on disposable loopback ports. It checks mounted WebSocket delivery and HTTP API results against Redis keys, NATS subjects and PostgreSQL rows. It verifies cursor recovery for the default Redis route, named Redis and a PostgreSQL pattern, plus state and stream reads for three map routes. A second fixture disconnects each plane in turn, observes peer expiry and rediscovery, and checks targeted surveys while the data broker is unavailable. [Routing fixture](../../internal/app/named_engines_integration_test.go) · [Controller fixture](../../internal/app/controller_integration_test.go)

The final `bash test/integration/run-namespace-engines.sh` run passed under the race detector in 35.871 s. The stream and map outbox cases put a foreign-channel row ahead of a subscribed PostgreSQL channel on the same shard and check which message reaches the mounted client. The inherited PostgreSQL controller suite also passed against the isolated database in 14.396 s with `go test -race -tags=integration -count=1 -v ./internal/controllers` and `CENTRIFUGE_POSTGRES_URL` set to the fixture DSN.

The configuration reference walks exported configuration fields and skips the internal compiled channel-pattern tree. Walking its recursive nodes previously exhausted memory during documentation generation. The CLI smoke check `go run . configdoc --markdown --section brokers` produced the named environment template `CEDRAZEKA_BROKERS_<NAME>_POSTGRES_DSN`. [CLI regression](../../internal/cli/configdoc_test.go)

### Compatibility and quality checks

With the new options at their defaults, all 79 applicable profile/scenario combinations passed in each of differential and golden modes. The counts per mode were 17 on `m`, 26 on `r`, 10 on `n`, 1 on `n-raw`, 23 on `p` and 2 on `p-notify`. These include cross-node commands and recovery, the PostgreSQL map scenario and transactional publishing. Each profile used separate reference and server backends. Run the following in `test/compat` with the corresponding stack and `COMPAT_PROFILE` configured. [Compatibility harness](../testing/compatibility-suite.md)

```sh
for mode in diff golden; do
  COMPAT_MODE="$mode" go test -count=1 -timeout=20m -run '^TestCS_(PUB|HIST|PRES|REC|MAP|ENG)_' ./scenarios/
done
```

The root unit suite, vet, targeted race tests, license comparison and vulnerability checks passed with Go 1.27.4. The named-engine configuration decoder fuzz run completed 362,317 executions in 30 s. The targeted race run includes config loading, redaction and the affected backend packages.

The pinned `make library-test` run on linux/arm64 matched the complete baseline inventory byte for byte with 1,526 passes and five expected skips. Step 7.2 passed local acceptance on 2026-12-05. [Library baseline](../testing/baseline-library-tests.md)

```sh
export GOMAXPROCS=2 GOFLAGS=-p=1
gofmt -l .
go test -timeout=90s ./...
go vet ./...
go test -race -timeout=120s ./internal/app ./internal/cli ./internal/config/... ./internal/confighelpers ./internal/configredact ./internal/configtypes ./internal/controllers ./internal/natsbroker ./internal/pgmapbroker ./internal/pgstreambroker
go test -run='^$' -fuzz=FuzzNamedEngineDecode -fuzztime=30s -parallel=2 ./internal/configtypes
make lint
.bin/golangci-lint run --timeout 10m0s --new-from-rev=66d1418 --build-tags integration ./internal/app
make licenses-check
make vuln
```

### Redis routing benchmark

The same fixture ran on an Apple M3 Pro with Go 1.27.4 (darwin/arm64) against one isolated Redis 8.10.3 instance. Each run publishes to `chat:lobby` with eight entries of history or reads those eight entries. Timings are median [min–max] in µs/op over three runs with four logical CPUs. [Benchmark source](../../internal/app/named_engines_bench_test.go)

| Operation | Phase 6 default, `feb7ef6` | Step 7.2 default | Step 7.2 named | Allocs/op in all three configurations |
|---|---:|---:|---:|---:|
| Publish | 215.3 [212.7–222.6] | 214.6 [211.1–215.1] | 210.2 [207.6–214.6] | 13 |
| History | 231.5 [219.4–253.0] | 232.4 [229.2–235.8] | 237.2 [229.3–249.1] | 66 |

The timing ranges overlap for both operations. Across all samples, publish used 616–880 B/op and history used 3,904–4,177 B/op. These measurements include the loopback round trip to Redis.

To reproduce, set `CEDRAZEKA_TEST_REDIS_ADDR` to the loopback endpoint of the Redis fixture. Copy the benchmark source into the same package in an archive of `feb7ef6` and run the first command there. Run the second in the phase checkout against the same Redis instance.

```sh
go test -run '^$' -bench '^BenchmarkNamespaceRedis$/^default$' -benchmem -cpu 4 -count 3 ./internal/app
CEDRAZEKA_TEST_NAMED_ENGINES=1 go test -run '^$' -bench '^BenchmarkNamespaceRedis$' -benchmem -cpu 4 -count 3 ./internal/app
```

## Step 7.3 results

Redis replication and sharded Pub/Sub settings apply to the engine and to the corresponding default or named components. The stream and map brokers use the pinned library's partition/tag tables. The server checks the replica and hash-field TTL prerequisites, rejects incompatible prefixes and partition counts, and requires a restart to change active Redis routing. Enabling the tag scheme changes stored key names. [Operator settings](../operations/engines.md#redis-replicas-and-sharded-pubsub) · [Configuration tests](../../internal/config/redis_performance_test.go)

The library reads replica-backed presence and presence stats using read-only Lua scripts. The Cluster subscription coordinator tracks real slot ranges and replication roles. Sharded mode keeps one connection per partition by default. Experimental node grouping shares the physical connection across partitions owned by the same Redis node. Each sharded subscription command stays within one slot. Rebuilds restore the broker's subscribed channels and export topology changes under the stream or map metric subsystem. [Coordinator](../../third_party/centrifuge/redis_pubsub_grouped.go) · [Metric families](../operations/observability-families.md)

The isolated integration fixture starts real Redis processes in one network-disabled container. Two mounted servers exercise stream and map delivery, promote a replica, migrate a populated slot, and recover channel data over WebSocket. The test checks physical subscription placement separately from data placement. On Redis 8.10.3, the two servers and two broker kinds held 64 sharded subscriber connections with 16 partitions, and 12 with grouping enabled across three owners. The Sentinel fixture checks the hash-field TTL and counts the read-only script calls on each Redis process for both the default and a named presence manager. [Topology fixtures](../../internal/app/redis_topology_integration_test.go) · [Metric export checks](../../internal/app/redis_grouped_metrics_integration_test.go)

The Sentinel primary recorded zero read-only presence script calls in both cases. Its replica recorded four for the default manager and two for the named manager. Ordinary Cluster Pub/Sub moved its subscription to a replica after promotion. A separate Cluster test replaced a healthy replica while its primary kept the same slots. Metric export checks covered stream and map counters in Prometheus and OTLP under both metric namespaces. The topology suite also passed under the race detector against Redis 8.4.

The six applicable Redis compatibility profiles passed in both differential and golden modes with the new options at their defaults. Each mode ran 26 cases on `r`, one on `r-opt`, four on `r-lists`, eight on `rs`, ten on `rc` and seven on `rsh`. The selection was `^TestCS_(PUB|HIST|PRES|REC|MAP|ENG)_`. [Compatibility harness](../testing/compatibility-suite.md)

Step 7.3 passed local acceptance on 2026-12-05. The pinned library suite matched all 1,531 baseline results byte for byte, with 1,526 passes and five expected skips. The server unit, race, vet, lint, license and vulnerability checks passed. The routing fuzzer completed 324,934 executions in 30 seconds. [Library baseline](../testing/baseline-library-tests.md)

### Verification commands

```sh
go test ./...
go vet ./...
go -C third_party/centrifuge vet ./...
go test -race ./internal/app ./internal/config ./internal/confighelpers ./internal/configtypes
go test -run='^$' -fuzz=FuzzChannelPatternRouting -fuzztime=30s ./internal/config
GOMAXPROCS=2 GOFLAGS=-p=1 bash test/integration/run-redis-topology.sh
CEDRAZEKA_TEST_REDIS_TOPOLOGY=1 go test -race -tags=integration -run '^TestRedisTopology' -count=1 -timeout=4m ./internal/app
make lint
.bin/golangci-lint run --timeout=10m --new-from-rev=66d1418 --build-tags=integration ./internal/app
(cd third_party/centrifuge && ../../.bin/golangci-lint run --timeout=10m --new-from-rev=fdb54a1 --build-tags=integration ./...)
make licenses-check
make vuln
make library-test
```

### Redis Cluster delivery benchmark

The benchmark ran on an Apple M3 Pro in a linux/arm64 container with Go 1.27.4, two logical CPUs, three Redis 8.10.3 primaries and 128 partitions. Each run warmed up with 512 deliveries, then timed 20,000 sequential publishes with 128-byte payloads and waited for the matching subscriber callback after each publish. The table shows medians and ranges over three trials per configuration. The baseline uses `feb7ef6` and the final benchmark uses library subtree `b3f6ab8005974a6bc4c9df09195e608f99999d50`. [Workload and reproduction commands](../../misc/benchmarking/readme.md#redis-cluster-sharded-pubsub)

| Broker and configuration | Deliveries/s [min–max] | p99 µs [min–max] | B/op | Allocs/op | Sharded connections |
|---|---:|---:|---:|---:|---:|
| Stream, Phase 6 | 15,570 [15,093–15,716] | 106.2 [100.1–122.2] | 1,230 | 17 | 128 |
| Stream, 7.3 per partition | 14,565 [14,209–14,961] | 140.0 [114.7–162.6] | 1,230 | 17 | 128 |
| Stream, 7.3 grouped | 14,786 [14,607–15,612] | 121.1 [98.1–163.1] | 1,224 | 17 | 3 |
| Map, Phase 6 | 12,110 [11,574–12,340] | 129.6 [122.5–273.3] | 1,519 | 23 | 128 |
| Map, 7.3 per partition | 11,879 [11,704–12,328] | 133.5 [124.0–178.0] | 1,519 | 23 | 128 |
| Map, 7.3 grouped | 12,601 [11,902–12,621] | 128.3 [113.0–134.5] | 1,510 | 23 | 3 |

Grouping reduced connections from 128 to three for both brokers in every trial. The grouped and per-partition throughput ranges overlap on 7.3. Per-partition stream throughput was 6.5% lower at the median than the Phase 6 baseline in this workload.

## Step 7.4 results

The default and named PostgreSQL brokers expose replica reads and Redis or NATS fan-out. Stream history, including server API requests, uses the configured shard's standby. Subscriber map reads and outbox polls use the same shard-to-replica mapping. Uncached map reads, writes and migrations use the primary. Replica configuration must include both the enable flag and a nonempty DSN list. Startup rejects overlapping fan-out lock ranges for brokers with identical primary DSNs. [Operator settings](../operations/engines.md#postgresql-read-replicas-and-broker-fan-out) · [Config regressions](../../internal/config/postgres_scaling_test.go)

The opt-in fan-out path seeds each shard at the end of the existing outbox. Each elected worker forwards a batch and records its position on the primary session holding its advisory lock. A replacement leader resumes at that position, including publications committed while election was in progress. Duplicate transport deliveries carry the original stream or map position. Map fan-out preserves keys, removals and previous data for delta subscribers. Direct polling uses the inherited schema and workers. [Worker and checkpoint implementation](../../internal/pgoutbox/fanout.go)

The isolated PostgreSQL 18.7 fixture creates a physical standby using a base backup. The mounted server tests pause and resume WAL replay, stop and restart the standby, and exercise transaction commit, rollback, forced duplicate deliveries, tombstones and leader takeover with Redis and NATS. A separate controller fixture verifies that standby polling stops live delivery while replay is paused and catches up after replay resumes. The v6.8.0 release notes establish the controller's data path. Its public configuration spelling is still open under ADR-0024. [Broker tests](../../internal/app/postgres_topology_integration_test.go) · [Controller test](../../internal/controllers/controller_postgres_standby_test.go) · [Public configuration decision](../research/open-questions.md)

Shared PostgreSQL storage defaults to 16 connections per configured pool and exports eight pgx statistics per pool. With standby replay paused, the mounted application wrote a block rule, reloaded it from the primary and reported an acquire timeout at a pool limit of one. Durable admin storage shares the primary pool. Push device and queue storage and their migrations remain assigned to Phase 8. [Pool settings and migration ownership](../operations/postgresql-storage.md) · [Mounted shared-storage test](../../internal/app/database_integration_test.go)

### PostgreSQL polling and storage benchmarks

On an Apple M3 Pro with Go 1.27.4 (darwin/arm64), two mounted servers polled one stream and one map shard each. The fixture sampled the total batch SELECT rate in PostgreSQL over three two-second idle intervals per configuration, using four logical CPUs. Relay modes reduced the median query rate by approximately half. This workload measures idle database polling. [Benchmark source](../../internal/app/postgres_polling_integration_test.go) · [Reproduction commands](../../misc/benchmarking/readme.md#postgresql-outbox-polling)

| Configuration | Combined stream and map polls per second, median [min–max] |
|---|---:|
| Phase 6 direct polling, `feb7ef6` | 77.92 [76.93–77.93] |
| 7.4 direct polling | 77.92 [76.90–77.93] |
| 7.4 Redis fan-out | 38.96 [37.97–38.96] |
| 7.4 NATS fan-out | 37.96 [37.96–38.95] |

With one logical CPU and three samples, gathering the Go collector alone took a median 33.74 µs [32.27–40.76], 69,560 B and 361 allocations. Adding two idle pgx pools and 16 samples took 43.17 µs [42.26–43.66], 78,744 B and 597 allocations. This benchmark uses local pgx statistics without querying PostgreSQL. [Storage metrics benchmark](../../internal/database/metrics_test.go)

### Verification commands

```sh
go test ./...
go vet ./...
go test -race ./internal/adminaudit ./internal/adminsnapshot ./internal/app ./internal/config ./internal/configtypes ./internal/controllers ./internal/database ./internal/natsbroker ./internal/pgmapbroker ./internal/pgoutbox ./internal/pgstreambroker ./internal/pro/revocation
go test -run='^$' -fuzz='^FuzzNamedEngineDecode$' -fuzztime=30s -parallel 2 ./internal/configtypes
bash test/integration/run-postgres-topology.sh
bash test/integration/run-postgres-topology.sh go test -p=1 -race -tags=integration -count=1 -timeout=8m ./internal/pgoutbox ./internal/pgstreambroker ./internal/pgmapbroker
bash test/analytics/run.sh
make lint
.bin/golangci-lint run --timeout=10m --new-from-rev=bfc23bd --build-tags=integration ./internal/app ./internal/controllers
make licenses-check
make vuln
make library-test
```

All 42 applicable `p` compatibility scenarios passed in both differential and golden modes (344.796 s and 176.407 s). The `p-notify` profile passed its three applicable scenarios per mode (5.498 s and 4.353 s). Each run used `go test -json -count=1 -timeout=20m ./scenarios/` in `test/compat`, isolated reference and server databases, and the existing golden files. [Compatibility harness](../testing/compatibility-suite.md)

The routing/configuration fuzzer executed 255,668 cases in 30 seconds. Project lint, changed-line lint with integration tags, license and vulnerability checks passed. An unrestricted integration-tagged app lint run also reported two pre-existing unchecked channel receives in `internal/app/watch_config_test.go`. The real PostgreSQL race suite covered all inherited outbox, stream and map package tests. Mounted telemetry tests checked all eight pool families over Prometheus and OTLP in both product naming modes.

Step 7.4 passed local acceptance on 2026-12-05. NATS fan-out also passed with replica polling and primary-side lock ownership combined. After Redis rejected a forward, the shard checkpoint stayed behind the affected row and the worker delivered it when relay access returned. The pinned library inventory matched all 1,531 baseline results byte for byte, with 1,526 passes and five expected skips. [Library baseline](../testing/baseline-library-tests.md)

### Controller read replica configuration addendum

The Cedrazeka extension `controller.postgres.replica_dsn` configures one optional poll pool with the controller's TLS settings and connection limit. An empty value keeps primary polling. Reloads that change the DSN require a restart. URL and keyword/value DSNs are redacted in the config viewer and validation errors. The Centrifugo PRO key remains open under PRO-OQ-03. [Operator settings](../operations/engines.md#independent-controller) · [Configuration decision](../architecture/adr/0024-undocumented-pro-scope.md)

The mounted Docker fixture exercises a targeted survey between two nodes and observes primary writes, primary LISTEN/NOTIFY and standby polling. Pausing standby WAL replay delays delivery until replay resumes. The test also checks that stopping the receiving node closes the replica pool. [Mounted standby test](../../internal/app/controller_postgres_integration_test.go)

The controller configuration and pool unit tests passed. The mounted primary/standby test passed under the race detector. The named-engine configuration fuzzer completed 414,775 executions in 30 seconds.

## Step 7.5 results

The five client settings apply when a connection opens. A positive write delay lets the writer collect messages. Timer mode schedules writes without a dedicated writer goroutine per connection. The default frame limit is 16. A value of `-1` allows all queued messages in one frame. A positive queue shrink delay requires a write delay, and a negative value reclaims spare capacity after every batch. `reply_without_queue` lets a command reply precede buffered pushes. [Operator configuration](../operations/message-batching.md) · [Connection settings](../../internal/configtypes/types.go) · [Mounted WebSocket tests](../../internal/app/client_batching_test.go)

Channel batches flush when the configured arrival count or time window is reached. The latest-only mode retains the newest stream publication, the newest map publication or removal per key, and every join and leave in delivery order. It conflicts with `allowed_delta_types`. Pending channel batches share a per-connection byte budget. Changing the batching options or moving an active batching route requires a restart. [Channel writer](../../third_party/centrifuge/client_experimental.go) · [Stream and map delivery tests](../../internal/app/channel_batching_test.go)

Grouped publications use Memory and Redis by default. Idle single sends run immediately. When two sends are active, new singles wait for a send to complete or a 250 µs timer. A namespace may request a longer collection window with `publication_grouping_max_delay`, or opt out with `publication_grouping_disabled`. Explicit batches and multi-channel broadcasts bypass the waiting window. An intervening command observes all preceding publications. Replies stay aligned with the request even if one channel fails. [Node grouping](../../third_party/centrifuge/publication_grouping.go) · [Batch/history barrier](../../internal/api/publication_grouping_test.go)

The server bounds groups to 64 publications. Redis partitions a pipeline by shard and, in Cluster, by sharded Pub/Sub partition or by channel for regular Pub/Sub. A list-backed history write uses its own call. NATS and PostgreSQL use concurrent single calls across channels and ordered calls within each channel. [Redis implementation](../../third_party/centrifuge/broker_redis_grouping.go) · [Real Redis test and benchmark](../../third_party/centrifuge/broker_redis_grouping_test.go)

### Verification and measurements

The mounted HTTP and WebSocket fixture enables a namespace delay, observes the single publication through its subscription, then sends a parallel HTTP batch with adjacent publishes and an intervening history read. A separate executor test keeps an RPC waiting until a later publication succeeds in the same parallel batch. The sequential variant checks the exact history at the barrier. A custom broker test verifies that wrapping Memory and overriding Publish preserves the override. [Mounted HTTP/WS fixture](../../internal/app/publication_grouping_test.go) · [API regressions](../../internal/api/publication_grouping_test.go)

The library race suite with virtual time exercises the idle path, release of a busy send, 250 µs timeout, full delayed group, namespace opt-out and shutdown of an outstanding waiter. Real Redis and Valkey tests cover standalone, list history, Cluster, stale versions, idempotency, disabled Pub/Sub and ordered delta delivery to a live sharded subscriber. [Scheduler tests](../../third_party/centrifuge/publication_grouping_test.go) · [Redis fixtures](../../third_party/centrifuge/broker_redis_grouping_test.go)

The connection benchmark sent 12 publications per loopback WebSocket burst on an Apple M3 Pro with four logical CPUs. Across three runs, median default frame counts were 1.035 at the Phase 6 baseline `feb7ef6` and 1.030 with the revised writer. Median burst times were 34.8 and 38.9 µs, with overlapping ranges (34.2–46.7 and 36.6–52.3 µs). With a 2 ms collection window both writers delivered one frame. Median burst times for dedicated-writer and timer modes went from 2.94 and 3.05 ms to 2.36 and 2.39 ms respectively. The three configurations used 57, 53 and 53 allocations per burst in both revisions. [Connection benchmark](../../third_party/centrifuge/connection_batching_bench_test.go)

For 128 updates to one key in a channel window, latest-only delivery emitted one 99-byte payload. Ordinary delivery emitted all 128 payloads, totaling 12,672 bytes. Both modes allocated zero times per batch in the warmed microbenchmark. These figures count encoded payload bytes before transport framing. [Channel benchmark](../../third_party/centrifuge/client_experimental_test.go)

The direct Redis 8.10.3 broker comparison used groups of 64 two-byte payloads on one channel under Linux arm64 with one logical CPU. Across three runs, median throughput without history was 18,871 publications/s through individual calls and 265,086 publications/s grouped. With stream history the respective medians were 14,146 and 24,495 publications/s. [Redis benchmark](../../third_party/centrifuge/broker_redis_grouping_test.go)

```sh
go test ./...
go test -race -count=1 ./internal/api ./internal/app ./internal/client ./internal/config ./internal/configtypes
go test ./internal/config -run '^$' -fuzz '^FuzzChannelPatternRouting$' -fuzztime=30s
go vet ./...
go -C third_party/centrifuge vet -tags=integration ./...
make lint
make vuln
make licenses-check
make library-test
go -C third_party/centrifuge test -run '^$' -bench '^BenchmarkConnectionBatching$' -cpu=4 -count=3 .
go -C third_party/centrifuge test -run '^$' -bench '^BenchmarkChannelBatchLatest$' -benchtime=300ms -count=3 .
# Run inside the isolated Redis library test environment.
go test -tags=integration -run '^$' -bench '^BenchmarkRedisPublicationGrouping$' -benchtime=500ms -count=3 -cpu=1 .
```

The executor comparison alternated `c4e9adc` and 7.5 over three 400 ms samples per revision on the same Apple M3 Pro, Go 1.27.4, four logical CPUs. Redis 8.4.0 used a local Unix socket. Values are median time per request in µs. [Executor benchmarks](../../internal/api/api_bench_test.go)

| Workload | Memory before | Memory 7.5 | Redis before | Redis 7.5 |
|---|---:|---:|---:|---:|
| Single publish, serial | 0.502 | 0.541 | 22.18 | 19.36 |
| Single publish, parallel | 0.731 | 0.794 | 32.23 | 35.67 |
| Broadcast, 10 channels | 14.16 | 2.72 | 157.72 | 25.64 |
| Broadcast, 100 channels | 64.55 | 26.72 | 243.85 | 139.14 |
| Sequential batch, 10 publishes | 5.90 | 9.27 | 169.21 | 35.70 |
| Parallel batch, 10 publishes | 14.49 | 6.64 | 161.17 | 32.08 |

The Redis parallel single-publish p99 rose from 183 to 316 µs and allocations in bytes rose from 473 to 839 per operation. The default busy-send window contributes to this latency. The Memory sequential batch used 47 allocations against the previous 64 while taking longer on this workload. With a 5 ms RPC running in the same parallel batch, the Redis publish acknowledgement median was 87.0 µs before and 87.7 µs after. The full response still waited for the RPC.

Redis client instrumentation counted the same number of PUBLISH commands before and after the change. For 100 broadcasts to 10 channels, 1,000 individual calls became 100 pipelines of 10. For 100 broadcasts to 100 channels, 10,000 calls became 200 pipelines, at most 64 commands each. The single-publish workload with four workers combined 100 calls into 39 individual sends and 18 pipelines. A serial single-publish workload continued to make 100 individual calls.

```sh
# Set the optional socket to an isolated local Redis instance to include the Redis cases.
CEDRAZEKA_BENCH_REDIS_SOCKET=/path/to/redis.sock go test ./internal/api \
  -run '^$' -bench '^BenchmarkAPI(Publish|Broadcast|Batch|BatchSlowRPC)$' -benchtime=400ms -cpu=4 -count=3
```

The final Linux SUT used SHA-256 `5640a35af283796299f37d79816da8482be2e4e602bceb6cfa6b7d9c744a4ec3`. The reference used the pinned Centrifugo OSS v6.10.3 image. The harness compared the mounted binary and the reference digest and ran backend isolation probes. Each of the 85 applicable scenarios passed in both differential and golden modes. The 14 isolated stacks were removed with their volumes.

| Profile | Scenarios per mode | Differential (s) | Golden (s) |
|---|---:|---:|---:|
| Memory | 25 | 48.846 | 24.647 |
| Redis | 18 | 44.807 | 23.001 |
| Redis list history | 4 | 2.477 | 2.281 |
| Redis Cluster | 7 | 24.679 | 15.030 |
| Redis sharded Pub/Sub | 6 | 6.581 | 6.848 |
| NATS | 7 | 7.943 | 6.203 |
| PostgreSQL | 18 | 99.073 | 51.004 |

For each profile and mode the runner used the following selection in `test/compat`. The small profile totals reflect the harness capability checks. [Compatibility harness](../testing/compatibility-suite.md)

```sh
pattern='^TestCS_(API|PUB|HIST|REC|PROTO)_|^TestCS_(TRANS_(02|07|09)|MAP_(01|02)|ENG_(01|03|04))$'
go test -json -count=1 -timeout=15m -run "$pattern" ./scenarios/
```

The root package tests, affected-package race tests, vet, integration-tagged changed-line lint, license verification and vulnerability scans passed. The channel-pattern fuzzer completed 975,419 executions over 30 seconds. The selected mounted writer and channel cases also passed repeated race runs.

Step 7.5 passed local acceptance on 2026-12-05. The final library inventory matched all 1,531 baseline entries byte for byte, including 1,526 passes and five expected skips. The last-writer timer cancellation and byte-budget reclamation regressions run as subtests. The 302-file library snapshot retained SHA-256 manifest digest `849731fa8c4e3652df928bc1c43140e1e27983706354ed8006f30c5f95dec942` across the run. [Library baseline](../testing/baseline-library-tests.md)

## Step 7.6 results

The three namespace settings default to off. Operators can enable them independently. The [operator guide](../operations/bandwidth-controls.md) documents negotiation, rollout, SDK limitations and full-message fallback.

The at-most-once Fossil tests reconstruct the exact bytes on memory and across two Redis-backed nodes. They cover first delivery, a legacy subscriber alongside a delta subscriber, interleaved channels and keys, unmarked publications, reconnect and fallback. The channel medium owns its stream base, including when a publisher reuses a byte slice. The map path keeps independent key state. [Mounted wire tests](../../internal/app/bandwidth_delta_test.go) · [Cross-node Redis test](../../internal/app/bandwidth_delta_integration_test.go) · [Channel medium regression](../../third_party/centrifuge/channel_medium_test.go)

The compaction scenarios exercise WebSocket JSON and Protobuf with the public schema and the Go v0.13.0 SDK. Both wire and SDK tests passed three times in each mode on the opt-in memory fixture. The legacy wire comparison used the pinned OSS v6.10.3 server. The JavaScript 5.5.0 SDK also received the correct channel on initial subscribe, resubscribe and reconnect in both encodings. [Compaction scenarios](../../test/compat/scenarios/channel_compaction_test.go)

The debounce scenarios check the advertised interval with WebSocket JSON and Protobuf and exercise the real JavaScript SDKs 5.6.0 and 5.8.0. They verify the leading publish, trailing update, per-key map behavior and direct publish bypass. [Mounted debounce tests](../../internal/app/publish_debounce_test.go) · [JavaScript SDK fixture](../../test/compat/javascript/publish-debounce.cjs)

### Wire bytes and CPU per delivered publication

The benchmark publishes to one live subscriber on a loopback WebSocket without TLS, per-message compression, or history. Measurements start after the handshake, subscription and initial full publication. The 39-byte channel name stays constant. Two valid JSON strings of equal size alternate. They differ in one byte in the ordinary runs. The fallback run replaces every character between the quotes, offers Fossil, and checks that a full message is sent. The receiver reads complete frames and counts bytes below WebSocket framing. CPU includes the server and receiver in one process, excluding timed client protocol decoding and patch reconstruction. [Benchmark source](../../internal/app/bandwidth_bench_test.go)

Apple M3 Pro, Go 1.27.4 darwin/arm64, four logical CPUs. Three paired trials alternate baseline and candidate order, with 1,200 publications per cell in each trial. The baseline uses `7b8037c` with the same benchmark harness. The wire table gives mean bytes per delivered update, with identical values in all three trials. The CPU table gives the median of the three per-operation process CPU measurements and their minimum–maximum in µs.

**Wire bytes per update**

| Encoding | Payload (B) | 7.5 default | 7.6 default | Compact | Fossil | Both | Fossil fallback |
|---|---:|---:|---:|---:|---:|---:|---:|
| JSON | 64 | 146 | 146 | 100 | 128 | 83 | 150 |
| JSON | 1024 | 1106 | 1106 | 1062 | 129.5 | 84.5 | 1110 |
| JSON | 16384 | 16466 | 16466 | 16422 | 141.5 | 95.5 | 16470 |
| Protobuf | 64 | 114 | 114 | 75 | 82 | 43 | 114 |
| Protobuf | 1024 | 1080 | 1080 | 1041 | 83.5 | 44.5 | 1080 |
| Protobuf | 16384 | 16444 | 16444 | 16405 | 94.5 | 55.5 | 16444 |

**Process CPU, µs per update**

| Encoding | Payload (B) | 7.5 default | 7.6 default | Compact | Fossil | Both | Fossil fallback |
|---|---:|---:|---:|---:|---:|---:|---:|
| JSON | 64 | 30.8 [30.0–36.9] | 33.6 [30.7–34.8] | 30.2 [29.8–31.6] | 31.5 [30.1–34.9] | 32.0 [31.4–32.1] | 30.3 [30.3–30.8] |
| JSON | 1024 | 35.0 [30.8–38.4] | 29.9 [28.8–30.1] | 30.5 [30.3–34.6] | 33.4 [31.7–35.6] | 32.5 [31.1–36.7] | 34.8 [32.7–36.1] |
| JSON | 16384 | 50.0 [46.9–52.4] | 49.4 [48.8–50.5] | 52.1 [49.1–55.3] | 182.3 [179.2–183.7] | 185.7 [181.7–186.1] | 151.5 [145.6–160.1] |
| Protobuf | 64 | 29.8 [26.1–30.2] | 30.6 [29.8–32.4] | 32.5 [30.3–40.6] | 29.9 [28.9–35.4] | 30.7 [30.2–31.5] | 31.8 [31.7–34.9] |
| Protobuf | 1024 | 31.8 [30.3–33.2] | 30.9 [30.5–33.2] | 30.9 [29.6–31.0] | 31.8 [31.8–34.5] | 32.7 [30.3–32.8] | 34.0 [33.9–34.0] |
| Protobuf | 16384 | 52.7 [50.7–55.6] | 53.7 [51.2–59.8] | 52.0 [52.0–67.7] | 159.5 [158.0–167.0] | 157.7 [154.8–163.9] | 114.8 [114.7–128.9] |


For a 16 KiB JSON update with a one-byte edit, combining the two options reduced the mean wire size from 16,466 B to 95.5 B. A disjoint replacement cost 16,470 B with Fossil, and the sender still paid the CPU cost of trying the patch. Compaction alone saved 44 B on the 1 and 16 KiB JSON payloads for this particular channel name.

```sh
go test ./internal/app -run '^$' -bench '^BenchmarkBandwidth$' -benchtime=1200x -cpu=4 -count=3
```

### Verification

The Linux arm64 binary had SHA-256 `b51a9cf4d29666baac49f85ea19f0a31c62d5df1f5a534f222126357771eb5c1`. The compatibility runner checked the pinned OSS reference and backend isolation. All 107 applicable scenarios passed in differential mode and again in golden mode. Per-mode totals were memory 33, Redis 22, Redis list history 4, Redis Cluster 9, sharded Pub/Sub 8, NATS 9 and PostgreSQL 22. The opt-in bandwidth contracts were checked separately against the public protocol and SDKs.

The server passed `go test ./... -count=1`, vet, race tests for the four affected server packages, `make lint`, `make licenses-check` and `make vuln`. The channel-pattern and named-engine config fuzzers completed 115,571 and 87,141 executions in 30 seconds each. The compatibility module passed lint, vet and govulncheck. The new Go review helpers identified optional integration test skips, replacement of individual assertions by a table of expected bases, and three pre-existing log-and-return sites in the reload entry point. The isolated Redis and SDK tests ran with their dependencies present. The map/stream table also checks buffer reuse and base invalidation.

Step 7.6 passed local acceptance on 2026-12-05. The isolated Linux library suite matched all 1,531 baseline entries byte for byte, including 1,526 passes and five expected skips. The final stream/map base table, including an injected broadcast failure, passed three additional race-enabled runs. [Library baseline](../testing/baseline-library-tests.md)

## Step 7.7 results

The node-local map cache owns its retained publications and broker subscriptions. Concurrent readers share a cold load. A broker-wide worker limit bounds bootstrap and reconciliation. The channel-count and idle settings apply to ordinary cached channels. A derived ticker pins its source and releases that pin after the idle grace period. Cedrazeka applies an independent estimated 128 MiB retention budget per broker cache even when a count or idle limit is disabled. See the [operator guide](../operations/map-cache.md) for all settings and overload behavior. [Cache](../../internal/mapcache/broker.go) · [Limits, lifetime and catch-up tests](../../internal/mapcache/broker_test.go)

The cache reconciliation tests exercise overlapping paged bootstrap, publications and removals, bounded retained history, primary reads under replica lag, missed notifications and shutdown. Redis tests use two running nodes sharing a backend, subscribe with signed server-side tags filters, advance through state, stream pagination and live delivery, and change state without a notification. PostgreSQL tests pause physical standby replay and verify cache load and reconciliation against the primary. [Mounted cache tests](../../internal/app/map_cache_integration_test.go) · [Reconciliation](../../internal/mapcache/sync.go)

The derived full-state stream requires separate authorization for the entire snapshot. An authorized subscribe receives the initial sorted JSON pairs in its reply. Subsequent local ticks skip unchanged frames and negotiate Fossil or full fallback. Tests exercise escaped keys, removal, invalid JSON, filter denial, late subscribers, reconnect and independent ticks on two nodes. The official JavaScript 5.8.0 SDK reconstructed successive states. The wire tests exercise JSON and Protobuf. [Wire and SDK tests](../../internal/app/map_full_state_test.go) · [Independent node ticks](../../internal/app/map_full_state_redis_integration_test.go) · [Mounted compat scenario](../../test/compat/scenarios/map_full_state_test.go)

The additional singleflight regression checks distinguish primary-only stream reads from cache-eligible reads. Both map keys encode string components unambiguously, including the channel and cursor or epoch. [Library keys and tests](../../third_party/centrifuge/node_test.go)

### Reproducing the checks

```sh
go test -race -count=5 ./internal/mapcache
CEDRAZEKA_TEST_REDIS_TOPOLOGY=1 go test -race -tags=integration -count=3 \
  -run '^TestRedisTopologyMap(Cache|FullStateLocalTicks)$' ./internal/app
bash test/integration/run-postgres-topology.sh go test -race -tags=integration \
  -run '^TestPostgresTopologyMapCacheReplicaLag$' -count=3 ./internal/app
# Node 22+ and an extracted official centrifuge@5.8.0 npm package
TEST_CENTRIFUGE_JS_PACKAGE=/path/to/package go test -race -count=3 -run '^TestAppMapFullState' ./internal/app
CEDRAZEKA_TEST_REDIS_TOPOLOGY=1 go test -tags=integration -run '^$' -bench '^BenchmarkRedisMapCache$' \
  -benchtime=500ms -count=3 -cpu=2 ./internal/app
```

The cache tests ran against host Redis 8.4.0 and the pinned isolated Redis 8.10.3. The mounted wire scenarios use Centrifugo OSS v6.10.3 for ordinary map subscriptions. The derived-stream scenario asserts the pinned public contract on the opt-in Cedrazeka fixture. [Compatibility harness](../testing/compatibility-suite.md)

### Compatibility and quality gates

The final Linux arm64 server binary had SHA-256 `9176bb85051db323d6e18aa4cc16c65637216eac5538957de987fc1493b6e93d`. All 32 applicable cases passed in each of differential and golden mode. The selection comprised 31 ordinary map, subscription and recovery scenarios plus the derived-stream scenario on memory. Each mode covered memory (10), Redis (11), Redis list history (3), PostgreSQL (7) and PostgreSQL notifications (1). The disposable runner was corrected to start the dedicated bandwidth service on memory and to omit an unrelated service dependency on the PostgreSQL notification profile. The dedicated derived-stream and channel-compaction scenarios also passed three times in each mode on the opt-in memory fixture.

The root module passed `go test -p=2 -count=1 ./...`, vet, lint, license verification and vulnerability checks. Five affected packages passed `go test -p=2 -race -count=1`. The two configuration fuzzers completed 525,744 channel-pattern cases and 393,908 named-engine cases in 30 seconds each. One initial concurrent run missed the subscribe timing histogram in a scrape immediately after the map reply. The test now waits for the observation with a one-second deadline. One initial race run returned permission denied from the existing 10 ms CEL evaluation path. The full client package passed when rerun, the focused case passed ten consecutive race runs, and the final five-package race suite passed. The error-handling scanner found no issues in the cache or full-state scheduler. The review helper flagged the optional SDK dependency and SUT-only recording guards. Both feature fixtures ran with the required server and client.

### Full-state snapshot cost

On the Apple M3 Pro with Go 1.27.4, three trials used a persistent memory map with a pinned cache. A one-hour configured tick kept automatic ticks out of the measured loop. The benchmark measures the revision check or snapshot read and serialization. Fossil encoding and client delivery are outside the timed section. Other tests ran concurrently, so times are shown as observed ranges. [Snapshot benchmark](../../internal/app/map_full_state_test.go)

| Entries | Frame bytes | Unchanged check | Full render | Allocations per render |
|---:|---:|---:|---:|---:|
| 50 | 2,950 | 54–153 ns | 13.0–20.1 µs | 103, 12,705–12,706 B |
| 1,000 | 59,000 | 41.8–82.9 ns | 297.9–581.3 µs | 2,003, 257,947–257,959 B |

Unchanged checks allocated zero bytes in all six measurements. Reproduce with `go test ./internal/app -run '^$' -bench '^BenchmarkMapFullStateSnapshot$' -benchmem -count=3`.

### Redis cache measurements

Go 1.27.4 darwin/arm64 on Apple M3 Pro, Redis 8.4.0, two logical CPUs, three sequential 500 ms trials per case. The baseline uses `4ed8386` with the same benchmark harness. The measured candidate corresponds to Linux build `58936f1e7ca6953d752d0deb724affe92d09734d7dece512213a0117be688ff0`, before the final correction to eviction on pin release. These workloads use unpinned reads. The fixture preloads two maps with 64 keys each. Hot requests read one channel repeatedly. Cold reads alternate channels with `max_channels=1`, forcing eviction and bootstrap on every request. The catch-up case asks for the last 16 updates. Values show median time in µs per operation with minimum and maximum across the three trials. [Redis benchmark](../../internal/app/map_cache_bench_test.go)

| Workload | 7.6 | 7.7 cache off | 7.7 cache on | Redis script calls, off → on | Allocations, off → on |
|---|---:|---:|---:|---:|---:|
| Hot state | 128.695 [124.767–147.815] | 123.485 [117.773–145.874] | 3.899 [3.851–4.230] | 1 → 0 | 331 → 129 |
| Cold state with eviction | 149.384 [134.412–165.979] | 142.312 [125.391–146.207] | 684.646 [670.612–760.883] | 1 → 2 | 331 → 1416 |
| Hot stream catch-up | 132.745 [127.702–136.748] | 157.028 [140.271–184.465] | 1.004 [0.964–1.014] | 1 → 0 | 168 → 33 |

The warm state and stream reads avoided Redis script calls. At a cache size below the working set, each alternating read loaded the primary state and seeded the retained stream tail. It took more time and allocated more memory than a direct Redis read.

Step 7.7 passed local acceptance on 2026-12-05. The complete Linux library run reproduced all 1,531 baseline entries byte for byte, with 1,526 passes and five expected skips. The first run of the same frozen library exceeded the 400 ms wall-clock limit of the slow-presence scheduler test (440.712 ms). On the complete repeat the worst observed gap was 202.708 ms. The limit and the 302-file library snapshot were the same in both runs. The sorted source manifest SHA-256 was `626ada8b1f7a5b3bdcb0d53c0e99385368f8042b0e65328b765b6c2d17e1c8e9`. [Library baseline](../testing/baseline-library-tests.md)

## Step 7.8 results

Shared Poll retains its experimental status. The server exposes the pinned library's signed tracking, cached initial replies and per-key Fossil negotiation through namespace settings. A node retains up to 128 MiB of latest payloads across Shared Poll channels. Updates that cannot be retained remain available from the refresh proxy. The JavaScript and raw WebSocket tests check a warm track, suppression of equal versions, Fossil reconstruction and full-value fallback. [Wire and SDK regression](../../internal/app/shared_poll_latest_data_test.go) · [Payload budget](../../third_party/centrifuge/shared_poll_cache.go) · [Operator settings](../operations/shared-poll.md)

Shared Poll notification routing uses an independent Redis or NATS subscription on each enabled server. Each message selects locally tracked channel/key pairs for the existing refresh proxy. The two-node regression exercises duplicate, mixed and missing hints in a shared topic. Per-channel batching has independent time and size thresholds. The ordinary poll remains active through a notification interruption. [Two-node notifications](../../internal/app/shared_poll_notification_integration_test.go) · [Subscriber and bounded envelope](../../internal/app/shared_poll_notification.go)

The track path also rechecks versions after joining the delivery hub. A direct publish during the track reply can advance a key the client considered current. The regression injects this write at the reply boundary and requires the new version to arrive with either a retained value or a backend fetch. [Join regression](../../third_party/centrifuge/shared_poll_cache_test.go)

Adaptive Shared Poll workers vary their own effective interval with backend load. A deterministic two-batch test runs the real worker with Go's virtual clock, including dispatch spacing and handler waits. From a 100 ms base it observes successive periods of 200, 300, 225, 168.75, 126.5625, 100 and 100 ms. The callback override available to existing library clients retains precedence. [Adaptive worker test](../../third_party/centrifuge/shared_poll_adaptive_test.go)

### Notification latency and poll cost

Two WebSocket clients on separate nodes tracked the same keys. Each node used a 3 s periodic poll, a two-key batch limit and a 250 ms batching delay. In the race-enabled mounted run, Redis delivered the hinted values to both clients in 267.7 ms and NATS in 253.4 ms. A key whose hint was omitted reached both clients after 2.999 s on Redis and 2.995 s on NATS. Each node fetched two keys for the main channel and one for the other channel. A delayed duplicate fetched only that key and produced no repeat update. These are elapsed times from one local run. A separate stop/start of each broker on fixed loopback ports confirmed that the same running subscriber resumed receiving hints. On Redis Cluster 8.10.3 with three primaries and three replicas, a subscriber on one primary received the original JSON from an ordinary external PUBLISH on another primary. [Mounted scenario](../../internal/app/shared_poll_notification_integration_test.go)

The same small change to a quote value produced a 1,379-byte WebSocket JSON payload for a plain subscriber and 110 bytes for a Fossil subscriber. Under Protobuf the corresponding messages were 1,337 and 50 bytes. These sizes include the protocol push envelope and exclude WebSocket and transport framing. [Wire measurement and reconstruction](../../internal/app/shared_poll_latest_data_test.go)

The library microbenchmark compares one periodic scan of 1,000 current keys with a notification refresh for one current key. Both paths use one callback returning no changes. The 7.7 notification column measures the inherited library function. Step 7.8 makes that path reachable from an external publisher through the server. Five alternating 500 ms samples per revision used two Go execution threads on the same Apple M3 Pro with Go 1.27.4. The table shows medians and ranges. It excludes network transit and backend service time. [Benchmark](../../third_party/centrifuge/shared_poll_routing_bench_test.go)

| Path | 7.7 | 7.8 | Keys per call | 7.8 allocations |
|---|---:|---:|---:|---:|
| Periodic poll | 105.832 µs [104.570–106.250] | 107.339 µs [104.291–110.220] | 1,000 | 10 |
| Targeted refresh | 533.5 ns [529.0–566.5] | 516.0 ns [509.4–551.8] | 1 | 5 |

Reproduce the current measurement with `go -C third_party/centrifuge test -run '^$' -bench '^BenchmarkSharedPollKeyRouting$' -cpu=2 -benchtime=500ms -count=5 .`. For the 7.7 library at `02ec582`, copy the same benchmark into a temporary checkout and omit the final interval argument to its internal `runRefreshCycle` call. Retaining a replacement payload also copies its bytes. In a separate alternating-value refresh workload with a 4 KiB field, that ownership cost one additional allocation per update (4 to 5).

### Verification

The default configuration, generated documentation, JSON/YAML/TOML files, environment overrides and named pattern routes were exercised. An explicit namespace zero overrides a nonzero global batching default and remains visible in the admin configuration view. Production does not enable any of the four enhancements by default. [Configuration tests](../../internal/config/shared_poll_test.go)

```sh
go test -p=2 -count=1 ./...
go test -p=2 -race -count=1 ./internal/app ./internal/config ./internal/configtypes ./internal/configredact ./internal/client ./internal/pubsub ./internal/redisshard
go -C third_party/centrifuge test -race -run SharedPoll -count=3 .
TEST_CENTRIFUGE_JS_PACKAGE=/path/to/centrifuge-5.8.0/package go test -race -count=3 -run '^TestAppSharedPollLatestData' ./internal/app
CEDRAZEKA_TEST_REDIS_ADDR=127.0.0.1:6379 CEDRAZEKA_TEST_NATS_URL=nats://127.0.0.1:4222 go test -tags=integration -race -count=1 -run '^TestSharedPollNotificationsTwoNodes$' -v ./internal/app
go test -run '^$' -fuzz '^FuzzDecodeSharedPollNotification$' -fuzztime=30s -parallel=2 ./internal/app
go vet ./...
go -C third_party/centrifuge vet ./...
make lint
make vuln
make licenses-check
make library-test
```

Both inherited scenarios, CS-POLL-01 and CS-POLL-02, passed on Redis profile `r` with enhancements disabled, in differential and golden modes. The two runs used isolated stacks, a Linux arm64 server with SHA-256 `65af5a4266af4d5d2a4c0c97da2577c6b3d2cb3efb80669832592f707b740ce9` and the pinned OSS reference. All 517 production Go files and module manifests matched the build snapshot after execution. Each run used `go test -json -count=1 -timeout=5m -run '^TestCS_POLL_0[12]$' ./scenarios/` in `test/compat` with the appropriate `COMPAT_MODE`.

The root unit suite, server and library vet, race runs, project lint, license verification and vulnerability checks passed. The notification parser fuzz run completed 36,731 executions in 30 s. The pattern-routing and admin URL masking fuzz targets also passed 30 s each. A supplementary lint invocation including integration-tagged app tests found the two pre-existing unchecked cleanup errors in `internal/app/watch_config_test.go`. The stage's CI step uses the existing Redis and NATS services to run the two-node WebSocket regression.

Step 7.8 passed local acceptance on 2026-12-05. The Linux arm64 library gate reproduced the pinned inventory byte for byte with 1,526 passes and five expected skips. The full run used the final production library and a frozen test snapshot. A strengthened timer replacement assertion was also run five times under race on the final Linux sources. PRO-27.05 remains outside phase scope under ADR-0024. [Library baseline](../testing/baseline-library-tests.md) · [Scope decision](../architecture/adr/0024-undocumented-pro-scope.md)

## Step 7.9 results

Four timer workers share the periodic callbacks of opted-in clients. Tests cover cancellation before and during a batch, delayed callbacks, a slow presence store, expiry, missing pong and server shutdown. The experimental setting is disabled by default. A separate WebSocket setting hands one frame at a time to a short-lived goroutine. Pipelined subscribe/unsubscribe pairs on mounted JSON and Protobuf connections preserve both reply order and subscription state. The library suite also covers disconnection during a command, interleaved pushes and worker lifetime. [Timer tests](../../internal/app/client_timer_test.go) · [Server wiring and ordering](../../internal/app/websocket_runtime_test.go) · [Settings](../operations/connection-runtime.md)

The WebSocket cache charges the owned payload key, compressed wire buffer capacity and fixed per-entry overhead to the configured per-handler byte budget. The wire test sends identical data over negotiated and plain connections and both text and binary opcodes. It checks size eligibility, budget pressure, expiry and delivery over budget. [Implementation](../../third_party/centrifuge/websocket_frame_cache.go) · [Real WebSocket regression and broadcast benchmark](../../third_party/centrifuge/handler_websocket_test.go)

All eleven HTTP proxy constructors accept the HTTP/1.1 mode. Its caller reuses the parsed endpoint and applies the earlier deadline to both request and response. Tests exercise headers, TLS, fixed-length, chunked and gzip responses, status transforms, cancellation and reload. The 16 MiB limit is a Cedrazeka implementation choice. [Contract tests](../../internal/proxy/http_fast_test.go) · [Reload](../../internal/app/fast_http_proxy_test.go) · [KD-41](../compatibility/known-differences.md)

Allocation profiles on the 7.8 sources attributed 86.5% of sampled allocation bytes in the combined JSON history/legacy workload to a buffer clone, and 52.0% in unidirectional gRPC connect to materializing the input. The history handler now writes encoded JSON directly. The legacy handler encodes into its reply buffer. The gRPC codec reads a contiguous connect message in place and combines fragmented input in a pooled buffer. Tests cover raw JSON fields, escaping, non-ASCII text, legacy reply separators, malformed input, protobuf unknown fields, buffer ownership and binary pushes. The async consumer, JWT, API request and proxy codecs serve as controls. [HTTP byte comparisons](../../internal/api/codec_test.go) · [Protobuf parity and fuzzer](../../internal/unigrpc/codec_test.go)

### Connection measurements

On the Apple M3 Pro with Go 1.27.4, three six-second trials used 10,000 in-memory clients, four logical CPUs, one-second pings and a 500 ms pong timeout. Each client immediately answered a ping. CPU includes the in-process clients. The timing columns measure excess delay above the nominal ping interval. [Idle fleet benchmark](../../internal/app/client_timer_bench_test.go)

| Timer mode | Pings/s | Process CPU, % of one core (range) | Bytes / allocs per ping | Excess delay p95 / p99 |
|---|---:|---:|---:|---:|
| Default | 9,999 | 8.17 (7.53–8.44) | 147 / 1.01 | 5.59 / 15.43 ms |
| Batching | 9,975 | 6.12 (5.56–6.26) | 273 / 4.98 | 15.75 / 23.58 ms |

With 180 loopback WebSocket clients, three publishes per client and the default writer, read-loop offload reduced median idle stack use from 12,197 B/connection (12,015–12,379) to 8,010 B/connection in all three trials. Both modes retained two goroutines per client: the reader and the writer. The benchmark now verifies the writer-specific count. A single client issuing 3,000 sequential publish round trips took a median 61.3 µs inline and 65.8 µs with offload (30 and 31 allocations respectively). The 7.8 library control measured 58.1 and 77.2 µs. Host scheduling affected wall-clock spread. [Benchmarks](../../third_party/centrifuge/handler_websocket_test.go)

The broadcast fixture sent 300 copies of a roughly 1.2 KiB JSON publication to 100 real loopback clients with negotiated compression level 1. Each sample ended when all clients had read the publication. Three trials alternated revision order at two logical CPUs. The table shows median milliseconds per broadcast [min–max], median p99 and allocations across sender and receivers.

| Revision | Cache | ms/broadcast [range] | p99 ms | allocs/broadcast |
|---|---|---:|---:|---:|
| 7.8 library | Off | 1.490 [1.477–1.519] | 3.180 | 1,305 |
| 7.8 library | On | 1.276 [1.224–1.280] | 2.474 | 1,004 |
| 7.9 | Off | 1.398 [1.391–1.554] | 2.696 | 1,305 |
| 7.9 | On | 1.287 [1.255–1.367] | 2.498 | 1,005 |

Use the same `BenchmarkWsBroadcastCompressionCache` fixture on the base library for the comparison. The production server exposes the cache starting at 7.9.

```sh
go -C third_party/centrifuge test -run '^$' -bench '^BenchmarkWsBroadcastCompressionCache$/^compress_(no_cache|cache_same_msg)$' -benchtime=300x -benchmem -cpu=2 -count=3 .
go -C third_party/centrifuge test -run '^$' -bench '^BenchmarkWsCommandThroughput_(Inline|OffReadLoop)$' -benchtime=3000x -benchmem -cpu=2 -count=3 .
go -C third_party/centrifuge test -run '^$' -bench '^BenchmarkWsFootprint_DefaultBuffers_(Inline|OffReadLoop)$' -benchtime=180x -benchmem -cpu=2 -count=3 .
```

### HTTP and codec measurements

On the same host, five single-CPU loopback HTTP connect-proxy trials allocated 8,773 B in 96 allocations per call with the default client and 7,436 B in 91 allocations with the fast client. Median rates were 6,268 and 6,447 calls/s, respectively. Median p99 was 847 and 679 µs. A separate two-CPU series alternated standard/fast/fast/standard with 30,000 calls each. Process CPU was 2.56 and 3.09 s in the standard runs and 3.29 and 3.39 s in the fast runs. Concurrent verification affected latency. The repeatable benefit here was lower allocation volume. [HTTP benchmark](../../internal/proxy/http_fast_test.go)

The JSON and Protobuf benchmarks used Go 1.27.4, one logical CPU and five alternating 250 ms pairs against `58a41a9`. The affected codec paths at that commit matched the phase-entry sources. Values below are medians, with min–max wall time in brackets. JSON history returned 100 publications. The legacy encoder processed 16 replies, and the unidirectional gRPC connect carried 8 KiB. [JSON benchmarks](../../internal/api/codec_bench_test.go) · [gRPC benchmark](../../internal/unigrpc/codec_test.go)

| Operation | µs/op before [range] | µs/op after [range] | Sampled p99 µs, before → after | B/op, before → after | allocs/op, before → after |
|---|---:|---:|---:|---:|---:|
| HTTP API history | 43.01 [42.64–47.95] | 32.70 [32.56–34.98] | 134.2 → 62.2 | 32,809 → 49 | 2 → 2 |
| Legacy JSON replies | 9.57 [9.33–9.99] | 8.19 [7.93–8.55] | 65.9 → 43.5 | 10,496 → 5,376 | 17 → 1 |
| Contiguous gRPC connect | 4.55 [4.39–4.99] | 2.44 [2.29–2.62] | 80.5 → 39.4 | 18,172 → 8,700 | 11 → 10 |
| Fragmented gRPC connect | 4.51 [4.44–5.35] | 2.75 [2.58–3.05] | 89.5 → 40.5 | 18,172 → 8,701 | 11 → 10 |

Two fixed-work ABBA trials per revision measured process CPU per operation. In table order it changed from 44.33 to 32.67, 9.57 to 8.17, 4.11 to 3.03 and 4.05 to 3.04 µs. The unchanged JSON publish, proxy RPC, consumer envelope and JWT decode controls varied by less than 5% in median wall time. The codec benchmarks exclude network transport.

```sh
go test ./internal/app -run '^$' -bench '^BenchmarkClientPeriodicEventsIdleFleet$' -benchmem -benchtime=6s -count=3 -cpu=4
go test ./internal/proxy -run '^$' -bench '^BenchmarkHTTPConnectProxyClient$' -benchmem -benchtime=1s -count=5 -cpu=1
go test ./internal/api -run '^$' -bench '^BenchmarkJSONCodecs$' -benchmem -benchtime=250ms -count=5 -cpu=1
go test ./internal/unigrpc -run '^$' -bench '^BenchmarkUniGRPCConnectDecode$' -benchmem -benchtime=250ms -count=5 -cpu=1
```

### Verification

```sh
go test -p=2 -count=1 ./...
go test -p=2 -race -count=1 ./internal/app ./internal/config ./internal/configtypes ./internal/api ./internal/proxy ./internal/unigrpc
go -C third_party/centrifuge test -race -run 'Test(WsBroadcastCompressionCache|ProcessCommandsOffReadLoop)' -count=1 .
go test ./internal/config -run '^$' -fuzz '^FuzzChannelPatternRouting$' -fuzztime=30s -parallel=2
go test ./internal/unigrpc -run '^$' -fuzz '^FuzzUniGRPCConnectDecode$' -fuzztime=30s -parallel=2
go vet -p=2 ./...
go -C third_party/centrifuge vet -p=2 ./...
make lint
make vuln
make licenses-check
make library-test
```

The root tests, six-package race suite, server and fork vet, root and compatibility-module lint, fork diff lint, vulnerability and license checks passed. The configuration fuzzer ran 142,382 inputs, and the gRPC decoder comparison ran 375,490. The isolated Linux arm64 library gate reproduced all 1,531 baseline outcomes with 1,526 passes and five expected skips. The full gate used the final production library and regression tests. Subsequent library edits only adjusted benchmark measurement and the writer-specific goroutine check. [Pinned library inventory](../testing/baseline-library-tests.md)

The frozen Linux arm64 binary had SHA-256 `63f11687485aae8f8059514a0d5bc4a9b9840f7365e421d821de80e09ae17889`. All 520 production Go files and module manifests matched after the runs. The reference was the pinned v6.10.3 image. The test binary ran against separate Docker networks and backends for each side. The selected scenarios exercised proxy and API requests, JWT connect, history, shared poll, map proxy, unidirectional gRPC, HTTP/2 WebSocket and consumer dispatch. Profile guards account for the skips. [Compatibility harness](../testing/compatibility-suite.md)

| Stage 7.9 configuration | Differential pass / skip | Golden pass / skip |
|---|---:|---:|
| Memory, default | 23 / 14 | 23 / 14 |
| Memory, runtime options enabled | 23 / 14 | 23 / 14 |
| Redis, default | 21 / 16 | 21 / 16 |
| Redis optional consumer, default | 1 / 36 | 1 / 36 |
| PostgreSQL, runtime options enabled | 15 / 22 | 15 / 22 |

The enabled profiles used the three connection settings, compression with a 1 MiB prepared-frame budget and `http.use_fast_client` on HTTP proxy fixtures on the Cedrazeka side. The control profiles used the original configurations. Reproduce the selected groups from `test/compat` in each mode with the isolated profile's endpoints and Compose project.

```sh
go test -json -count=1 -timeout=15m -run '^TestCS_(API|HIST|PROXY|PROTO|POLL)_|^TestCS_(TRANS_(02|03|07|08)|REC_06|MAP_02|CONS_01|AUTH_01)$' ./scenarios/
```

Step 7.9 passed local acceptance on 2026-12-05.

## Phase 7 local acceptance

The phase-entry loopback control ran again at `feb7ef6` and on the completed phase sources. Three paired trials alternated revision order. Each trial used four clients with one outstanding memory-broker publish each, two warm-up windows and 16,384 timed acknowledgements plus subscriber deliveries. The host was an Apple M3 Pro with Go 1.27.4, four logical CPUs and a disposable ClickHouse 25.8.33.6 instance. Exporters and opt-in runtime settings were disabled. All six trials accounted for 18,432 publications including warm-up, with zero drops. [Control scenario](../../internal/app/observability_traffic_integration_test.go) · [Earlier phase-entry results](phase-6.md#realtime-traffic-with-both-exporters-under-load)

| Revision | Median publishes/s [range] | Median p50 / p95 / p99 µs | Bytes / allocs per publish |
|---|---:|---:|---:|
| Phase 6 | 43,031 [39,161–52,159] | 84 / 159 / 221 | 3,191 / 30.02 |
| Phase 7 | 39,858 [38,092–43,875] | 88 / 179 / 293 | 3,197 / 30.06 |

The phase-wide default control measured 7.4% lower median throughput and a 72 µs higher median p99. The throughput ranges overlap on this shared host. Reproduce with the pinned local ClickHouse fixture, `CEDRAZEKA_OBSERVABILITY_MEASURE_TRAFFIC=1 GOMAXPROCS=4 go test -tags=integration -run '^TestObservabilityExitTraffic$/^disabled$' -v -count=3 ./internal/app`. The stage-specific measurements above show which workloads benefit from each option.

Remote merge verified. Phase head `e3a0a36` reached `main` in merge commit `46ec0a6` with an identical Git tree. Phase 7 is closed. [Pull request #15](https://github.com/xantos008/centrifunahuy-na-go/pull/15)

### Publishing follow-up

The four clients in the phase-entry test each subscribe to a separate room, publish a small JSON object and wait for both their own acknowledgement and the matching push before issuing the next command. This measures a complete WebSocket round trip with one recipient per publish. Phase 7 enables broker publication grouping by default on Memory and Redis. The namespace opt-out provides a control for the cost of this feature. [Client and receipt checks](../../internal/app/observability_exit_integration_test.go) · [Grouping semantics](../operations/message-batching.md#grouped-writes-to-the-broker)

On the same Apple M3 Pro with Go 1.27.4 and `GOMAXPROCS=4`, each round ran the Phase 6 default, the Phase 7 default and Phase 7 with `publication_grouping_disabled: true` in the `room` namespace. The harness checked the effective setting for each test channel in the third configuration. All six run orders were used twice after two excluded warm-up rounds. The exploratory limits chosen before these runs were a 5% throughput loss and a 10% p99 increase against Phase 6. Changes below are medians of within-round percentage changes. The intervals extend from the third to the tenth ordered change among 12 pairs, giving 96.1% marginal coverage for the median under independent rounds.

The first repeat used the original 16,384 timed publications per run. Host CPU was 87–100% busy across the 36 measured runs. The Phase 7 default changed throughput by −0.6% [−8.9%, +11.5%] and p99 by −4.3% [−23.0%, +14.3%]. Both intervals crossed their respective limits. Turning off grouping brought allocations back from 3,197.5 to 3,191.4 B/publish, close to the Phase 6 control of 3,191.1. All clients observed every expected acknowledgement and delivery.

The extended run increased `operationsPerWorker` from 4,096 to 65,536 on all three configurations. The 36 measured runs verified 9,437,184 timed publications. The median paired change for the Phase 7 default was +0.22% [−2.91%, +2.49%] for throughput and +1.11% [−2.32%, +5.34%] for p99. Both intervals met the exploratory limits. Each revision had the higher throughput in six of the twelve pairs. These results supersede the three-run estimate for this workload on this shared host. [Individual measurements](../../misc/benchmarking/results/phase-7-ws.csv)

| WebSocket configuration | Publishes/s | p50 / p95 / p99, µs | Bytes / allocs per publish |
|---|---:|---:|---:|
| Phase 6 | 54,027 | 62.4 / 137.2 / 192.1 | 3,190.4 / 30.02 |
| Phase 7 | 53,551 | 62.4 / 140.3 / 196.3 | 3,195.6 / 30.05 |
| Phase 7, grouping disabled for `room` | 54,754 | 61.7 / 136.5 / 195.7 | 3,190.5 / 30.02 |

These are per-configuration medians. Within the Phase 7 pairs, disabling grouping changed throughput by +1.21% [−2.10%, +3.71%] and p99 by −0.30% [−7.75%, +1.43%]. The repeatable effect was a saving of about 5 B/publish. Host-wide CPU was 70–91% busy during the complete test processes, including client, server and other host activity.

To reproduce, archive `feb7ef6` and `e3a0a36` separately. Use the same [traffic harness](../../internal/app/observability_traffic_integration_test.go) in each source tree and set the desired operation count before building. For the third build, set `cfg.Channel.Namespaces[0].PublicationGroupingDisabled = true` just after `observabilityExitConfig` and verify the node's grouping resolver on each test channel before warm-up. Build once per configuration with `go test -c -tags=integration -o /path/to/variant.test ./internal/app`. From each tree's `internal/app`, run its binary with the disposable loopback ClickHouse DSN in `CEDRAZEKA_ANALYTICS_TEST_CLICKHOUSE`, `GOMAXPROCS=4`, `CEDRAZEKA_OBSERVABILITY_MEASURE_TRAFFIC=1` and `-test.v -test.count=1 -test.run '^TestObservabilityExitTraffic$/^disabled$'`. Require the completion and accounting lines in every run.

#### Fixed-rate Redis broadcast

The HTTP driver scheduled 100 `/api/broadcast` requests per second independently of outstanding replies. Each request carried the same 256-byte JSON value into 1,000 distinct channels on standalone Redis 8.4.0 over loopback TCP, with empty history and zero subscribers. The six pairs alternated revision order. Each run used a fresh native arm64 Cedrazeka process and the same Redis fixture, with two seconds of warm-up and six timed seconds. The driver checked every per-channel result. CPU is process CPU time per wall second, measured separately for Cedrazeka and Redis. HTTP latency runs from request dispatch until the driver reads the complete response. The run records also include latency from the scheduled send time.

| Default configuration | Cedrazeka CPU, cores | Redis CPU, cores | HTTP p50, ms | HTTP p99, ms | Acknowledged publications/s, including drain |
|---|---:|---:|---:|---:|---:|
| Phase 6 | 0.708 | 0.183 | 2.935 | 7.161 | 99,943 |
| Phase 7 | 0.277 | 0.182 | 4.159 | 7.340 | 99,923 |

These are medians for each revision. In the individual pairs Phase 7 used 59–68% less server CPU and took 24–57% longer at p50. Each run acknowledged all 600,000 publications with zero errors and zero skipped requests. The last request was scheduled at the end of the six-second window and completed during drain. Each Redis `PUBLISH` command counter advanced by 600,002, including non-workload traffic.

The pinned Centrifugo guide reports 0.88 to 0.15 server cores and 2.0 to 1.6 ms p50 for OSS and PRO on this workload shape. The v6.9.7 release describes a separate comparison between PRO versions on Linux. For individual Redis publishes with history at 50,000/s, that comparison reduced server CPU while raising p50 from 0.34 to 0.42 ms. The local four-client WebSocket control includes receipt by a subscriber and has a different stopping condition. [PRO publishing benchmarks](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/performance.md#faster-publishing) · [v6.9.7 measurements](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.9.7)

#### Redis pipeline experiment

The Phase 7 default splits this broadcast into 16 successive Redis pipelines of at most 64 commands. A trial build raised the limit inside `Node.publishRun` and `redisPublicationBatchLimit` to 256, giving four pipelines for the same 1,000 channels. The automatic queue for independent single publishes retained its limit of 64. Eight blocks ran four native binaries with two seconds of warm-up and six timed seconds per binary. Each binary occupied each position twice. Cedrazeka and the official OSS reference were built with Go 1.27.4 and `CGO_ENABLED=0 go build`, using four logical CPUs for servers and two for the driver. [Node grouping](../../third_party/centrifuge/publication_grouping.go) · [Redis pipeline implementation](../../third_party/centrifuge/broker_redis_grouping.go) · [OSS v6.10.3 source](https://github.com/centrifugal/centrifugo/tree/4b6d86e23452a6fa1bd424ffe4526862efae85b8)

| Server | Server CPU, cores | Redis CPU, cores | HTTP p50, ms | HTTP p99, ms |
|---|---:|---:|---:|---:|
| Phase 6 | 0.668 | 0.170 | 2.747 | 5.787 |
| Phase 7 default | 0.212 | 0.137 | 3.387 | 5.732 |
| Phase 7 trial, 256 commands | 0.207 | 0.135 | 2.675 | 4.658 |
| Centrifugo OSS v6.10.3 | 0.656 | 0.168 | 2.739 | 4.791 |

The experimental build improved p50 and p99 over the Phase 7 default in all eight blocks. Median within-block improvements were 21.3% for p50 and 9.1% for p99. Its median latencies were close to the OSS reference at about one third of the reference server CPU. Its p50 relative to Phase 6 varied from 31% faster to 24% slower across blocks. All 32 runs validated all 600,000 publications with zero errors and zero skipped requests. The CSV includes all runs, including an 84.6 ms Phase 6 p99. [Per-run Redis measurements](../../misc/benchmarking/results/phase-7-redis.csv)

A separate 30-second CPU profile on the Phase 7 default verified three million publications. Of 7.86 seconds of sampled CPU, 1.68 seconds were on the Redis client's background write path and 0.15 seconds on the HTTP broadcast response encoder, inclusive of their callees. CPU samples exclude time blocked waiting for replies. The controlled change to pipeline length supplied the latency comparison.

Keep the default grouping on the evidence from the single-publish control. For large explicit broadcasts of small values on standalone Redis, the next implementation to qualify is a larger pipeline with both a byte limit and a command limit. Measure large payloads, history writes, Cluster routing and subscriber delivery before choosing a general default. The 256-command trial measures the small-message case and has no operator configuration key. All measurements of the commercial edition cited above come from its publisher.

#### Idle WebSocket comparison

The upstream idle-connection figure comes from 200,000 real WebSockets with one ping per 25 seconds. Timer batching alone reduced server CPU from 0.94 to 0.41 cores. The 10.9 KB RSS/connection figure combines timer batching, timer-based writes with a 100 ms delay, read-loop offload, a write buffer pool and a 1,024-byte read buffer. The separate million-connection result used that tuned configuration. Cedrazeka's timer experiment above measured 10,000 in-process clients with one-second pings and included the clients' CPU. [Upstream configurations and trade-offs](https://centrifugal.dev/blog/2026/08/17/tuning-idle-connections) · [Cedrazeka connection measurements](#connection-measurements)

#### Bounded standalone Redis broadcast

The production change applies to the server API's explicit multi-channel broadcast on one standalone Redis shard. A plain publication has neither active history nor an idempotency key. A change of broker, a disabled namespace or a history write separates runs. A pipeline has both a command count limit and a 1 MiB RESP request budget. A single publication larger than that budget travels on its own. [Operator settings](../operations/message-batching.md#grouped-writes-to-the-broker) · [Request and delivery tests](../../third_party/centrifuge/broker_redis_broadcast_test.go)

The first candidate used a 128 KiB budget. At 16 KiB per value, a pipeline held seven publications. Across four alternating pairs at 30,000 publications/s, its median p50 rose from 12.71 to 20.81 ms and p99 from 20.45 to 79.45 ms against Phase 7. The 1 MiB budget fits about 63 such publications per pipeline. Both budgets count the channel, serialized publication and RESP framing. [Fixed-rate driver and reproduction instructions](../../misc/benchmarking/readme.md#fixed-rate-redis-broadcast)

With the 1 MiB budget fixed, four alternating pairs compared ceilings of 256 and 1,024 commands for 256-byte publications. Raising the ceiling let all 1,000 destinations travel in one Redis submission. Median within-pair changes were −6.8% server CPU and −6.4% p99. All four p99 comparisons favored 1,024. The p50 changed in both directions. The production ceiling is 1,024. [Command-limit trials](../../misc/benchmarking/results/publishing-follow-up-command-cap.csv) · [Rejected 128 KiB trials](../../misc/benchmarking/results/publishing-follow-up-128kib.csv)

The publisher enables grouping by default on Redis and Memory. Multi-channel broadcasts start immediately, and a broadcast avoids starting one goroutine per destination. The namespace grouping delay applies to individual publications. [PRO grouping settings](https://centrifugal.dev/docs/pro/server_api_enhancements#grouped-publications)

The external benchmark reports the median of three alternating OSS/PRO measurements for each fixed offered load. At 100,000 publications/s without history the PRO/OSS ratios are 0.170 for server CPU and 0.800 for p50. With history at 30,000/s they are 0.200 and 0.755 respectively. A ratio below one is better for each metric. The local controls use the pinned Centrifugo OSS v6.10.3, the same payload size, destination count and offered rates. CPU generation, OS, Redis configuration and load generator can all change the ratios. The publisher supplies no p99 for these rows. [Published measurements](https://centrifugal.dev/docs/pro/performance#faster-publishing)

The four-way controls used an Apple M3 Pro on macOS, with Go 1.27.4 arm64 for the servers and load generator. The installed Redis 8.4.0 executable was x86_64 under Rosetta. The machine was shared. Project test and build jobs ran outside the timed blocks. Each trial started a fresh server and Redis. Two warm-up seconds preceded six timed seconds and drain. No application subscribers were attached. HTTP p50 and p99 measure the complete API acknowledgement, including all 1,000 per-channel results. Every server and driver digest is recorded with its run. [Individual Redis runs](../../misc/benchmarking/results/publishing-follow-up-redis.csv)

| 256 B, no history, 100,000 publications/s | Server cores | Redis cores | HTTP p50 / p99, ms | Server B / allocations per publication |
|---|---:|---:|---:|---:|
| Phase 6 | 0.884 | 0.239 | 3.74 / 8.61 | 898 / 9.09 |
| Phase 7 | 0.303 | 0.198 | 4.69 / 7.98 | 1,221 / 6.25 |
| Bounded broadcast | 0.273 | 0.217 | 4.06 / 6.88 | 931 / 5.07 |
| Centrifugo OSS v6.10.3 | 0.932 | 0.256 | 3.88 / 9.28 | 897 / 9.09 |

All 19.2 million timed publications were acknowledged in these 32 runs. The median within-block changes against Phase 7 were −12.8% server CPU, −14.1% p50 and −10.4% p99. Compared with OSS, the bounded implementation used 29.8% of its server CPU, had 5.5% longer p50 and 26.1% shorter p99. Its p99 was lower in all eight blocks. The medians in the table are calculated per server, whereas paired percentages compare two results from each block.

| 256 B, Redis stream history, 30,000 publications/s | Server cores | Redis cores | HTTP p50 / p99, ms | Server B / allocations per publication |
|---|---:|---:|---:|---:|
| Phase 6 | 0.214 | 0.465 | 16.06 / 31.77 | 1,196 / 17.11 |
| Phase 7 | 0.185 | 0.801 | 30.71 / 59.68 | 1,750 / 16.26 |
| Bounded broadcast | 0.184 | 0.797 | 30.62 / 67.92 | 1,751 / 16.26 |
| Centrifugo OSS v6.10.3 | 0.201 | 0.455 | 15.86 / 22.91 | 1,208 / 17.09 |

The four history blocks confirmed a Phase 7 latency regression relative to Phase 6. The bounded plain-broadcast change retains this path. All 2.88 million timed publications returned a position, and the fixture checked the Redis history-write count. Against OSS, the within-block median CPU ratio was 0.915, Redis CPU was 1.779 and p50 was 1.953. The table shows a different workload from the WebSocket client receipt checks.

The grouped history path sends the 5,109-byte stream Lua program in each `EVAL` command, about 153 MB/s of script text alone at 30,000 publications/s. Sending the source keeps command order when Redis evicts its script cache. In an exploratory two-pair trial, a single invocation that called the existing history function for multiple destinations lowered median latency in both pairs, from roughly 33 to 19–20 ms. Tail latency changed in opposite directions. A grouped script changes how Redis checks keys across destinations and how long other requests wait for the script. Production continues to use per-publication scripts. [Exploratory history measurements](../../misc/benchmarking/results/publishing-follow-up-history-trial.csv) · [Pipeline construction](../../third_party/centrifuge/broker_redis_grouping.go) · [Stream script source](../../third_party/centrifuge/broker_redis_scripts.go)

| Fixed-rate payload control | Phase 7 → bounded server cores | HTTP p50, ms | HTTP p99, ms | Server B / allocations per publication |
|---|---:|---:|---:|---:|
| 4 KiB, 50,000/s | 0.297 → 0.362 | 7.74 → 7.28 | 12.49 → 10.58 | 5,837 / 6.27 → 5,552 / 5.11 |
| 16 KiB, 30,000/s | 0.391 → 0.376 | 12.60 → 12.49 | 29.78 → 26.21 | 19,478 / 6.31 → 19,192 / 5.18 |

At 4 KiB all four pairs favored the bounded path on p99, but three of four used more server CPU (median paired change +23.3%). At 16 KiB the paired median p50 difference was +0.2%, with three pairs within 2% and one 32% slower. All four pairs allocated fewer objects. End-of-run process RSS medians at 4 KiB were 90.1 and 94.6 MiB, and at 16 KiB they were 81.0 and 82.3 MiB. These are endpoint samples.

A six-pair experiment at 4 KiB closed a pipeline after 64 entries when its average command exceeded 1 KiB. Compared with the production choice, this reduced median paired server CPU by 14.2%, increased median paired p99 by 21.3%, and used more Redis CPU (median 0.259 vs 0.215 cores). In six additional pairs against Phase 7 the trial changed median paired server CPU by +0.7% and p99 by +8.7%. The production choice favors shorter acknowledgement tails at this payload size. [Payload-specific pipeline trials](../../misc/benchmarking/results/publishing-follow-up-4k-pipeline.csv)

For the original four-client WebSocket workload, twelve alternating Phase 7 / bounded pairs checked 6,291,456 timed publications with both acknowledgement and matching delivery. The median paired throughput change was +0.63% (96.1% sign interval −2.83% to +4.32%). The p99 change was −0.94% (−4.12% to +8.86%). Both met the predeclared limits of −5% throughput and +10% p99 for this workload. Allocation medians were 3,196 B and 30.05 allocations per publication on both builds. [WebSocket runs, including warm-ups](../../misc/benchmarking/results/publishing-follow-up-ws.csv)

Separate 30-second profiles at 100,000 plain publications/s captured 7.73 s of sampled CPU on Phase 7 and 6.43 s on the bounded build. The Redis client's background write path accounted for 1.57 s and 0.89 s respectively, including callees. Both runs acknowledged three million publications.

A separate six-pair control for each 256-byte workload replaced the translated Redis executable with a native arm64 build of the same upstream 8.4.0 release. The candidate, OSS and driver binaries stayed identical to the four-way trials. All 9.36 million timed publications were acknowledged. [Native build and reproduction](../../misc/benchmarking/readme.md#fixed-rate-redis-broadcast) · [Native Redis observations](../../misc/benchmarking/results/publishing-follow-up-redis-arm64.csv)

| Native Redis on Apple M3 Pro | Server cores, Cedrazeka / OSS | Redis cores, Cedrazeka / OSS | HTTP p50, ms, Cedrazeka / OSS | HTTP p99, ms, Cedrazeka / OSS |
|---|---:|---:|---:|---:|
| 100,000/s, plain | 0.210 / 0.669 | 0.101 / 0.117 | 2.67 / 2.55 | 3.65 / 4.96 |
| 30,000/s, history | 0.264 / 0.212 | 0.617 / 0.299 | 23.13 / 10.58 | 33.80 / 13.69 |

Relative to local OSS, the native plain-broadcast paired ratios were 0.315 for server CPU, 1.058 for p50 and 0.736 for p99. With history they were 1.248, 2.185 and 2.418. Both server CPU and p50 fall short of the published relative PRO improvements on each workload. Absolute timings also vary between the two local Redis builds and host conditions. PRO parity remains unverified.

The measurements used production source `b4d814f` and server binary SHA-256 `b7bca64936c9…`. The pinned full Linux library inventory matched all 1,531 entries, including 1,526 passes and five expected skips. The final implementation passed the full root Go suite, the server API race tests, root and fork vet and lint, the license inventory and vulnerability scan. The Redis parser fuzzer ran 514,702 cases. Three focused race repetitions exercised command and byte bounds, oversized messages, result indexes, the queued singles limit, subscriber delivery and history. Tests used standalone Redis and Valkey, regular and sharded Redis Cluster, Valkey Cluster and Sentinel. Separate cross-node wire checks covered the Memory API and standalone and Cluster Redis against pinned OSS responses, including a 1,030-channel request.

#### Standalone Redis stream history broadcast

The comparison starts at `f93ea9a`, the merge of PR #16. At that revision a 1,000-destination history broadcast sent the stream Lua program to Redis 1,000 times. The new implementation sends it once per bounded group and invokes the same history function for each destination. It preserves the input order, history offset, epoch and suppression result. The script captures each item's error in its own reply. A top-level Redis permission rejection can occur before any writes when individually permitted key sets do not fit a single ACL selector. In that case the server executes the original per-item commands in order. Other group-level errors are returned without replay. [Operator behavior](../operations/message-batching.md#grouped-writes-to-the-broker) · [Redis caller](../../third_party/centrifuge/internal/redis_lua/broker_history_broadcast.lua)

Four alternating pairs on native Redis compared allocating the history key and argument slices per destination with reusing them inside the group. With 30,000 publications/s, the latter used 14.13 allocations and 1,500 bytes per destination, down from 16.13 and 1,712 bytes. It reduced HTTP p99 in all four pairs and p50 in three. The final binary built directly from the selected source matched the trial executable byte for byte (SHA-256 `3296584fc3a643e226a8ccac0c5563846bf7310c8ec9496a49eaf27a705437c0`). [Paired allocation and latency measurements](../../misc/benchmarking/results/publishing-history-scratch-redis-arm64.csv)

The four-way comparison used a native arm64 Redis 8.4.0 on an Apple M3 Pro. Each HTTP broadcast carried a 256-byte payload to 1,000 channels with zero subscribers. Each build ran once in each position over four blocks, with two seconds of warm-up and six timed seconds per run. With history enabled, each channel kept up to 20 items for 60 seconds. All 2.88 million timed positions were acknowledged and every trial executed the expected 240,000 Redis stream writes including warm-up. CPU is process CPU time per wall second. HTTP latency measures a complete broadcast acknowledgement. [Conditions and reproduction](../../misc/benchmarking/readme.md#fixed-rate-redis-broadcast) · [Raw four-way trials](../../misc/benchmarking/results/publishing-history-follow-up-redis-arm64.csv)

| 30,000 publications/s with history | Server CPU, cores | Redis CPU, cores | HTTP p50, ms | HTTP p99, ms | Bytes / allocations per publication |
|---|---:|---:|---:|---:|---:|
| Phase 6 | 0.213 | 0.292 | 10.42 | 15.25 | 1,191 / 17.09 |
| Before (`f93ea9a`) | 0.268 | 0.621 | 23.27 | 37.61 | 1,755 / 16.26 |
| Grouped history | 0.076 | 0.239 | 10.48 | 13.36 | 1,477 / 14.11 |
| Centrifugo OSS v6.10.3 | 0.206 | 0.290 | 10.41 | 12.98 | 1,209 / 17.09 |

Relative to `f93ea9a`, the median within-block changes were −72.1% server CPU, −61.3% Redis CPU, −54.9% p50 and −63.5% p99. All four blocks improved on every measure. The p50 gap of the previous history implementation against Phase 6 closed to +0.6% in the paired trials. Relative to local OSS, the grouped build used 0.362 times the server CPU and 0.822 times the Redis CPU, with p50 at 1.005 times OSS and p99 at 1.000. The vendor reports server CPU at 0.200 and p50 at 0.755 times its own OSS control. The local build therefore falls short of both published history improvements. [Upstream workload and figures](https://centrifugal.dev/docs/pro/performance#faster-publishing)

The control without history ran at 100,000 publications/s. All 9.60 million timed publications were acknowledged. Against `f93ea9a`, median paired changes were −0.4% server CPU, +0.3% p50 and +0.9% p99, with changes in both directions across runs. Relative to local OSS, the selected build used 0.303 times the server CPU, with p50 at 1.023 times OSS and p99 at 0.776. The published PRO ratios for this workload are 0.170 for server CPU and 0.800 for p50. These four-block controls describe fixed-rate broadcast on this host. The earlier four-client WebSocket experiment separately measured acknowledgement and subscriber delivery. [Four-way controls](../../misc/benchmarking/results/publishing-history-follow-up-redis-arm64.csv) · [WebSocket pairs](../../misc/benchmarking/results/phase-7-ws.csv)

A separate 30-second history profile acknowledged 900,000 publications at the same fixed rate. Of the 1.95 seconds of sampled server CPU, 0.57 seconds were in the runtime's thread wake-up primitive and 0.37 seconds were in the Redis client's background writer including callees. The selected implementation waits for each bounded group before sending the next. A follow-up experiment could pipeline a small number of those groups and measure CPU, p50, and tail latency under competing clients. Any such change must preserve order for repeated channels when a pre-execution permission error requires individual writes.

#### Redis broadcast encoding and API replies

Starting at `81f873b` (PRs #17 and #18 merged), a broadcast can reuse the immutable serialized publication when destinations receive the same input buffer, timestamp and wire flags. The Redis history caller sends common arguments once per homogeneous group and keeps a separate epoch candidate for every destination. Mixed groups carry all arguments. The API stores per-channel responses and successful results in contiguous slices with a distinct address for each entry. [Broker encoder](../../third_party/centrifuge/broker_redis_grouping.go) · [History caller](../../third_party/centrifuge/broker_redis_history_broadcast.go) · [API response ownership test](../../internal/api/publication_grouping_test.go)

The production comparison used the same Apple M3 Pro, native Redis 8.4.0, Go 1.27.4 and fixed-rate HTTP driver as the preceding native tests. It alternated four binaries across eight blocks per 256-byte workload. Each binary occupied each position twice. Each fresh process had two seconds of warm-up and six timed seconds. One request published to 1,000 channels with zero subscribers. The driver read every destination's acknowledgement and checked nonzero offsets and epochs where history was enabled. CPU is process CPU time per wall second. The latency percentiles describe one complete HTTP broadcast. [Reproduction](../../misc/benchmarking/readme.md#fixed-rate-redis-broadcast)

| 256 B, 30,000 publications/s with history | Server CPU, cores | Redis CPU, cores | HTTP p50 / p99, ms | Server bytes / allocations per publication |
|---|---:|---:|---:|---:|
| Merged main (`81f873b`) | 0.078 | 0.241 | 10.49 / 18.18 | 1,479 / 14.11 |
| Shared encoding and contiguous replies | 0.065 | 0.215 | 9.28 / 16.17 | 1,133 / 9.13 |
| Phase 6 | 0.225 | 0.295 | 10.50 / 19.87 | 1,192 / 17.10 |
| Centrifugo OSS v6.10.3 | 0.218 | 0.294 | 10.47 / 19.28 | 1,208 / 17.10 |

Across the eight pairs with `81f873b`, median server CPU fell 16.0%, Redis CPU fell 10.6%, and p50 fell 11.2%. All eight pairs improved on each of those metrics. The paired median p99 fell 11.3%, with seven pairs improving. Relative to the local OSS control, server CPU was 0.293 and p50 was 0.890 times OSS. PRO reports 0.200 and 0.755 respectively against its own OSS control. Each of the 32 trials acknowledged all 180,000 timed destinations and performed 240,000 Redis stream writes including warm-up. [Per-trial data](../../misc/benchmarking/results/publishing-broadcast-cost-redis-arm64.csv) · [Publisher's comparison](https://centrifugal.dev/docs/pro/performance#faster-publishing)

| 256 B, 100,000 publications/s without history | Server CPU, cores | Redis CPU, cores | HTTP p50 / p99, ms | Server bytes / allocations per publication |
|---|---:|---:|---:|---:|
| Merged main (`81f873b`) | 0.201 | 0.097 | 2.65 / 4.02 | 932 / 5.07 |
| Shared encoding and contiguous replies | 0.176 | 0.096 | 2.47 / 3.92 | 637 / 2.08 |
| Phase 6 | 0.650 | 0.112 | 2.47 / 5.36 | 897 / 9.09 |
| Centrifugo OSS v6.10.3 | 0.672 | 0.116 | 2.56 / 5.55 | 896 / 9.09 |

Without history, server CPU fell 12.0% relative to merged main and improved in all eight pairs. The median paired p50 fell 7.1% and p99 fell 9.4%, with six pairs improving on each percentile. Redis CPU moved in both directions. Relative to local OSS, server CPU was 0.269 and p50 was 0.990 times OSS. PRO reports 0.170 and 0.800 respectively. Across these 32 trials, all 19.20 million timed destinations returned successful acknowledgements. The tables show medians per binary. Ratios compare the candidate and reference within each block before taking the median. [Per-trial data](../../misc/benchmarking/results/publishing-broadcast-cost-redis-arm64.csv)

| No-history payload control | Server cores, main → candidate | Redis cores, main → candidate | HTTP p50, ms | HTTP p99, ms | Server bytes per publication |
|---|---:|---:|---:|---:|---:|
| 4 KiB, 50,000 publications/s | 0.258 → 0.199 | 0.253 → 0.254 | 6.91 → 6.65 | 9.34 → 9.30 | 5,544 → 673 |
| 16 KiB, 30,000 publications/s | 0.364 → 0.233 | 0.242 → 0.233 | 12.70 → 11.18 | 16.92 → 14.56 | 19,193 → 897 |

All four pairs at each size reduced server CPU, allocation bytes and p50. At 4 KiB, Redis CPU rose about 1% in every pair and p99 moved in both directions. At 16 KiB the paired median p99 fell 16.5% and Redis CPU fell 4.1%. The four workloads together acknowledged all 28.80 million timed publications across 80 runs with zero errors and drops. [Raw measurements](../../misc/benchmarking/results/publishing-broadcast-cost-redis-arm64.csv)

**Redis contention.** A separate experiment changed the history group limit from 128 to 256 on the selected source. Four alternating pairs used the 30,000/s workload and a second persistent Redis connection sending 200 PINGs/s. The probe counted every scheduled slot during the six-second measurement. All 9,600 PINGs returned, and all 1.44 million timed publications were acknowledged. With 256 destinations, paired broadcast p50 fell 6.0% and server CPU fell 13.2%. PING p99 increased in every pair, from a median of 0.99 ms to 1.77 ms (+77.3% paired). Cedrazeka retains the 128-destination limit to bound how long another client waits for a Redis script. [Eight observations](../../misc/benchmarking/results/publishing-history-contention-redis-arm64.csv)

**Plain PUBLISH experiment.** An exploratory Lua caller sent one common payload and its destinations to Redis, then called PUBLISH for each channel inside the script. In four alternating pairs at 100,000/s, this reduced server CPU by a further 29.5% and p50 by 10.9% relative to the selected implementation. In a separate four-pair test with the 200 PING/s probe, PING p99 increased in every pair (+17.7% paired), with one missed probe slot on the script build. All 9.6 million timed publications across both tests were acknowledged. The selected implementation uses the native PUBLISH pipeline. [Plain-script experiments](../../misc/benchmarking/results/publishing-plain-script-trial-redis-arm64.csv)

A separate 30-second CPU profile on the selected plain-broadcast build completed 3 million publications at 100,000/s. Of 4.68 seconds of sampled server CPU, the Redis client's background writer accounted for 0.71 seconds including callees, writing the HTTP JSON response accounted for 0.55 seconds, and the runtime thread wake-up primitive accounted for 1.07 seconds. Network writes and goroutine scheduling remain visible after reducing allocations. CPU samples do not measure time spent waiting for a Redis reply.

An HTTP experiment set `Content-Length` for JSON responses larger than 4 KiB. In a separate loopback fixture this reduced the server's socket writes from three to two for 14,000- and 57,000-byte responses. Four matched pairs per 256-byte broadcast workload checked 6.24 million timed destinations. Without history, median paired server CPU changed by +0.3% and p50 by +1.5%. With history, CPU changed by −3.9% and p50 by +0.5%, with a slower control in the last pair. Fewer writes did not produce a repeatable median latency improvement, so the existing HTTP response handling remains in use. [Per-trial results](../../misc/benchmarking/results/publishing-http-length-redis-arm64.csv)

**Verification.** Root tests, vet in both Go modules, API race tests, root and fork lint, the 30-second Redis parser fuzz target, license inventory and vulnerability scan passed. The Linux Redis and Valkey broadcast race tests passed three times. The full isolated library inventory matched all 1,531 pinned results (1,526 passes, five expected skips). Memory and Redis HTTP/gRPC differential and golden runs checked acknowledgements, per-item errors, subscriber delivery and retained history against Centrifugo OSS. [API regression](../../internal/api/publication_grouping_test.go) · [Redis wire checks](../../third_party/centrifuge/broker_redis_broadcast_test.go) · [Pinned Linux inventory](../testing/baseline-library-tests.md)

### Timing standalone Redis history broadcasts

The base for this experiment is `243b76e`, the merge of PR #19. At 30 broadcasts/s into 1,000 channels with history, the instrumented build spent a mean 9.569 ms per complete HTTP request. Redis executed the eight EVAL commands in 6.611 ms (69.1% of HTTP time). Their eight client round trips took 8.421 ms in total. The 1.810 ms difference includes queueing, RESP handling and local transport. The seven intervals between Redis calls together took 0.357 ms. Four alternating instrumented/control pairs verified the split using the same timed request window for Redis counters. [Method, instrumentation and eight trials](../../misc/benchmarking/readme.md#redis-history-broadcast-timing)

For the 720 instrumented requests, Redis accounted for a mean 1.651 ms per broadcast executing XADD, 0.388 ms for the two EXPIRE calls per destination, 0.212 ms for HINCRBY, 0.123 ms for HGET and 0.060 ms for PUBLISH (including eight additional control PUBLISH calls across the measurement windows). These counters describe time inside EVAL. The remaining EVAL time includes Lua and Redis command dispatch. [Redis totals by trial](../../misc/benchmarking/results/publishing-history-timing-redis-arm64.csv)

A separate four-block experiment sent two independent EVALs in a single client write. Each EVAL still covered at most 128 destinations. With a second Redis client sending 200 PINGs/s, paired broadcast p50 fell 5.5% and server CPU fell 7.9%, but PING p99 increased in every block (median 1.04 to 1.74 ms, +67.0% paired). The selected implementation continues to wait for each EVAL before sending the next one. Other exploratory variants reduced the normal script reply, flattened offset/epoch pairs, packed equal offsets with eight-byte epochs, or generated epoch candidates in one random read per group. [All 32 screening trials](../../misc/benchmarking/results/publishing-history-candidates-redis-arm64.csv)

The selected change flattens ordinary grouped Redis replies into consecutive offset/epoch fields. Cached, version-suppressed and failed destinations keep individual results. It also draws eight random bytes per destination in one bounded read per group, using the existing epoch alphabet and encoding. Both changes apply to the standalone stream-history broadcast path.

| 256 B, 30,000 publications/s, 200 independent PINGs/s | Server CPU, cores | Redis CPU, cores | HTTP p50 / p99, ms | PING p99, ms | Allocations per publication |
|---|---:|---:|---:|---:|---:|
| Merged main at 243b76e | 0.0648 | 0.2202 | 9.17 / 14.59 | 1.08 | 9.12 |
| Flat replies alone | 0.0632 | 0.2127 | 8.91 / 12.20 | 1.02 | 8.13 |
| Flat replies and batched epoch generation | 0.0598 | 0.2118 | 8.81 / 14.24 | 1.03 | 7.14 |
| Centrifugo OSS v6.10.3 | 0.2209 | 0.3007 | 10.48 / 15.57 | 3.54 | 17.09 |

These are medians per binary. Across eight balanced blocks the selected change reduced paired server CPU by 7.6%, Redis CPU by 3.7% and HTTP p50 by 3.6% against merged main. All eight pairs improved on those three metrics. Paired HTTP p99 improved in five pairs (median −6.4%), and concurrent PING p99 improved in six (median −5.1%). PING RTT percentiles cover completed probes. Of 9,600 slots per binary, the driver missed one send on the selected build and one on OSS, with zero PING errors. All four builds acknowledged every one of their 1.44 million timed destinations. Each trial recorded 240,000 XADDs including warm-up. [32 final observations](../../misc/benchmarking/results/publishing-history-replies-redis-arm64.csv)

Relative to local OSS, median paired server CPU was 0.273 times OSS and HTTP p50 was 0.834 times OSS. The published PRO ratios are 0.200 and 0.755 respectively against the publisher's OSS control. Closing the remaining difference in ratios would require about 27% less server CPU and 9.5% lower p50 on this workload, holding the local OSS control fixed. The native measurements use local TCP, history size 20, zero subscribers, two seconds of warm-up and six timed seconds per process. [Vendor comparison](https://centrifugal.dev/docs/pro/performance#faster-publishing) · [Local reproduction](../../misc/benchmarking/readme.md#concurrent-redis-ping-during-history-broadcasts)

The Redis 8.10.3 and Valkey 9.1.3 race runs verified mixed successful, idempotent, version-suppressed and partially failed writes in one broadcast under RESP2 and RESP3. They also checked subscriber delivery and stored offsets after a partial error. The discarded two-EVAL prototype passed its separate cross-boundary ordering and lost-reply checks. The standalone Redis HTTP and gRPC audit matched OSS v6.10.3 and the recorded OSS golden, including mixed destinations and WebSocket delivery. Root unit tests, root and fork vet and lint, targeted API/fork race tests, epoch tests, a 30-second Redis parser fuzz run, license checks and the vulnerability scan passed. The full isolated Linux library run matched all 1,531 pinned outcomes (1,526 passes and five expected skips). [Mixed-outcome regression](../../third_party/centrifuge/broker_redis_broadcast_test.go) · [Epoch generation tests](../../third_party/centrifuge/internal/epoch/epoch_test.go)

### Redis history script execution

After PR #20 merged at `62c83fe`, four alternating timing pairs again exercised 1,000 channels with 256-byte publications and no subscribers on native Redis 8.4.0. The instrumented server spent 9.014 ms per HTTP broadcast on average. Its eight Redis round trips totaled 7.940 ms, including 6.247 ms executing EVAL and 1.693 ms outside the Redis command timer. The seven gaps between calls totaled 0.297 ms. Pooled median HTTP latency rose 0.48% with instrumentation. Each trial confirmed 180,000 timed destinations, 1,440 EVALs and 180,000 XADDs. [Timing instrumentation and measurements](../../misc/benchmarking/readme.md#redis-history-broadcast-timing)

An initial prototype changed the shared Lua history function as well as the grouped caller. A four-arm screen attributed median paired HTTP p50 reductions of 1.8% to scalar return values, 3.3% to local bindings in the loop, and 4.4% to both. Packing each group's independent epoch candidates into one argument alongside those changes then reduced paired p50 by 5.0% and Redis CPU by 5.1% versus main in eight six-second blocks. Application CPU was flat. In four twelve-second blocks the prototype improved p50 in three, with a 17.4% increase in the remaining pair. An additional TTL formatting cache saved about one allocation per publication and increased paired p50 by 3.8%. [Lua screen](../../misc/benchmarking/results/publishing-history-lua-screen-redis-arm64.csv) · [Packed prototype](../../misc/benchmarking/results/publishing-history-lua-block-redis-arm64.csv) · [Longer windows and TTL prototype](../../misc/benchmarking/results/publishing-history-lua-extended-redis-arm64.csv)

For the shared-function prototype, four further pairs measured 6.344 ms of mean Redis EVAL time per broadcast on main and 5.980 ms on the prototype. Creating fresh channels improved paired HTTP p50 by 6.4%. On a single existing channel, paired p99 increased 19.9% in the initial four pairs. Two longer attempts stopped after the generator missed sends (30 during main warm-up and 18 in a measured prototype window). The three completed pairs were inconclusive for p99, ranging from −38% to +38%. This motivated testing a change confined to the grouped caller. [EVAL windows](../../misc/benchmarking/results/publishing-history-lua-eval-redis-arm64.csv) · [Fresh and singleton controls](../../misc/benchmarking/results/publishing-history-lua-controls-redis-arm64.csv) · [Longer singleton attempts including incomplete windows](../../misc/benchmarking/results/publishing-history-lua-singleton-confirm-redis-arm64.csv)

The [group-only benchmark patch](../../misc/benchmarking/redis-broadcast/group-history-epochs.patch) passes the nine shared arguments and one block of fixed-width epoch candidates once per homogeneous broadcast group. The grouped Lua caller binds those arguments before the loop and extracts the matching eight-byte epoch by destination index. The original history function and singleton script are byte-identical to main. Groups with different payloads or options keep their expanded arguments. Each script declares all keys and keeps the existing 128-destination and expanded byte bounds. The single-destination fallback receives the same epoch used for that destination in the group.

Eight balanced blocks on an Apple M3 Pro compared merged main, the group-only change, the shared-function prototype and OSS v6.10.3. Each process received 30,000 destinations/s into 1,000 channels with 256-byte payloads, history size 20, zero subscribers, two seconds of warm-up and six measured seconds. A separate client issued 200 Redis PINGs/s. The table shows medians of the eight observations per build.

| Build | Server CPU, cores | Redis CPU, cores | HTTP p50, ms | HTTP p99, ms | PING p99, ms |
|---|---:|---:|---:|---:|---:|
| Merged main at 62c83fe | 0.0598 | 0.2110 | 8.77 | 12.53 | 1.07 |
| Group-only change | 0.0582 | 0.2052 | 8.54 | 12.33 | 0.94 |
| Shared-function prototype | 0.0582 | 0.1986 | 8.35 | 12.70 | 0.93 |
| OSS v6.10.3 | 0.2234 | 0.2990 | 10.44 | 16.11 | 3.47 |

Against main, the group-only change reduced paired median p50 by 3.0% (seven of eight pairs), server CPU by 2.7%, Redis CPU by 2.4% and PING p99 by 9.9%. PING p99 decreased in all eight pairs. HTTP p99 decreased in six, with paired changes ranging from −84% to +201% on the shared host. All 5.76 million timed destinations returned valid stream positions. Across 9,600 scheduled PINGs per build there were 18 missed sends on main, six on the group-only change, one on the prototype and nine on OSS. Every PING sent received a reply. [All 32 observations](../../misc/benchmarking/results/publishing-history-lua-group-redis-arm64.csv)

Relative to local OSS, the group-only build used 0.263 times server CPU and 0.815 times HTTP p50 by median paired ratio. The publisher reports 0.200 and 0.755 respectively against its own OSS control, with three alternating runs. Holding our OSS control fixed, reaching those ratios would require roughly another 24% reduction in server CPU and 7% in p50. The machines and independent controls differ. [Published Redis history workload](https://centrifugal.dev/docs/pro/performance#faster-publishing)

Four independent alternating pairs used the same warm channels and fixed rate without the PING client. Mean EVAL time per broadcast was 6.342 ms on main and 6.300 ms on the candidate. The median paired reduction was 0.34%, with two pairs improving. Paired HTTP p50 fell 1.58%, but p99 increased in every pair (+84.6% paired, 13.24 and 24.55 ms per-build medians). The six-second fresh-channel control also recorded higher p99 in all four pairs, each based on 30 broadcasts. The group-only change is retained as an optional research patch. The default Redis server continues to use the PR #20 implementation. [Uninstrumented EVAL windows](../../misc/benchmarking/results/publishing-history-lua-group-eval-redis-arm64.csv) · [Fresh-channel control](../../misc/benchmarking/results/publishing-history-lua-group-fresh-redis-arm64.csv)

Pooling the 720 warm HTTP responses per build gives a nearest-rank p99 of 13.92 ms on main and 17.16 ms on the group-only patch. Seven responses on the patch exceeded 20 ms, compared with zero on main. The per-build medians of the four trial p99 values above give each trial equal weight. [All 1,440 individual response times](../../misc/benchmarking/results/publishing-history-lua-group-eval-latencies-redis-arm64.csv)

A longer fresh-channel confirmation measured 150 broadcasts per trial instead of 30, at the same five requests/s. All eight trials verified 150,000 timed first stream positions each. Paired p50 changed by +0.5%, and p99 fell by 9.9%, with three of four pairs improving. The fresh-channel tail increase did not repeat in the longer series. The separate warm-channel p99 signal above remains unresolved. [All eight longer fresh-channel windows](../../misc/benchmarking/results/publishing-history-lua-group-fresh-confirm-redis-arm64.csv)

A separate 60-second allocation profile on the shared-function prototype identified two sites to investigate on merged main: preparing the API broadcast's publication slice and preparing the Redis group's expanded argument slice. A change to either would need the warm and fresh tail-latency controls above. [API broadcast](../../internal/api/api.go) · [Redis argument preparation](../../third_party/centrifuge/broker_redis_history_broadcast.go)

The patched fork matched all 1,531 pinned Linux library outcomes (1,526 passes and five expected skips). Race-enabled focused Redis 8.10.3 and Valkey 9.1.3 checks passed under RESP2 and RESP3, including exact epoch bytes, offsets, ordering, and delivery. The HTTP/gRPC comparison passed against live OSS and its stored golden. The default checkout passed unit tests, tagged benchmark build and vet, lint, focused race checks, 30 seconds of Redis parser fuzzing, license and vulnerability checks.

### Redis history argument storage

**Experimental result.** The candidate reduced allocated bytes per publication. Its fresh-channel p99 rose in every longer pair. The reason for the fresh-channel tail cost remains open. [All 68 observations](../../misc/benchmarking/results/publishing-history-argument-reuse-redis-arm64.csv)

A 60-second allocation profile on `62c83fe` completed 1,800 broadcasts and 1.8 million timed stream writes. Of the 1.98 GB attributed by the sampled profile, 406 MB went to preparing the API publication slice and 360 MB to the expanded Redis argument slice. The two subsequent merges through `c346620` changed the benchmark and its test infrastructure. The production publishing code in these two revisions is identical.

The previous implementation allocated space for eleven argument strings per destination for each Redis history group. A broadcast to 1,000 channels required eight such allocations. The candidate grows one slice on demand within a synchronous publication run. After each Redis call, it clears the used entries and reuses the storage. The integration test checks the first and second writes to one marker channel on opposite sides of the 128-destination boundary, the final singleton, and the payloads and offsets retained in history. [Publication grouping](../../third_party/centrifuge/publication_grouping.go) · [Redis history preparation](../../third_party/centrifuge/broker_redis_history_broadcast.go) · [Boundary test](../../third_party/centrifuge/broker_redis_broadcast_test.go)

The confirmation series compared clean builds of `c346620` and the candidate on an Apple M3 Pro with Go 1.27.4 and native Redis 8.4.0. With 256-byte payloads, 1,000 channels, history size 20, zero subscribers, and no independent PING workload, each 15-second window offered 450,000 destinations. Across six alternating pairs, allocated bytes per destination fell in every pair (paired median −15.10%, range −15.37% to −14.79%). The arm medians were 1,098 and 932 B per destination, equivalent to about 5 MB/s less allocation traffic at the offered rate. The paired median HTTP p50 changed by −0.68%, and server CPU by −0.55%. HTTP p99 changed by +1.22% with three pairs faster and three slower (range −4.53% to +23.33%). Each build acknowledged all 2.7 million timed positions.

The earlier instrumented main run provides a lead on tail latency. Sorting its 720 measured requests by HTTP RTT, the middle 72 averaged 8.86 ms end to end, including 7.83 ms inside the eight Redis client calls. The slowest eight averaged 14.57 ms, including 12.86 ms inside those calls. These client spans include Redis execution, transport, queueing and reply decoding. Attributing the extra time to any one component would require measurements inside the same slow requests. [Timing boundaries and reproduction](../../misc/benchmarking/readme.md#redis-history-broadcast-timing)

A separate four-pair history comparison against pinned Centrifugo OSS v6.10.3 at 30,000 destinations/s gave median server CPU of 0.0586 cores on the candidate and 0.2096 cores on OSS. HTTP p50 was 8.88 ms and 10.49 ms respectively. The paired candidate/OSS ratios were 0.284 for server CPU and 0.849 for HTTP p50. The publisher reports PRO/OSS ratios of 0.200 and 0.755 on its own hardware for this workload. [Published measurements](https://centrifugal.dev/docs/pro/performance#faster-publishing)

The neighboring plain workload offered 100,000 destinations/s. In the four six-second control pairs, allocated bytes per destination changed by +0.09%, HTTP p50 by +1.96%, and server and Redis CPU by +4.90% and +4.88% respectively. The earlier four twelve-second plain pairs also had a higher paired p50 (+3.66%). The history buffer is allocated only in the stream branch, but the routing loop is shared. The two plain comparisons leave a possible cost on that workload open. On the exploratory warm-history workload the paired allocation reduction was 15.15% and p50 changed by −0.44%.

To check first writes, five broadcasts per second targeted 1,000 previously unused channels on every request. In four twelve-second pairs, p99 rose by a paired median of 11.11%, with two faster and two slower pairs. One candidate request reached 54.14 ms. Four further thirty-second pairs each checked 150,000 timed initial positions (offset 1 and a nonempty epoch) and 160,000 XADD and HSET commands including warm-up. Paired p50 changed by −0.17% and allocated bytes per publication by −14.18%, but HTTP p99 increased in every pair (+0.70% to +18.97%, median +14.24%). The medians of the four trial p99s were 25.92 ms on main and 29.77 ms on the candidate. [Reproduction commands](../../misc/benchmarking/readme.md#per-broadcast-redis-history-argument-storage)

The full Linux race suite matched all 1,531 pinned outcomes (1,526 passes and five expected skips). The permanent group-boundary regression passed on Redis 8.10.3 and Valkey 9.1.3 under RESP2 and RESP3, along with byte-limit, mixed-wire, suppression, lost-reply and ACL tests. Host unit tests, root and fork vet and lint, targeted race tests, 30 seconds of Redis parser fuzzing, licenses and vulnerability checks passed.

The fresh-channel diagnostic used a distinct request number for each set of 1,000 channels. It recovered all 9,600 EVAL timings for 1,200 timed HTTP requests. With the slow log enabled, the candidate had higher HTTP p99 in three of four pairs (paired median +5.81%). For the individual request at p99 in each run, the median EVAL sum was 18.16 ms on main and 19.46 ms on the candidate. In the largest paired increase, HTTP took 24.96 ms on main and 33.44 ms on the candidate. The corresponding Redis sums were 18.48 and 27.21 ms, leaving 6.47 and 6.23 ms outside script execution. A single EVAL took 13.63 ms on that candidate request. This locates that particular delay inside Redis. The observations do not establish why the identical Lua script sometimes took longer, or explain every slow request. [All 1,200 matched requests](../../misc/benchmarking/results/publishing-fresh-history-rtt-eval-redis-arm64.csv) · [Diagnostic setup](../../misc/benchmarking/readme.md#matching-fresh-channel-http-rtts-to-redis-eval-timings)

#### EVAL argument format on fresh-channel p99 requests

On 2026-12-12, two series each compared four alternating pairs of uninstrumented server builds from `c346620` (main) and `1595725` (argument reuse). Each run used a fresh native Redis 8.4.0 with the slow log enabled, five HTTP broadcasts/s, 1,000 previously unused channels per broadcast, a 256-byte payload and zero subscribers. After two seconds of warm-up, each 30-second window produced 150 measured broadcasts. The collector recovered the ARGV count from Redis's record of each EVAL. A group of 128 destinations uses 265 shared or 1,408 expanded arguments. The last 104 destinations use 217 or 1,144. A separate live check sent all four known counts through the same Redis binary and recovered each format from its slow log. [Collector and reproduction](../../misc/benchmarking/readme.md#matching-fresh-channel-http-rtts-to-redis-eval-timings)

The table selects the 149th HTTP RTT in each window and reports the longest of that request's eight EVALs. Group numbers follow channel order (1–8). The group CSV includes the durations and argument counts of every EVAL in all 2,400 measured requests. All 2.4 million timed destinations returned offset 1 and a nonempty epoch. Every run completed with zero errors and drops. [Group observations](../../misc/benchmarking/results/publishing-fresh-history-wire-format-groups-redis-arm64.csv) · [Trial order, binary hashes and counters](../../misc/benchmarking/results/publishing-fresh-history-wire-format-runs-redis-arm64.csv)

| Series / pair | Main HTTP p99, ms | Main slowest group (ms) | Reuse HTTP p99, ms | Reuse slowest group (ms) |
|---|---:|---|---:|---|
| initial / 1 | 46.02 | 4, shared (3.036) | 45.00 | 1, expanded (8.297) |
| initial / 2 | 41.47 | 1, shared (6.808) | 44.43 | 3, shared (9.771) |
| initial / 3 | 41.98 | 2, shared (6.926) | 46.41 | 2, shared (13.315) |
| initial / 4 | 41.78 | 7, expanded (9.517) | 41.67 | 1, shared (11.798) |
| repeat / 1 | 80.05 | 6, shared (49.261) | 35.24 | 1, shared (4.002) |
| repeat / 2 | 34.28 | 3, shared (4.564) | 30.22 | 1, shared (6.229) |
| repeat / 3 | 45.61 | 1, shared (13.769) | 46.70 | 2, expanded (6.021) |
| repeat / 4 | 43.79 | 1, expanded (9.142) | 44.17 | 1, expanded (8.393) |

Among full 128-destination groups, 610 of 8,400 EVALs on main and 617 of 8,400 on reuse used expanded arguments. Their pooled EVAL p99 was 7.64 ms on main and 8.36 ms on reuse, compared with 6.32 and 6.22 ms for shared arguments. Both formats appear as the longest EVAL in the selected HTTP requests. The largest individual EVAL across all requests in each build used shared arguments (49.26 ms on main and 48.40 ms on reuse). The sender chooses the format from the prepared arguments, which include the publication's millisecond timestamp. These observations cannot isolate the cost of the format itself.

In the initial series, paired HTTP p99 changed by a median of +3.44%. Both builds' p50 fell from about 32 ms in the first pair to about 10 ms in the last, prompting the second series on the same host. The repeat's paired median p99 changed by −5.49%. Across the eight pairs the median change was +0.30%, with four faster and four slower candidate runs. The previous uninstrumented fresh-channel p99 increase remains an open merge consideration. The original 13.63 ms EVAL's wire format cannot be recovered from its archived request sum and maximum.

#### Controlled cost of Redis history argument formats

Eight private Redis 8.4.0 processes each ran 150 measured pairs after ten warm-up pairs on an Apple M3 Pro (arm64, Go 1.27.4, client GOMAXPROCS=2). Each pair replayed both layouts of one prebuilt, homogeneous 128-channel first-write command in alternating order. Expanded ARGV used 1,408 arguments and 73,414 RESP bytes. Shared ARGV used 265 and 30,106 bytes. Redis ran with libc, persistence and SLOWLOG disabled, and zero subscribers. The Unix-socket client used the fork's Redis shard settings. Both arms used the publishing implementation from `1595725`. The Redis executable SHA-256 was `2110c08e70efb49cdb79b209652a26ee8b33d8745ca8ff0386ec2ce526fad1df`. The timed Go test executable SHA-256 was `44c65e1385e5f6af8c78ae5c3fecd807575255805b2311465396032afbed9e51`. [Setup and timed boundaries](../../misc/benchmarking/readme.md#controlled-replay-of-redis-history-argument-formats)

| Metric | Shared, pooled µs | Expanded, pooled µs | Median within-block change | Blocks with slower expanded |
|---|---:|---:|---:|---:|
| Redis EVAL p50 | 568 | 620 | +9.15% | 8/8 |
| Redis EVAL p99 | 660 | 713 | +7.49% | 7/8 |
| Redis client RTT p50 | 654.917 | 783.083 | +19.59% | 8/8 |
| Redis client RTT p99 | 762.959 | 895.750 | +16.38% | 7/8 |

Across blocks, the p50 cost of expanded ARGV ranged from +8.55% to +10.22% inside Redis and from +18.65% to +20.49% for client RTT. Block 4 reversed the p99 result: shared and expanded EVAL p99 were 1,795 and 758 µs, respectively. All 307,200 timed first writes and 20,480 warm-up writes returned offset 1 and the expected epoch. Each stream contained a single entry with ID `1-0` and the expected publication bytes, and the persisted metadata matched the response. [All 2,400 measured EVALs](../../misc/benchmarking/results/publishing-history-controlled-argv-redis-arm64.csv)

The replay measures switching the wire format with a fixed publication and empty database. The previous HTTP workload also includes application work, seven other groups per request and a growing Redis database. Full groups used expanded ARGV in 610/8,400 observations on main and 617/8,400 on reuse. The replay alone cannot attribute the HTTP tail difference between builds to wire format.
