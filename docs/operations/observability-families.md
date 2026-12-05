# Producer coverage for the monitoring dashboard

Import the Cedrazeka dashboard and install its Prometheus rules using the [monitoring setup](../../misc/observability/README.md). The names below omit the product prefix. The default prefix is `cedrazeka_`; compatibility mode uses `centrifugo_`. The dashboard queries both. [Public metric reference at the pinned baseline](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#pro-metrics-reference)

## Metrics from active producers

| Family | Type and unit | Dimensions and interpretation |
|---|---|---|
| `rate_limit_client_over_limit_count` | Counter of operations over a configured limit | `layer, command, namespace, dry_run`. Inspect enforced and dry-run hits separately. The namespace and RPC method dimensions use configured values. [Layer semantics](operation-rate-limits.md) |
| `channel_state_events_queue_consuming_lag_milliseconds` | Gauge in milliseconds | `name, partition`. At each Redis poll, the worker measures the time since the oldest pending event entered the stream. The queue is shared across workers. Use the maximum across nodes for each queue and partition. |
| `{broker,map_broker}_redis_node_grouped_topology_rebuild_count` | Counter of rebuild attempts | `broker_name, trigger, result`. The trigger is `poll` or `sunsubscribe`. The result is `success` or `error`. |
| `{broker,map_broker}_redis_node_grouped_topology_error_count` | Counter of topology errors | `broker_name, op, stage`. The operation is `detect` or `rebuild`. The stage is `cluster_slots`, `node_mapping`, or `partition_mapping`. |
| `{broker,map_broker}_redis_node_grouped_unknown_slot_owner_count` | Counter of discovery probes | `broker_name`. A probe follows discovery of a slot owner that the Redis client has yet to discover. |
| `{broker,map_broker}_redis_node_grouped_topology_change_gap_seconds` | Histogram in seconds | `broker_name`. Measures the interval from subscription teardown through successful re-subscription after a topology change. |
| `database_pool_{max_conns,total_conns,idle_conns,acquired_conns}` | Gauge in connections | `pool`. Each shared PostgreSQL pool exports its cap, total, idle and acquired connections. [Pool ownership and labels](postgresql-storage.md#pool-statistics) |
| `database_pool_{acquires_total,empty_acquires_total,canceled_acquires_total,acquire_wait_seconds_total}` | Counter in acquires or seconds | `pool`. Use empty acquires to detect saturation and canceled acquires to detect deadlines or cancellations. [Pool ownership and labels](postgresql-storage.md#pool-statistics) |
| `clickhouse_analytics_flush_duration_seconds_histogram` | Histogram in seconds | `type, retries, result`. A successful flush has attempt count 1 or 2. Failure has an empty attempt label and includes the time spent retrying. |
| `clickhouse_analytics_batch_size_histogram` | Histogram in rows | `type`. A completed flush cycle contributes one observation, including a failed cycle. |
| `clickhouse_analytics_drop_count` | Counter of rows discarded | `type`. Counts a full queue or undelivered rows at the shutdown deadline. A failed flush can recover before either condition occurs. [Delivery and retry behavior](clickhouse-analytics.md#buffering-outages-and-shutdown) |
| `clickhouse_analytics_flush_duration_seconds`, `clickhouse_analytics_batch_size` | Deprecated summaries in seconds and rows respectively | Same labels as the histogram companions. Exported in classic mode. Use the histogram companions to aggregate across nodes. [Scrape and OTLP formats](otel-metrics.md) |

Channel state has a single configured hook named `default`. The partition label is a zero-based index. Each node can expose at most one series per configured partition (default 128, supported range 1–1024). An empty queue reads zero. During a retry or another worker's lease, the next poll still observes the stream head. An unavailable Redis read removes that partition's sample until the next successful poll. A worker delivering a batch exposes its last observation until it polls again. For a sustained backlog, inspect the state hook's responses, delivery warnings and Redis availability.

For each configured node-grouped broker, there are up to four rebuild counter series, six topology error counter series, one unknown-owner counter series and one gap histogram. Values from multiple Redis shards of the broker share these series. The gap histogram supports classic and native export. [Pinned Redis metric reference](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/observability.md) · [Scrape and OTLP formats](otel-metrics.md)

Connection and subscription panels also use the existing bounded client and namespace dimensions. The transport panel counts sent and received messages. [Client labels and budgets](connection-metrics.md) · [Namespace family inventory](namespace-metrics.md)

## Families tracked with their producer

| Family (common prefix omitted) | Producer and delivery boundary |
|---|---|
| `push_{notification_count,scheduled_request_count,deferred_batch_count,dropped_job_count,queue_consuming_lag,consuming_inflight_jobs,job_duration_seconds,job_duration_seconds_histogram}` | Phase 8, device and push-worker lifecycle. Phase 6 verifies the ClickHouse notifications export with a synthetic producer. |
| `rate_limit_hits_over_limit` | Phase 8, Redis distributed limiter used for push policies (PRO-01.18). Redis-backed client-command limits are already counted by the client limiter above. |
| `bus_messages_processed_total`, `bus_errors_total` | Pending identification and implementation of a PRO bus consumer with the public `name` dimension. The inherited consumer adapters emit `consumers_messages_processed_total` and `consumers_errors_total` with `consumer_name`. |
| `shared_poll_relay_{poll_cycles_total,backend_requests_total,backend_errors_total,backend_duration_seconds,backend_duration_seconds_histogram,cycle_duration_seconds,cycle_work_duration_seconds,sem_wait_duration_seconds,active_channels,tracked_keys,items_count}` | The shared poll relay product is outside the compatibility baseline. The inherited shared poll proxy has its own metrics. |
| `license_expiration_timestamp_seconds` | Outside the baseline because Cedrazeka has no commercial license expiration. |

The phase plan assigns push instrumentation to its producer phase. The bus counters remain open without a phase assignment. [Phase boundaries](../plan/phase-6.md#metrics-and-exporter-boundaries) · [Compatibility scope](../compatibility/baseline.md#scope-rules)
