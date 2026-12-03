# ClickHouse analytics storage

Use a precreated database and a dedicated ClickHouse account for each deployment. Analytics and admin snapshots can use the same database. Event storage can start with the admin UI and PostgreSQL disabled. Snapshots have separate PostgreSQL and admin requirements. [Snapshot provisioning](admin-snapshots.md) · [Deployment isolation](../architecture/adr/0014-multi-tenancy.md)

## Configure the connection and exports

Set `CEDRAZEKA_CLICKHOUSE_ANALYTICS_CLICKHOUSE_DSN` to a space-separated list of native TCP addresses, or put the addresses in the `clickhouse_dsn` JSON array. Use the `CENTRIFUGO_` prefix in compatibility mode. For example, `tcp://localhost:9000/events` selects the local `events` database. An explicit `clickhouse_database` takes precedence. A standalone deployment accepts one endpoint. Endpoints in a cluster share credentials. When relying on DSN paths, use the same database name throughout. Set `tls.enabled` and configure the CA for the native TLS port. Restart the node after changing active analytics settings.

```json
{
  "clickhouse_analytics": {
    "enabled": true,
    "clickhouse_dsn": ["tcp://localhost:9000/events"],
    "export": {
      "connections": {
        "enabled": true,
        "http_headers": ["Origin"],
        "grpc_metadata": ["deployment-region"],
        "ttl": "14 DAY"
      },
      "publications": {
        "enabled": true,
        "export_channels": ["public:announcements"]
      }
    },
    "suppress_fields": ["user", "labels"]
  }
}
```

Each of `connections`, `subscriptions`, `operations`, `publications` and `notifications` has its own enable switch and retention. Both analytics and the five exports default to disabled.

## What gets recorded

Every ten seconds the node samples its connected clients and writes one connection row per selected client and one subscription row per selected client and channel. The sample interval is independent of the database flush interval. Connection rows carry the SDK name and version, transport, protocol, connection start time and latest ping/pong latency in nanoseconds. Short-lived connections can start and finish between samples.

Operation rows record client commands, connection authentication (`connecting`) and established-client disconnects. They carry duration in nanoseconds where available and numeric error or disconnect codes. Channel operations use the resolved channel namespace, including configured patterns. RPC operations use the configured RPC namespace boundary.

A successful local broker publication produces one row on its originating node, independent of subscriber count. The source is `client` for publishes with a client identity and `api` for server-originated publishes. A direct subscribe-stream write uses `subscribe_stream`. Each row includes a generated UUID and payload size. Failed or suppressed broker writes produce no publication row. The notification table and exporter accept projected notification events. The production push producer is scheduled for phase 8.

## Buffering, outages and shutdown

Each enabled export has its own in-memory FIFO and worker. The default `max_buffer_size` is 1,000,000 rows, including the batch waiting for acknowledgment. Every `flush_interval` (default 10 seconds) the worker sends up to `flush_size` rows (default 100,000). A full queue drops the arriving row. Realtime handlers enqueue locally and do not wait for ClickHouse.

The worker retries a failed insert once immediately. If both attempts fail, the batch stays at the head of its queue for the next flush. A lost acknowledgment can produce duplicate rows when an insert is replayed. An abrupt process exit loses rows held only in memory.

Graceful shutdown stops admission and drains pending batches within the remaining `shutdown.timeout`. At expiry the node counts all unacknowledged rows as dropped by export type, reports those counts in the shutdown error and closes the native pool. A server that accepted an insert before its acknowledgment was lost can still contain a row counted as dropped.

Monitor `cedrazeka_clickhouse_analytics_drop_count{type}`, `batch_size_histogram` and `flush_duration_seconds_histogram` under the same prefix. Compatibility mode uses `centrifugo_`. Classic histogram mode also exposes the older summaries `batch_size` and `flush_duration_seconds`. Flush duration measures the full attempt cycle. Successful flushes use `result="ok"` and `retries="1"` or `"2"` for the successful attempt. Failed cycles use `result="error"` and an empty retries label.

## Provisioning, startup and migration

With schema initialization enabled, the node creates tables for the enabled exports and records successful migrations in `analytics_schema_versions`. A standalone table uses MergeTree and daily partitions. In a cluster, configure Keeper, shard and replica macros, and a ClickHouse `remote_servers` definition with the appropriate shard credentials. Set `clickhouse_cluster` to this definition. The node uses replicated local tables and writes to their `*_distributed` companions. Foreground distributed inserts wait for the responsible shard. [Distributed engine](https://clickhouse.com/docs/reference/engines/table-engines/special/distributed)

| Setting | Startup behavior |
|---|---|
| Default | The node pings every configured native endpoint, creates or migrates enabled tables, and verifies their columns. |
| `skip_ping_on_start` | Skips the explicit per-address connectivity test. Enabled exports still require ClickHouse for schema work. |
| `skip_schema_initialization` | Performs a read-only column probe for each enabled export. Missing tables or migration columns produce a provisioning statement. Incompatible types require operator review. |
| Both switches | Enabled exports still need a working database with a compatible schema. With all exports and snapshots disabled the pool can initialize offline. |

For a restricted runtime account, use a provisioning account to initialize the schema first. Then set `skip_schema_initialization` for the runtime account and grant it SELECT and INSERT on its deployment’s enabled tables, including the distributed targets in cluster mode. Restrict its grants and the remote shard credentials to that deployment. Operator-managed startup inspects the visible columns without writing the version ledger. Run provisioning on all shards before giving a runtime node access to the cluster.

New tables default to a seven-day TTL on `time`. Set the export's `ttl` before provisioning. To change retention on an existing local table, explicitly apply the new TTL, for example `ALTER TABLE events.connections MODIFY TTL time + INTERVAL 14 DAY`. Use `ON CLUSTER` for clustered local tables. The local MergeTree tables own the data and enforce TTL during merges. Historical subscriptions retain their old `channels` array after migration. New scalar `channel` and `namespace` fields start empty on those historical rows. [Pinned migration guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/analytics.md#migration) · [ClickHouse column migrations](https://clickhouse.com/docs/reference/statements/alter/column)

## Select and suppress event data

Connections, subscriptions and operations have independent exact `export_users` lists. Publications have an exact `export_channels` list. An empty list admits all events of its enabled kind. Filters match original identifiers before projection, so operators can select users or channels and still suppress those identifiers in stored rows.

HTTP transports retain only configured HTTP headers (case-insensitive). The unidirectional gRPC transport retains only configured lowercase gRPC metadata keys. Unknown transports retain neither map. Choose headers and labels whose values are suitable for storage. Known credential and payload carriers, binary metadata, structured JSON and recognizable authentication values are discarded. Opaque plaintext still requires classification by the operator. Each text value is limited to 1024 bytes. Map projections accept up to 128 input keys, eight values per header and 8 KiB per retained map. Free-form provider errors and raw message bodies have no input to the writer. Notification records use structured error codes and opaque device identifiers.

The Cedrazeka extension `clickhouse_analytics.suppress_fields` clears the named export columns before buffering or storage. For example, suppress `user`, `client`, `channel`, `method`, `recipient`, `device_id`, `headers`, `metadata` or `labels`. Suppression applies wherever a named column appears. Suppress `namespace` as well if a derived namespace should be hidden. Suppressed strings, numbers, times and maps use their column defaults. Event `time` and deployment `scope` are required. The scope is the constant `default` for this release. Separate databases and accounts provide tenant isolation. [Validated field names](../../internal/configtypes/analytics_export.go)

Run the disposable acceptance suite with `bash test/analytics/run.sh`. It starts two local ClickHouse shards with Keeper, a native TLS listener and PostgreSQL. [Integration tests](../../internal/analytics/storage_integration_test.go)

## Query stored events in the console

Open **Analytics** in the admin console. Trends uses the exports enabled on this node. Operations power activity and error charts, user and channel explorers and operation timelines. Connection samples supply profiles, RTT and active-user gauges. Subscriptions, publications and notifications supply their respective series. Configure `clickhouse_analytics.flight_recorder.enabled` and enable the operations export to expose the experimental recorder and its CSV download. Changes to active analytics settings take effect after restart. The recorder switch and query routes are Cedrazeka extensions. [Admin access](admin-access.md) · [Public dashboard guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/admin_ui.md#analytics-dashboards)

Select a time range and a metric, or open a user or channel from a leaderboard. Each event chart groups records by their event time. The UI can display counts as rates per second. Sample-based connection and subscription gauges count distinct identities observed within a bucket. Event counts fill empty retained buckets with zero. Sample-based charts leave missing observations blank. The four leaderboards rank entities by window total or busiest bucket. For subscriber rankings, each bucket counts distinct observed clients, so the same client can contribute in more than one bucket.

The delivered-message figure estimates fan-out. For each publication the reader sums each node's latest observed subscriber count for that channel within the preceding 20 seconds. A missing audience sample makes the estimate partial. Subscribers joining or leaving between samples and lost analytics rows affect these totals. Per-user and per-connection timelines show retained operations in timestamp order. Events with the same stored second use a stable tie-break by their recorded fields. Their precise order within that second cannot be recovered.

### Direct queries

Use the configured admin handler prefix followed by `/admin/x/v1/analytics/`. Authenticate with the same admin session as the console. Cookie-authenticated POST requests also require the session CSRF header. All reads use the node's fixed deployment scope. The server selects the database, table, SQL expressions and scope. Client input supplies only filters and other bounded query values.

| Route | Request | Result |
|---|---|---|
| `GET capabilities` | No parameters | Enabled exports and recorder availability |
| `POST trends` | Metric, interval, optional filters | Aligned series for a selected metric, up to 20 series |
| `POST leaderboard` | Ranking metric, interval, optional filters, order | Up to ten entities with total, peak and bucket counts |
| `POST user`, `POST channel` | Exact user or channel, interval | Summary, trend points and recent errors or disconnects. Channel results include available publishers and subscribers |
| `POST connection` | Exact client ID, interval | Connection summary, recent errors or disconnects and available profile |
| `POST recorder` | Exactly one user or client, interval, optional noise filter | Experimental timeline with available profiles |
| `POST export` | Same selector as recorder | Admin-only, formula-protected CSV in UTC |

Supply a JSON object with whole-second RFC 3339 `from` (inclusive) and `to` (exclusive) up to 30 days apart. For example, a Trends request can contain `{"from":"2026-12-03T08:00:00Z","to":"2026-12-03T09:00:00Z","metric":"operations_by_namespace","namespace":"chat"}`. JSON detail views default to 100 events and allow up to 500. The recorder CSV defaults to 5,000 rows and stops at 4 MiB on a complete row. CSV duration is in nanoseconds. The console displays dates in the browser's local zone. A `truncated` response or `X-Analytics-Truncated: true` download means a result cap was reached. Narrow the interval to inspect it in more detail.

A `partial` response or `X-Analytics-Partial: true` means a required sample, optional export or part of the selected retention window is unavailable for that result. The reader applies the configured TTL even before a background merge deletes expired rows. Keep this setting in sync with operator-managed table TTLs. Collection outages, filtered events and data deleted separately can also leave gaps whose cause cannot be inferred from stored events alone.

Two dashboard queries can run concurrently per node. A third receives HTTP 429. Each request shares one eight-second deadline across all of its database reads. Each database statement has a six-second execution limit and scan and memory budgets. HTTP 400 indicates an unsupported filter or range, HTTP 404 an unavailable feature or export, and HTTP 503 an unsuccessful backend read. During an outage, narrowing an expensive range or restoring database connectivity allows a fresh query. When admin audit logging is enabled it records the action, principal and outcome. Search identifiers and result bodies are excluded from the audit entry.

With managed initialization, each local operations table has an aggregate projection named `analytics_operation_counts`. New parts materialize counts per scope and second. ClickHouse can combine those counts with older, unmaterialized parts. Restricted runtime accounts can read existing raw data without provisioning a projection. To accelerate historical parts, a provisioning account can run `ALTER TABLE events.operations MATERIALIZE PROJECTION analytics_operation_counts` after adding the projection. Plan the resulting background mutation for the size of the deployment. [ClickHouse projections](https://clickhouse.com/docs/data-modeling/projections)
