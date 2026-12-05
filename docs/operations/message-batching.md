# Message batching and grouped publications

## Connection writes

Configure the connection writer under `client`. On reload, new connections pick up the configured values. [Settings](../../internal/configtypes/types.go) · [Connection handler](../../internal/client/handler.go)

| Setting | Default | Effect |
|---|---|---|
| `write_delay` | `0` | Collect messages for a transport write for the specified duration. A ready full frame can be sent earlier. |
| `write_with_timer` | `false` | Use a timer to schedule writes. Requires a positive write delay. |
| `queue_shrink_delay` | `0` | When collecting messages with a write delay, zero uses the one-second idle shrink interval. A positive duration overrides it and requires a write delay. A negative duration reclaims spare capacity immediately after a batch. |
| `max_messages_in_frame` | `16` | Maximum messages per transport frame. Set `-1` to fit all currently queued messages. The connection's queue byte limit still applies. |
| `reply_without_queue` | `false` | Write command replies directly. A reply can arrive before earlier buffered pushes. |

## Channel delivery

Set `batch_max_size` or `batch_max_delay` in a namespace or in `channel.without_namespace`. Both default to zero. A batch flushes when either configured threshold is reached. A size-only batch may remain buffered until it fills. Channel windows preserve the order of retained messages. Apply changes to channel batching or its routes with a restart. [Channel writer](../../third_party/centrifuge/client_experimental.go)

For a stream of complete state snapshots, `batch_flush_latest` delivers the latest publication in a window. A map subscription retains the latest update or removal for each key. Join and leave events are delivered in order. The size threshold counts arrivals, including publications superseded in the window. A namespace that enables `batch_flush_latest` must leave `allowed_delta_types` empty. [Mounted stream and map examples](../../internal/app/channel_batching_test.go)

```json
{
  "channel": {
    "namespaces": [
      {
        "name": "quotes",
        "batch_max_size": 16,
        "batch_max_delay": "20ms",
        "batch_flush_latest": true
      }
    ]
  }
}
```

## Grouped writes to the broker

Memory and Redis group publications by default. A single publish on an idle server goes straight to the broker. With two sends active, singles can collect for up to 250 µs. A namespace may set `publication_grouping_max_delay` to wait for other singles even at moderate load. The group is sent when full or when the timer fires. These delays affect when the broker accepts the write. [Node grouping](../../third_party/centrifuge/publication_grouping.go)

An explicit multi-channel broadcast or a run of adjacent publish commands in a server API batch sends immediately. Results retain request order. Each channel retains publication order. A non-publish command separates runs and starts after their preceding publications finish. A parallel batch can execute an earlier RPC while a later publication proceeds. [Server API](../../internal/api/api.go)

On one standalone Redis server, an explicit broadcast sends up to 1,024 plain `PUBLISH` commands or 1 MiB per pipeline, whichever fills first. For stream history, one `EVAL` can write up to 128 destinations within a 1 MiB request, including the script, keys, arguments and RESP framing. A larger publication travels alone. Stream history includes version, delta and idempotency options. The server combines adjacent groups of stream writes and preserves the original execution of mixed groups and singleton tails. Ordinary API batches, queued singles, list history, Sentinel, Cluster and client-side sharding retain their existing paths. [Redis dispatch](../../third_party/centrifuge/publication_grouping.go) · [History writer](../../third_party/centrifuge/broker_redis_history_broadcast.go)

Each history destination returns its own stream position or error. If Redis rejects the grouped command at the permission check before execution, Cedrazeka submits the destinations individually under the same Redis credentials. A failure during a destination's write is reported at its original index. A lost Redis reply can mean that writes already took effect. Cedrazeka reports the failure and leaves retries to the caller. [Redis history contract tests](../../third_party/centrifuge/broker_redis_broadcast_test.go)

For an explicit broadcast, Cedrazeka can reuse the encoded publication across destinations that share the same payload and millisecond timestamp. History writes also share Redis arguments when all encoded publications and history settings in a group match. Each destination retains its own keys and new-epoch candidate. The 1 MiB budget counts the expanded request so that sending a shared payload once still bounds the work Redis performs in one script.

Set `publication_grouping_disabled` to `true` for namespaces that need individual sends. An explicit delay requires an eligible Memory or Redis route with grouping enabled. Redis groups by shard, then by sharded Pub/Sub partition or regular Cluster channel. A list-history publication takes its own call. NATS and PostgreSQL issue individual sends with bounded concurrency across channels. [Redis routing](../../third_party/centrifuge/broker_redis_grouping.go) · [Measured latency and throughput](../plan/phase-7.md#step-75-results)
