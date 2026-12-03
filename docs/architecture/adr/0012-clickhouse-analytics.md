# ADR-0012: ClickHouse analytics pipeline

- Status: accepted for export storage, delivery and dashboard reads in steps 6.5–6.7
- Date: 2026-11-15
- Feature IDs: PRO-03, PRO-07, PRO-01.19

## Context
The docs specify:
- export of connections, subscriptions, operations, publications and notifications;
- native TCP DSNs, optional cluster;
- per-export `max_buffer_size`, `flush_interval`, `flush_size`, `ttl`;
- dropping on a full buffer, with a drop metric;
- automatic schema creation and migration;
- snapshots stored in ClickHouse.

The [pinned analytics guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/analytics.md) shows example local and distributed DDL and a migration for v6.8.2. PRO-OQ-10 records the limits of these examples.

## Decision
- `github.com/ClickHouse/clickhouse-go/v2` (Apache-2.0), native protocol, batch insert.
- One bounded FIFO and worker per export type. The FIFO allocates blocks of 128 slots on demand. Admission holds a short queue lock and performs no database I/O. Outstanding rows include the batch awaiting acknowledgment. A full queue drops the newest row and increments `..._drop_count`.
- Our own versioned schema: MergeTree, `PARTITION BY toYYYYMMDD(time)`, `TTL` from config, `*_distributed` tables when a cluster is set. Schema version table, forward-only migrations.
- PII controls: the documented `export_users` / `export_channels` / header allowlists, plus our own documented extension for field suppression (known-differences).

## Producer boundaries

The node observes an accepted local publish at the originating node, independently of subscriber fan-out. Direct subscribe-stream writes use their own observer. Periodic sampling takes a snapshot of one hub shard at a time and releases the shard lock before projection. A separate command-completion observer supplies typed errors and unidirectional connection metadata for analytics while preserving the original callbacks used by admin trace and rate limiting. The pinned fork and upstream revision checked in step 6.6 lacked these observation points. [Upstream node](https://github.com/centrifugal/centrifuge/blob/7cc792c292fbd6c0d2612abf37fe7b3f855ca573/node.go) · [Upstream hub](https://github.com/centrifugal/centrifuge/blob/7cc792c292fbd6c0d2612abf37fe7b3f855ca573/hub.go)

Each worker retries once immediately and keeps an unacknowledged batch for its next cycle. An ambiguous acknowledgment can produce duplicates. The shutdown budget bounds the final drain, counts outstanding rows and cancels checked-out native connections, including an incomplete handshake. [Delivery semantics](../../operations/clickhouse-analytics.md#buffering-outages-and-shutdown)

## Alternatives
- Kafka in front of ClickHouse: more infrastructure; not in the docs. Rejected.

## Sources
docs/pro/analytics.md, docs/pro/admin_ui.md.

## Dashboard reads

Use native ClickHouse queries with a fixed set of fields, bound filter values and the server's deployment scope. Share the verified database and distributed-table selection with the writer. Bound the total request time, concurrent reads, scan volume and response size. Materialize operation counts per scope and second as a MergeTree aggregate projection. Its lifecycle follows the source parts, including TTL merges. Late data goes into its original event-time bucket. The optimizer can combine historical parts with and without the projection. Keep the public admin features on Cedrazeka-owned routes under the versioned extension prefix. [Admin contract](0025-admin-api-contracts.md) · [ClickHouse projections](https://clickhouse.com/docs/data-modeling/projections)
