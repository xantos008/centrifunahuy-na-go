# Experimental Shared Poll

Use Shared Poll when several clients watch overlapping sets of keys and the application can return their current values in batches. The refresh proxy remains the source of truth. Clients subscribe with type 4 and track keys with the existing signed track grants. Each node polls just the keys its own connections track. The options below are opt-in. The public JavaScript client supports this experimental protocol. [Pinned public guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/shared_poll.md)

This example assumes the existing client authentication and an HMAC signing secret supplied through `CEDRAZEKA_SHARED_POLL_HMAC_SECRET_KEY`.

```json
{
  "shared_poll": {
    "notification": {
      "enabled": true,
      "type": "redis",
      "redis": {"address": "redis://127.0.0.1:6379"},
      "batch_max_size": 32,
      "batch_max_delay": "50ms"
    }
  },
  "channel": {
    "proxy": {"shared_poll_refresh": {"endpoint": "http://127.0.0.1:3000/poll"}},
    "namespaces": [{
      "name": "quotes",
      "subscription_type": "shared_poll",
      "allow_subscribe_for_client": true,
      "allowed_delta_types": ["fossil"],
      "shared_poll": {
        "mode": "versioned",
        "keep_latest_data": true,
        "refresh_interval": "1s",
        "backpressure_max_interval": "8s"
      }
    }]
  }
}
```

## Initial data and deltas

With `keep_latest_data`, a versioned track reply can immediately carry values newer than the client's stored versions. Equal versions produce no repeat delivery. Versionless polling uses retained values for change detection and delta delivery. A client that negotiates Fossil and holds the matching previous version can receive a patch. An initial value, a missing base or a patch that would cost more than the full value uses a full publication. [Mounted WebSocket and SDK tests](../../internal/app/shared_poll_latest_data_test.go)

Cedrazeka limits retained Shared Poll payloads to **128 MiB per node**, shared across namespaces. A replacement that cannot fit releases the old value and retains version information. Clients can obtain a full value from the backend. Removing the last tracker releases the key's cached data. This budget counts payload bytes. Connection state, queued messages, temporary serialization buffers and Go runtime overhead also consume memory. [Payload accounting](../../third_party/centrifuge/shared_poll_cache.go)

## Notifications

After committing a backend change, publish a UTF-8 JSON envelope to the Redis channel or NATS subject used by every node in the deployment.

```json
{"items":[{"channel":"quotes:market","key":"EUR"}]}
```

The default name is `shared_poll_notify`. A configured backend prefix is concatenated literally. On Redis use ordinary `PUBLISH`, including on Cluster. With multiple independent Redis shards the notification source uses the first configured shard. On NATS set `type` to `nats` and configure `nats.url`. Give the application publish access and server nodes subscribe access to that deployment's topic. The signal carries routing information. Each node filters keys against local tracking and fetches current values through its configured refresh proxy. Periodic polling continues during an interruption and repairs missed hints. [Subscriber lifecycle](../../internal/app/shared_poll_notification.go)

`batch_max_size` counts distinct keys per channel. `batch_max_delay` starts with the first hint. Both default to zero, which dispatches immediately. A configured size alone uses the ordinary refresh interval as its time limit. A delay alone collects until the timer fires. With both set, the first threshold flushes the batch. Each namespace can override either global default, including setting it to zero. A node accepts envelopes up to 256 KiB and 4,096 items, and caps each channel queue and pending batch at 4,096 keys. Excess queued signals can be dropped. An enabled source must initialize successfully at startup. After a successful start the subscriber reconnects in the background. Configure backend, channel and credentials at startup. Changing the active notification source requires a restart. Namespace polling and batching settings take effect when the channel worker is next created.

## Adaptive polling

`backpressure_max_interval` defaults to zero. Set a ceiling at or above the ordinary refresh interval (10 s by default). A channel worker measures elapsed cycle time after subtracting intentional spacing between backend batches. Below 50% utilization the interval recovers by a quarter each cycle down to the ordinary interval. Between 50% and 100% the next interval targets twice the measured work time. Above 100% it doubles the current interval up to the ceiling. Each channel adapts independently. Notification polls share the backend concurrency limit with periodic polls.

Compare `shared_poll_cycle_duration_seconds` with `shared_poll_cycle_work_duration_seconds` under the configured metric prefix. Use the `trigger` label on `shared_poll_handler_duration_seconds`, `shared_poll_handler_error_count` and `shared_poll_sem_wait_duration_seconds` to separate timer and notification calls. Check `shared_poll_dropped_notify_count` when ordinary polling is healthy but hints are delayed. [Metric definitions](../../third_party/centrifuge/metrics.go)
