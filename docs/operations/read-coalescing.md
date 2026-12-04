# Singleflight and shared position sync

Both settings default to `false`. Use `singleflight.enabled` to coalesce overlapping identical history, presence and presence stats reads on each server node. History reads include automatic recovery. Requests use the same result only while the backend read is in flight. Reads arriving after it completes go to the backend again. The benefit depends on how long backend requests take and how much they overlap, so compare backend request counts and latency under representative traffic.

Use the `shared_position_sync` channel option when many local subscribers use positioning or recovery on the same channel. It shares periodic broker position checks across those subscribers. Existing positioning settings still determine when checks are needed. When the broker reports reliable delivery, the inherited code skips periodic backend checks.

```json
{
  "singleflight": {
    "enabled": true
  },
  "channel": {
    "namespaces": [
      {
        "name": "updates",
        "history_size": 100,
        "history_ttl": "5m",
        "force_recovery": true,
        "shared_position_sync": true
      }
    ]
  }
}
```

Set `shared_position_sync` under `channel.without_namespace` for the default channel options, or under a named namespace, including one selected by a channel pattern.

| Setting | Default env name | Compatibility env name |
|---|---|---|
| `singleflight.enabled` | `CEDRAZEKA_SINGLEFLIGHT_ENABLED` | `CENTRIFUGO_SINGLEFLIGHT_ENABLED` |
| `channel.without_namespace.shared_position_sync` | `CEDRAZEKA_CHANNEL_WITHOUT_NAMESPACE_SHARED_POSITION_SYNC` | `CENTRIFUGO_CHANNEL_WITHOUT_NAMESPACE_SHARED_POSITION_SYNC` |
| Named namespace `shared_position_sync` | `CEDRAZEKA_CHANNEL_NAMESPACES_<NAME>_SHARED_POSITION_SYNC` | `CENTRIFUGO_CHANNEL_NAMESPACES_<NAME>_SHARED_POSITION_SYNC` |

Restart the server to change either setting. A SIGHUP reload rejects changes to the enabled shared-position routes. When enabled, `--watch-config-file` applies valid changes through its usual restart path. [Configuration naming](compat-mode.md) · [Phase 7.1 sources](../research/source-register.md#step-71-sources-checked-on-2026-12-05)
