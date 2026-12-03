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

Each of `connections`, `subscriptions`, `operations`, `publications` and `notifications` has its own enable switch and retention. Both analytics and the five exports default to disabled. Step 6.5 supplies projection, schema management and a native batch writer. Mounted realtime producers and background flushing are tracked in step 6.6. [Phase plan](../plan/phase-6.md)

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
