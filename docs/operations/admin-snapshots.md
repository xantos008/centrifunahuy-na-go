# Admin configuration and snapshots

All routes below are relative to the serving node's `admin.handler_prefix` and use the same credentials as the [admin dispatcher](admin-access.md). An authenticated viewer or admin can inspect the configuration, snapshots and live connections. Creating a snapshot and downloading an export require the admin role. Cookie-authenticated creation requires the session's CSRF header. Enabling the admin audit log records access and denials with a server-generated request ID.

## Serving-node configuration

`GET /admin/x/v1/config` returns the node's configuration as a tree of `fields` with documentation. Pass `?non_defaults=true` to see overrides against the active naming mode's defaults, including environment overrides. Reloaded channel policies appear after a successful reload. Settings captured by the running listener, admin authenticator or storage adapter reflect that instance's startup settings. The response provides no per-field attribution to a file, environment variable or flag.

The server projects the configuration before encoding it. Secret strings, certificate material and arbitrary maps such as static headers report whether they are set. URLs with a recognized authority show the origin with credential-bearing components masked. Unparseable DSNs report presence only. The HTTP response uses `Cache-Control: no-store`.

## Provisioning beta snapshots

On every participating server set `admin.enabled`, `database.enabled`, `database.postgresql.dsn` and the ClickHouse settings below. Use the same feature database, ClickHouse database and cluster across these servers. Restart after changing snapshot storage settings. Only the live connection routes additionally require `connections.enabled`.

```json
{
  "clickhouse_analytics": {
    "enabled": true,
    "clickhouse_dsn": ["tcp://127.0.0.1:9000"],
    "clickhouse_database": "realtime",
    "snapshots": {"enabled": true, "ttl": "14 DAY"}
  }
}
```

- **PostgreSQL** stores capture time, expiry and coverage. Create the group role `cedrazeka_snapshot_service NOLOGIN`, apply the migration as the database owner, then grant the group role to the application's database login. Row-level policies scope reads and inserts to this deployment and allow deletion of expired metadata. [PostgreSQL migration](../../internal/adminsnapshot/storage_postgres_schema.sql)
- **ClickHouse** stores connection and channel rows from each node in `snapshot_connections` and `snapshot_channels`. Precreate the database. Set `clickhouse_database` or include the database in the native TCP DSN path. The explicit setting takes precedence. The native TCP integration accepts a single address for a standalone deployment. For a cluster set `clickhouse_cluster`, configure Keeper and the shard and replica macros, and supply addresses with matching credentials. Set `tls.enabled` and the appropriate CA when using TLS. Startup pings each configured address and initializes tables. With `skip_schema_initialization` enabled, provision the schema separately. Startup checks that `snapshot_connections.labels` and its distributed counterpart use `Map(String, String)` even when `skip_ping_on_start` is enabled. Cluster deployments use replicated local tables and distributed companions. Configure remote-server credentials and set `<internal_replication>true</internal_replication>` for each shard. Foreground inserts wait for the shard to acknowledge the write. Replication within the shard is asynchronous, so a newly selected replica may briefly serve older data. [Native storage implementation](../../internal/adminsnapshot/storage_clickhouse.go)
- **Retention** defaults to 14 days. Use a positive integer followed by SECOND, MINUTE, HOUR, DAY or WEEK, up to 3,650 days. New captures record the expiry in both stores. Reads exclude expired data immediately. ClickHouse removes expired rows during merges. PostgreSQL cleanup removes up to 1,000 expired headers per node per minute.

## Capture and inspect

`POST /admin/x/v1/snapshots` accepts a JSON body. For example, the following capture includes only connections whose labels match on the collecting node.

```json
{"kind":"connections","label_filter":{"key":"region","cmp":"eq","val":"eu"}}
```

Use `"kind":"channels"` for subscriber counts per channel and node. The same label filter restricts which subscribers contribute. A connection capture also accepts an optional `user` string. Pass `"user":""` to gather anonymous clients only. Omit both selectors to gather all clients. The connection projection contains client ID, user, labels, subscribed channel names, transport and client SDK name/version where supplied. An omitted `user` denotes the anonymous user. Token identifiers, opaque client metadata, headers and publication payloads are excluded.

The response is HTTP 201 with an ID, kind, creation and expiration timestamps and coverage. `nodes_known` lists the node IDs in the initiating server's registry when the capture started. `nodes_responded` lists nodes that acknowledged their contribution, including nodes with zero matches. Each node gathers its own state over the collection interval and writes directly to ClickHouse. A node that has already aged out of the registry cannot appear in the coverage list. If part of the cluster was unavailable or exceeded its collection bounds, `partial` is true. Reads include rows only from acknowledged nodes. If no node contributes, or metadata cannot be saved, creation fails with HTTP 503. Rows from an unpublished capture expire in ClickHouse.

| Method and route | Result |
|---|---|
| `GET /admin/x/v1/snapshots` | `snapshots` ordered newest first, with snapshot ID as the tie-breaker. |
| `GET /admin/x/v1/snapshots/{id}` | Capture metadata and coverage. Unknown or expired IDs return HTTP 404. |
| `GET /admin/x/v1/snapshots/{id}/rows` | `snapshot` metadata and `rows` ordered by node and key. For channel captures the key is the channel; for connection captures it is the client ID. |
| `GET /admin/x/v1/snapshots/{id}/export` | Download a JSON page of the stored capture with the same filters and cursor. |
| `GET /admin/x/v1/connections` | A fresh survey of live connections with `rows`, `nodes_known`, `nodes_responded` and `partial`. |
| `GET /admin/x/v1/connections/export` | Download a JSON page from the live survey. |

Page size defaults to 100 and accepts 1–500. When a response includes `next_cursor`, pass it as `cursor` while keeping the route and filters unchanged. Connection rows support exact `user` and `channel` filters. Channel rows support exact `channel`. The live endpoints also accept `label_filter` as a URL-encoded JSON object. Stored rows remain fixed until expiry. Membership can change between live pages, so use a capture when an export needs a fixed dataset.

Collection admits up to four concurrent inspections per node and a registry of up to 64 nodes. The snapshot collection deadline is eight seconds and live reads have two seconds. Each node checks scan and response budgets before acknowledging a result. When a large live page exceeds the wire budget, reduce the page size or narrow the filter. Inspect `partial` on every page before relying on counts for the whole deployment. The existing [server Connections API](connections.md) has its own request and response contract.
