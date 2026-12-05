# Engines: backends and their licenses

Cedrazeka connects to Redis, NATS and PostgreSQL as external services. None of them is bundled with Cedrazeka: the binary, `Dockerfile`, release files and `THIRD_PARTY_LICENSES` contain only the Go client libraries (e.g. `rueidis`, Apache-2.0), not a server. Operators choose and license the backend they run.

| Backend | Server license | Where this project uses it |
|---|---|---|
| Redis 8 | tri-license RSALv2 / SSPLv1 / AGPLv3. RSAL and SSPL are not OSI open-source licenses; AGPLv3 is. Using Redis only for tests does not make its license irrelevant (phase-2 condition C1) | test compose files only (`test/compat`, image pinned in `docs/ai/tooling-lock.md`) |
| Valkey | BSD-3-Clause | planned: library integration job (phase-2 step 2.10) |
| NATS server | Apache-2.0 | test compose files only: compat profiles `n`, `n-raw` (image pinned in `docs/ai/tooling-lock.md`) |
| PostgreSQL | PostgreSQL License | test compose files only: compat profiles `p`, `p-notify` (image pinned in `docs/ai/tooling-lock.md`) |

For per-node map caching, PostgreSQL replica interaction and derived full-state streams, see the [map cache operator guide](map-cache.md).

## Redis topologies tested

Verified black-box against Centrifugo v6.10.3 in the compatibility suite (phase-2 step 2.4), Redis 8.10.3:

| Topology | Address form | Test setup |
|---|---|---|
| Standalone | `redis://user:password@host:6379` | profiles `r`, `r-opt`, `r-lists` |
| Sentinel | `redis+sentinel://user:password@sentinel:26379?sentinel_master_name=mymaster` (credentials are the master's) | 1 master, 2 replicas, 1 sentinel |
| Cluster | plain `redis://user:password@node:6379`; Cluster is detected automatically | 3 masters, no replicas |
| Sharding | `address` array of standalone addresses | 2 standalone Redis |

Sentinel and Cluster tell clients the addresses that the Redis nodes announce. Servers must be able to reach exactly those addresses. In containers this means the nodes must announce the network address the servers use, not 127.0.0.1.

## Redis replicas and sharded Pub/Sub

| Setting | Redis configuration | Requirement |
|---|---|---|
| `replica_client.enabled` | Engine, stream broker, map broker and presence manager | Sentinel or Cluster with eligible replicas |
| `subscribe_on_replica` | Engine, stream broker and map broker | Enable `replica_client.enabled` |
| `presence_read_from_replica` | Engine and presence manager | Enable `replica_client.enabled` and `presence_hash_field_ttl` on Redis 7.4 or newer |
| `sharded_pub_sub_partitions` | Engine, stream broker and map broker | 1–4096 on Redis Cluster 7 or newer. Required for a Redis Cluster map broker. The default 0 keeps ordinary stream Pub/Sub. |
| `use_precomputed_partition_tags` | Engine, stream broker and map broker | `sharded_pub_sub_partitions` must be a power of two from 16 through 4096 |
| `group_sharded_pub_sub_by_node` | Engine, stream broker and map broker | Experimental. Requires positive sharded Pub/Sub partitions. |

Set these options within the applicable `redis` object, including in named broker and presence-manager definitions. Replica reads can lag primary writes, so presence and counts may briefly reflect an earlier state. Stream history and map data operations stay on the primary. Replica subscription offload affects channel delivery connections. Redis Pub/Sub can miss updates during topology changes. Use stream recovery and map resynchronization to catch up.

The server checks the replica and hash-field TTL settings at startup. Verify that every Redis node serving presence supports `HEXPIRE` before using this mode. Channels using the channel-state hook use a separate presence store whose reads prune expired membership on the primary. Other channels on the same presence manager can use replica reads.

Replica clients refresh Redis Cluster topology every five seconds. When the discovered Cluster topology lists no replica for a slot, operations use the slot's primary until a replica is discovered. Sentinel requires an eligible replica for the replica client to start.

With sharded Pub/Sub, the stream or map broker assigns each channel to a partition and places its subscription and data in the same Redis Cluster slot. Precomputed tags spread those partitions evenly across the slot ranges. Node grouping reduces the number of physical subscription connections by sharing them across partitions on the same Redis node. You can enable grouping and precomputed tags together.

Use the same settings on all servers that share a Redis backend. Restart after changing these settings. Enabling or disabling sharded Pub/Sub, changing the partition count, or changing the tag scheme makes previously stored values such as history, map state and idempotency results unavailable at the new keys. Plan these changes around recovery and map reinitialization. Grouping by node preserves key placement. [Pinned scalability guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/scalability.md#L76-L276)

## NATS broker: what changes for clients

Observed black-box against Centrifugo v6.10.3 (phase-2 step 2.5; NATS 2.15.3, Redis presence manager). Ref and Cedrazeka behave the same:

- No history. Namespaces with `history_size`/`history_ttl` still load and the server starts. At runtime, every history-based operation answers `108 not available`: `history`, `history_remove`, subscribe with recovery, cache recovery, `force_positioning`, and fossil delta.
- Publish results carry no `offset`/`epoch`. `version` suppression and `idempotency_key` deduplication do not apply: every publication is delivered.
- Tags filters (`tf`) and presence via the Redis presence manager work as on Redis.
- Raw mode: messages go to and from NATS subjects unchanged, after `channel_replacements`. Tags are not carried. A push's `pub.channel` holds the NATS subject (e.g. `pub.raw-x` for channel `pub:raw-x`). With `allow_wildcards`, a client can subscribe to e.g. `news.*`.

## PostgreSQL broker: what changes for clients

Observed black-box against Centrifugo v6.10.3 (phase-2 step 2.6; PostgreSQL 18.7, PG broker and PG controller, memory presence). Ref and Cedrazeka behave the same:

- **Asynchronous delivery.** Publications reach subscribers through an outbox worker: by polling, or by `LISTEN/NOTIFY` with `use_notify`. A client that subscribes right after a publish can receive that publication as a push. In 50 publish-then-subscribe rounds with 3 publications each, ref pushed 149 of 150 and Cedrazeka 145.
- **Position is always tracked**, including namespaces without history. Publications carry offset/epoch, and `skip_history` does not keep a publication out of history. The subscribe reply on a stream that has no publications yet has no epoch.
- **Meta TTL.** History reads do not refresh it (docs). An expired position is removed by the periodic cleanup (`broker.postgres.cleanup_interval`, default 1m), not at the TTL itself, so it can outlive `history_meta_ttl` by up to that interval. The test configs set 1s; with that, the position resets after the TTL as on Redis. A history read of the reset stream does not create a new position: the next publish starts yet another epoch.
- **Payloads go through JSONB.** The bytes are normalized: `{"text":"x"}` comes back as `{"text": "x"}`. Fossil delta is not applied, so subscribers get full payloads. Use `binary_data` for payloads that must stay byte-exact.
- **Version suppression and idempotency work.** Pushes carry no `version` field.
- **Transactional publishing.** The `cf_stream_*` functions have identical signatures on both servers, and commit/rollback behaves as documented (KD-11, CS-PUB-07).

## Multi-node

Observed black-box against Centrifugo v6.10.3 (phase-2 step 2.7), two nodes sharing one backend. Ref and Cedrazeka behave the same:

- **Redis** (standalone, Sentinel, Cluster, sharding) and **NATS + Redis presence**: publications, join/leave, presence, server API calls by user, and history/recovery all work across nodes. A node stopped gracefully (`docker compose stop`) left the other's `info` list within a second in CS-ENG-03. A killed node's clients leave presence within `presence_ttl` + `client.presence_update_interval`; no leave push is sent for them.
- **PostgreSQL broker:**
  - Multi-node needs `controller` (type `postgres`). Without it the server starts and publications still cross nodes, but nodes do not discover each other: `info` lists only the node asked.
  - Presence uses the default memory manager, so it is per node: each node reports only its own clients. Join/leave pushes do cross nodes.

## Backend outage

Observed black-box against Centrifugo v6.10.3 (phase-2 step 2.8). Ref and Cedrazeka behave the same:

| Broker backend down | API publish | New client subscribe | After the backend is back |
|---|---|---|---|
| Redis | `100 internal server error`, `temporary: true` | connection closed, `3004 internal server error` | works again within seconds |
| NATS | same | succeeds (the client library buffers it during reconnect) | works again |
| PostgreSQL | same | succeeds (local subscription, delivery from the outbox) | works again; the schema must still exist, since servers create it only at startup |

Sentinel failover: after a new master is elected, publishing works again within seconds, and history written before the failover is on the new master (asynchronous replication; nothing was lost in the test). Live delivery is not clean at once: from about 3.5 s to 17.5 s after the failover, about one publication per second did not reach its subscriber, on ref and Cedrazeka alike. Redis PUB/SUB is at-most-once while servers reconnect. Clients that must not miss publications should use history recovery.

Engine configuration and failure behavior are documented in [phase 2](../plan/phase-2.md) as the profiles are verified.

To reduce concurrent reads arriving at the broker or presence manager, see [Singleflight and shared position sync](read-coalescing.md).

## Namespace routing

Select stream brokers, presence managers and map brokers independently. A channel with an empty selector uses the corresponding default component. The stream and presence defaults come from `engine`, with overrides from `broker` and `presence_manager`. The map default comes from `map_broker`.

| Configuration array | Namespace selector | Supported types |
|---|---|---|
| `brokers` | `broker_name` | `redis`, `nats`, `postgres` |
| `presence_managers` | `presence_manager_name` | `redis` |
| `map_brokers` | `map.broker_name` | `memory`, `redis`, `postgres` |

Each named entry has a `name`, an `enabled` flag, a `type` and that backend's configuration. Names must be unique within the array, including after normalization for environment-variable overrides. Any selector that references a missing or disabled entry fails startup validation. Set selectors in `channel.namespaces` for standard or pattern-based namespaces, or in `channel.without_namespace` for ordinary unqualified channels.

```json
{
  "brokers": [
    {"name": "events", "enabled": true, "type": "nats", "nats": {"url": "nats://events:4222", "prefix": "events"}}
  ],
  "presence_managers": [
    {"name": "online", "enabled": true, "type": "redis", "redis": {"address": "redis-presence:6379", "prefix": "online"}}
  ],
  "map_brokers": [
    {"name": "cursors", "enabled": true, "type": "redis", "redis": {"address": "redis-maps:6379", "prefix": "cursors"}}
  ],
  "channel": {
    "namespaces": [
      {"name": "feed", "broker_name": "events", "presence_manager_name": "online", "presence": true},
      {"name": "cursor", "subscription_type": "map", "map": {"mode": "ephemeral", "key_ttl": "60s", "broker_name": "cursors"}}
    ]
  }
}
```

Named NATS routes only support live delivery. Leave history, recovery, positioning and cache-empty proxy settings off on those routes. Raw NATS routes also require join and leave events off. Use Redis or PostgreSQL where clients need a recoverable stream. The named Redis presence manager can also back the preview channel-state hooks. Set channel-state queue options on the effective Redis presence manager.

Use the same routing and physical backend settings across nodes serving a cluster. Use distinct Redis prefixes, NATS subject prefixes and PostgreSQL table prefixes when independent instances share a server. Separate databases or servers can also isolate storage. A logical name can point to the same physical data as another name when the underlying address and prefix are identical.

Named definitions, assignments and namespace routing changes that can remap an active channel require a restart. Moving a namespace does not transfer history, presence or map state. Plan the cutover around re-subscription, history recovery and map reinitialization. Control settings also require a restart.

## Independent controller

Set `controller.enabled` with `controller.type` `redis`, `nats` or `postgres` to use a dedicated backend for node discovery and cross-node commands. For example, `{"controller":{"enabled":true,"type":"nats","nats":{"url":"nats://control:4222","prefix":"control"}}}` sends those operations through NATS. Use the same controller settings on all cluster nodes. Redis and NATS control messages have the delivery guarantees of their Pub/Sub transport.

A controller outage can interrupt discovery and remote commands while healthy data brokers still deliver publications. The node list can retain peers until their discovery information expires. A data broker outage affects operations on its routes while discovery and commands on a healthy controller continue. Test those paths separately when diagnosing a disruption.

With the PostgreSQL controller, set the optional Cedrazeka extension `controller.postgres.replica_dsn` to a single PostgreSQL connection string for outbox polling. For example, set it to `postgres://standby:5432/realtime?sslmode=verify-full`. Keyword/value DSNs are also supported. The corresponding environment variable is `CEDRAZEKA_CONTROLLER_POSTGRES_REPLICA_DSN` (`CENTRIFUGO_CONTROLLER_POSTGRES_REPLICA_DSN` in compatibility mode). An empty value keeps polling on the primary. Restart the server to apply a change.

The replica uses a dedicated pool with the same `controller.postgres.pool_size` limit as the primary pool (eight connections per pool by default) and the controller's TLS settings. Schema and partition maintenance, startup cursor initialization, writes and LISTEN/NOTIFY stay on the primary. If you set `controller.postgres.notify_dsn`, point it at a direct connection to the primary for LISTEN. Allow for replay lag and provision the same controller tables and search path on the standby. A lagging standby delays delivery. An unavailable standby interrupts polling until it recovers or the server restarts with a different configuration. [Routing and compatibility decision](../architecture/adr/0024-undocumented-pro-scope.md)

## PostgreSQL read replicas and broker fan-out

The default and named PostgreSQL stream and map brokers accept the following options inside their `postgres` object.

```json
{
  "dsn": "postgres://primary/realtime",
  "replica": {"enabled": true, "dsn": ["postgres://standby/realtime"]},
  "broker_fanout": {
    "enabled": true, "type": "redis",
    "redis": {"address": ["redis://relay:6379"], "prefix": "realtime"}
  }
}
```

For NATS use `"type":"nats"` and `"nats":{"url":"nats://relay:4222","prefix":"realtime"}`. Keep replica DSNs in the same order on every node. The broker assigns a channel to a SQL shard and uses that shard's replica for outbox polling, stream history (including server API calls) and subscriber map state or stream reads. A lagging replica can therefore delay live delivery and return older history. A failed replica interrupts those routed reads until it is available again. Map writes, transactional publishing, schema maintenance, uncached map reads and map statistics use the primary. [Pinned broker documentation](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/map_subscriptions.md#postgresql-enhancements)

With fan-out, one server polls each shard and forwards committed rows over the configured Redis or NATS connection. The lock ID equals `broker_fanout.advisory_lock_base_id + shard_id`. The built-in bases are 5,067,067,000 for streams and 4,067,067,000 for maps. Configure disjoint ranges for additional brokers using the same database. Startup validation compares the literal primary DSNs. Check aliases for the same database when assigning ranges. Use a session-capable primary endpoint for advisory locks. Each broker may open up to `num_shards` additional primary connections for lock sessions, independently of its data pool.

Cedrazeka stores the last forwarded outbox ID in a primary-side table for each broker storage prefix and encoding. With the default prefix these are `cf_stream_fanout` and `cf_map_fanout` for JSON, or `cf_binary_stream_fanout` and `cf_binary_map_fanout` for binary data. Automatic schema initialization creates the active table. With `skip_schema_init`, provision it with columns `lock_id bigint PRIMARY KEY` and `last_id bigint NOT NULL`, and grant the broker SELECT, INSERT and UPDATE. The first run starts at the current end of the outbox. Successors resume the checkpoint; a crash between forwarding and checkpointing can repeat publications with the same position. Subscribers use stream recovery or map catch-up across a live transport outage. Outbox retention bounds the available replay window.

Enabling fan-out or changing replica order, shard layout or routing settings requires a coordinated restart. Pool sizing and migrations for shared feature storage have a separate configuration. [Shared PostgreSQL storage](postgresql-storage.md)
