# Connection metrics

Enable the Prometheus endpoint and register the SDK names your applications send in their connect requests. For example, a desktop client that sends `name: "desktop"` can have its own series.

```json
{
  "prometheus": {
    "enabled": true,
    "additional_client_names": ["desktop"],
    "expose_transport_accept_protocol": true,
    "client_labels": ["region", "tier"]
  }
}
```

The `client_name` label on connection and subscription metrics uses an exact match against the built-in SDK names (`js`, `go`, `swift`, `java`, `dart`, `python`, `rust` and `csharp`) and the configured list. An empty name becomes `unnamed`. Every other unregistered name shares the value `unregistered`. An unregistered version also shares a single value. Keep the configured list to stable application names. Changes to the list or to protocol exposure take effect after a server restart.

For the current number of connections per SDK and HTTP version, run this PromQL query:

```promql
sum by (client_name, accept_protocol) (cedrazeka_client_connections_inflight)
```

The accepted counter increases when the server registers an authenticated connection. The inflight gauge falls when the connection is removed. With protocol exposure disabled, both families carry an empty `accept_protocol` label. With it enabled, WebSocket and streaming transports report the negotiated HTTP version (`h1`, `h2` or `h3`), and unidirectional gRPC reports `h2`. Subscription metrics use the client name and channel namespace. In compatibility mode the metric names have the `centrifugo_` prefix. [Public contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md) · [Channel namespace resolution and metric families](namespace-metrics.md)

## Client labels

Select connection labels from the verified JWT or the connect proxy with `prometheus.client_labels`. The example exports `app_region` and `app_tier`. The `app_` prefix keeps these dimensions distinct from built-in labels. Missing or empty values appear as `""`. The original connection labels remain available to CEL, proxies and inspection. The default empty list omits the `app_*` dimensions. Restart the server to change the list. [Public client label contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#client-labels-as-prometheus-dimensions)

```promql
sum by (app_region, app_tier) (cedrazeka_client_connections_inflight)
```

The dimensions apply to connection and subscription lifecycle metrics, client command duration, reply errors, server unsubscribes and disconnects, recovery and ping/pong metrics, and transport message count, size and frame-size metrics. Optional instruments such as the recovered-publications histogram only appear when enabled. Aggregate across the `app_*` labels for a total comparable to the disabled configuration. [Metric declarations](../../third_party/centrifuge/metrics.go)

- Configure up to four unique keys. Each key must match `[A-Za-z_][A-Za-z0-9_]{0,63}`. Configuration rejects common names for personal identifiers, channels, sessions, and credentials.
- Each process admits the first 16 distinct safe values per configured key. Safe values contain 1–64 ASCII letters, digits, underscores, dots or hyphens. Unsafe values, the reserved literal `other`, and additional values use `other`.
- Each process admits up to 64 distinct nonempty tuples after per-key normalization. A new tuple after saturation maps every nonempty value to `other` and keeps empty values empty. A previously admitted tuple keeps its series through disconnect and reconnect. The budgets reset on process restart.
- With `k` configured keys, each combination of built-in metric labels can have at most `64 + 2^k` client-label tuples. The second term accounts for every combination of present and absent keys, including the completely empty tuple. Two keys therefore allow up to 68 tuples per built-in label combination. Histogram buckets and other built-in dimensions add their own series.

Choose labels sourced from trusted, finite vocabularies such as deployment region or service tier. Operators are responsible for keeping user, channel, session and request identifiers, tokens, credentials and other sensitive values out of the selected fields. The key checks and cardinality guard cannot determine what a value means. Admission order can differ between nodes and restarts, so keep the intended vocabularies and their combinations within the budgets for consistent dashboards.

The mounted memory-engine tests observed 68 series per connection and subscription lifecycle family after 69 clients filled the tuple budget and exercised every presence combination. With 96 distinct users, channels and label pairs connecting concurrently, the same families each produced 17 series. All inflight series returned to zero after disconnect. [Mounted regression tests](../../internal/app/client_label_metrics_test.go)
