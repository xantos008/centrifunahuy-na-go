# Map cache and full-state subscriptions

Enable a cache under `map_broker.cache` or on an enabled entry in `map_brokers`. Each node maintains its own cache for each selected broker. The underlying map subscription protocol is experimental. The cache defaults to off. [Pinned public contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/map_subscriptions.md) · [Configuration](../../internal/configtypes/map_cache.go)

| Setting | Default | Effect |
|---|---:|---|
| `max_channels` | 10,000 | Evicts the least recently accessed available channel on admission. `-1` disables eviction by channel count. |
| `idle_timeout` | 5m | A positive timeout must be at least one second. A negative duration disables idle eviction. |
| `sync_interval` | 30s | Reconciles retained channels with primary storage after missed broker notifications. |
| `sync_concurrency` | 64 | Bounds simultaneous primary loads and reconciliations per cache. Readers of the same cold channel share the load. |
| `sync_batch_size` | 1,000 | Requests this many state entries or stream updates per primary read during bootstrap and reconciliation. Redis unordered scans use a count hint. |
| `load_timeout` | 5s | Bounds a load or reconciliation, including waiting for a worker slot. |
| `stream_size` | 1,000 | Limits retained changes per channel. A positive namespace `map.stream_size` takes precedence. |

Zero selects the default for each of these seven settings. A cache owns a broker subscription while it retains a channel. It also tracks ordinary map subscriptions, so cache eviction preserves delivery to connected clients. Primary loads establish the initial position. For stream-backed maps, workers replay contiguous changes, including removals, from that position. If the epoch changes or the backend has trimmed past a gap, workers reload state. Ephemeral maps have no recovery log, so workers reread state. A live notification updates the cached publication before the node forwards it to its subscribers or joins the bounded queue for an in-progress reconciliation. [Cache](../../internal/mapcache/broker.go) · [Primary reconciliation](../../internal/mapcache/sync.go)

Strong state and stream reads go directly to the primary. Subscription reads can use the local cache. A forward stream request outside its retained window falls back to primary storage. With a PostgreSQL replica configured, cache loads and periodic checks still use the primary. A backend outage can delay convergence until a successful reconciliation. Per-key subscriptions keep their server-side tags filter through state pagination, stream catch-up and live delivery. [Replica routing](../../internal/pgmapbroker/pgmapbroker.go) · [Mounted Redis and PostgreSQL tests](../../internal/app/map_cache_integration_test.go)

Cedrazeka budgets **128 MiB per configured broker cache on each node** for retained entries, queued notifications, stream history and estimated metadata. This accounting budget also applies when channel-count and idle eviction are disabled. Process RSS also includes serialization buffers, application state and runtime overhead. Under pressure an ordinary read can use the primary. A derived subscription that cannot pin a complete snapshot returns an error. Account for each configured cache, temporary read buffers and serialized frames when sizing the process. [Budget and snapshot state](../../internal/mapcache/state.go)

## Derived full-state streams

The following example delivers the complete `cursor:room` map on `frame:cursor:room`. Configure subscriber permissions on the derived stream for everyone entitled to see **all** entries. An existing grant or filter on a per-key map does not authorize or filter the aggregate. Use the usual token or proxy grants for the derived namespace.

```json
{
  "map_broker": {"type": "memory", "cache": {"enabled": true}},
  "channel": {
    "namespaces": [
      {
        "name": "cursor",
        "subscription_type": "map",
        "map": {
          "mode": "ephemeral",
          "key_ttl": "60s",
          "full_state_channel_prefix": "frame:",
          "full_state_tick_interval": "250ms"
        }
      },
      {"name": "frame", "allowed_delta_types": ["fossil"]}
    ]
  }
}
```

Prefix the complete source channel name. Each configured prefix must be unique and prefixes must not overlap. The source must use a cache-enabled map broker and the destination must resolve to a stream namespace allowing Fossil. Pattern routes are resolved again for the actual subscription. Changes to active cache configuration, cache routing, source retention, prefix or tick interval require a restart. [Startup validation](../../internal/config/map_cache.go) · [Reload rules](../../internal/app/map_cache_reload.go)

Subscribe using an ordinary stream subscription with `delta: "fossil"`. The successful subscribe reply includes the current snapshot as a JSON array of key/value pairs sorted by key. Empty maps produce `[]`. Map values for this stream must be JSON. An invalid value prevents a new snapshot from being issued until it is removed or replaced. Each node publishes changed frames locally at the configured interval, which defaults to 250 ms. Reconnecting establishes a fresh snapshot. A late subscriber can receive a full frame before subsequent Fossil patches. A derived subscription with a tags filter is denied. [Full-state delivery](../../internal/app/map_full_state.go) · [Wire and SDK tests](../../internal/app/map_full_state_test.go)

While a derived channel has an active ticker its source is pinned against eviction. After the last subscriber leaves, the scheduler releases the pin following the 30-second idle grace period. When pins temporarily raise the channel count above the ordinary limit, the cache evicts released excess entries even if idle eviction is disabled. A cache pin remains subject to the broker's memory budget. [Application lifecycle](../../internal/app/app.go) · [Public client example](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/map_subscriptions.md#client-usage)
