# Publication filters and channel hooks

## Filter deliveries for an individual subscriber

Return a `server_tags_filter` in a subscription JWT or subscribe proxy response. For a server-side subscription, set it in the connection JWT or connect proxy result under `subs.<channel>.server_tags_filter`. For example, an application can authorize a subscriber to receive publications tagged with its team.

```json
{"key": "team", "cmp": "eq", "val": "engineering"}
```

Set publication tags in the server API or map broker. The broker applies the server filter before any allowed client filter, including during stream and cache recovery and map state, catch-up, live and removal delivery. A client with a filtered subscription receives error 103 for a history command on the channel. A client without a subscription can still read unfiltered history if its independent history permissions allow that. Delta compression is disabled for filtered subscriptions. [Pinned filter contract and operators](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/server_tags_filter.md)

Return a replacement filter in a subscription refresh JWT or sub-refresh proxy response. An omitted filter keeps the current rule. A broker stream takes the changed rule immediately. A map subscription needs a fresh state sync. A stream already using delta must renegotiate its subscription.

Cedrazeka also enforces a backend filter on publications sent directly by a unidirectional or bidirectional gRPC subscribe stream proxy. The initial result installs the rule before the first publication. A valid subscription refresh JWT can install the first filter or replace the active rule. The same stream stays open. A malformed update keeps the prior rule. The reader completes an already admitted write before the refresh takes effect. Each new subscription starts with its own rule. Direct streams accept server-controlled filters and retain the existing protocol restriction on client-provided filters. The direct evaluator accepts up to 1,024 nodes and 64 levels and uses decimal comparison for numeric tags. The same bounds apply when validating a filter before changing token-based subscription permissions on refresh.

## Populate an empty cache

Set `channel.proxy.cache_empty.endpoint` and enable `cache_empty_proxy_enabled` in the relevant namespace. Use `cache_empty_proxy_name` to select a named destination. Configure the normal HTTP or gRPC timeout and transport credentials. The backend receives the channel name without subscriber identity. Publish the initial value before returning `{"result":{"populated":true}}`. The recovering subscription can then read the cache once more. Return `{"result":{}}` when no value is available. The client receives disconnect code 3004 on callback failure.

Cedrazeka checks unfiltered history first so a filter hiding all entries does not trigger a refill. Concurrent misses for one channel and proxy share one outstanding request on each node. A node accepts up to 128 distinct outstanding misses. A request over that limit follows the callback failure path. Separate nodes can request the same value. Make population idempotent and instrument the backend by destination. Server proxy metrics use method `cache_empty`. [Pinned cache hook](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/event_hooks.md#cache-empty-events)

## Receive occupied and vacated events (preview)

```json
{
  "engine": {"type": "redis"},
  "channel": {
    "proxy": {"state": {"endpoint": "https://backend.example/channel-state", "timeout": "1s"}},
    "namespaces": [{"name": "chat", "presence": true, "state_proxy_enabled": true}]
  }
}
```

The effective presence manager must use Redis. A separate Redis presence manager may serve an application with a different broker. The default destination supports HTTP and gRPC. The first live member starts an occupancy period. The last departure schedules a vacancy after `vacated_event_delay` (default 5s). A member returning within that interval cancels the vacancy. If a node exits unexpectedly, Redis presence expiry starts the vacancy delay. The worker reports the event timestamp in Unix milliseconds. [Pinned event hook](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/event_hooks.md#channel-state-events)

Return `{"result":{}}` after processing the entire `events` batch. A transport failure, application error or missing result leaves the batch available for retry. Handle duplicates. Delivery is best effort. A Redis partition keeps up to 4,096 undelivered events and sends batches of up to 64. Under pressure it evicts the oldest entries. Cedrazeka uses exponential backoff with jitter from an initial ceiling of 250 ms up to 30 s. Monitor the `channel_state` method in the proxy duration and error metrics. A persistent backlog warrants a presence reconciliation through the server API.

Set `channel_state.num_partitions` (default 128, Cedrazeka range 1–1,024) and `channel_state.vacated_event_delay` under `engine.redis` or the effective `presence_manager.redis`. Enabled namespaces use a separate Redis key layout. Plan placement before enabling the preview. Use a noeviction or volatile-key eviction policy. Drain affected clients before a rollout that changes routing, key prefix, shard count or partition count. A change to these settings can strand pending events. Active hook routing and storage settings require a restart. [Storage and rollback](../architecture/adr/0034-channel-state-events.md)
