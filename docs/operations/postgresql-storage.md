# Shared PostgreSQL storage

Set `database.enabled` and `database.postgresql.dsn` to configure the feature database on each participating node. `database.postgresql.pool_max_size` defaults to 16 connections per pool per server process. Each entry in the optional `database.postgresql.replica_dsn` array has the same limit and its own pool. A node with one primary and two replicas therefore has a maximum of 48 connections at the default setting. The pools start without connections and open them on demand. Restart to apply any change to the pool size, DSNs or replica order. [PRO v6.9.0 release notes](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.9.0)

## Pool and migration ownership

| Consumer | Pool | Schema owner and initialization |
|---|---|---|
| Blocking, token revocation and user-token invalidation | Shared primary for initial load, periodic refreshes and writes | At startup the application creates `cedrazeka_access_rules` and its expiry index if absent. Rule loads also delete expired rows in the same primary-side transaction. [Revocation storage](../../internal/pro/revocation/postgres.go) |
| Admin snapshot metadata | Shared primary for creation, lookup, listing and expiry cleanup | The operator provisions `cedrazeka_snapshot.snapshots` and its role before enabling snapshots. Snapshot rows and their retention remain in ClickHouse. [Snapshot provisioning](admin-snapshots.md#provisioning-beta-snapshots) |
| Admin audit PostgreSQL copy | Shared primary for appends and export pagination | The operator provisions `cedrazeka_audit.events`, the append function and grants through the audit migration. [Audit provisioning](admin-access.md#durable-storage-and-retention) |
| Map broker, stream broker and controller | Component-owned pools under their own DSN settings | Their component startup code owns the applicable prefixed storage tables and migration bookkeeping. [Engine topology](engines.md) |
| Asynchronous PostgreSQL consumer | Its own configured database and optional notification pool | The operator provisions the outbox contract for producers. [Consumer implementation](../../internal/consuming/postgresql.go) |

Phase 8 owns device/token storage, push queue storage and the corresponding migrations and roles. The pinned release notes name `cf_migrations` and `cf_queue_migrations` for the upstream migration bookkeeping. Existing Cedrazeka consumers keep the schema owners and SQL objects listed above. Push `read_from_replica` defaults to false and uses the shared `database.postgresql.replica_dsn` array when supported. Current shared storage operations use only the primary, so the configured replica pools stay idle. [PRO v6.9.0 release notes](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.9.0) · [Pinned push replica contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/push_notifications.md#L653-L658)

## Pool statistics

The shared pools publish the following families with the configured product metric prefix and the `pool` label. Cedrazeka uses `primary` and zero-based `replica_0`, `replica_1`, and so on. Labels contain neither addresses nor credentials. [Pinned PostgreSQL metrics](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#L353-L407)

| Metric suffix following `database_pool_` | Type | pgx statistic |
|---|---|---|
| `max_conns` | Gauge | Configured cap |
| `total_conns` | Gauge | Idle, acquired and constructing connections |
| `idle_conns` | Gauge | Connections available to acquire |
| `acquired_conns` | Gauge | Connections currently checked out |
| `acquires_total` | Counter | Successful acquires |
| `empty_acquires_total` | Counter | Successful acquires that waited for a connection |
| `canceled_acquires_total` | Counter | Acquires canceled by context |
| `acquire_wait_seconds_total` | Counter | Cumulative seconds spent waiting for a connection to be released or created on successful acquires |

Pool collection reads in-process pgx statistics, including when a configured database is offline. Revocation still requires reachable, initialized primary storage during startup. The audit copy reports storage failure when it needs to access an unavailable primary. Snapshot readiness and row retention also depend on the separate ClickHouse connection.
