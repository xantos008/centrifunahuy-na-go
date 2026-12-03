# Channel namespaces in Prometheus

Set `prometheus.channel_namespace_resolution` to populate the existing namespace label on channel metrics. The setting is off by default and requires a process restart to change. [Pinned PRO observability guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#channel-namespace-resolution-for-metrics)

```json
{
  "prometheus": {
    "enabled": true,
    "channel_namespace_resolution": true
  }
}
```

| Channel routing outcome | Enabled label value | Disabled label value |
|---|---|---|
| Configured namespace | Configured namespace name | Empty string |
| Match on a slash pattern | Configured namespace name | Empty string |
| Default channel or an operation without a channel | Empty string | Empty string |
| Unknown namespace or unmatched slash pattern | `?` | Empty string |

Pattern parameters and raw namespace prefixes from unknown channels never become label values. The namespace dimension has at most the configured namespace count plus two values for a fixed routing configuration. Each family also has its own existing dimensions. Counters can retain previous namespace series until process restart after a configuration reload. An inflight subscription keeps its original namespace series until cleanup. New subscriptions use the new route immediately, so both series can temporarily appear for the same channel.

## Metric families

Add the `cedrazeka_` prefix to each family below, or `centrifugo_` in compatibility mode. Centrifuge uses `channel_namespace`. The Cedrazeka operation limiter uses its existing `namespace` label. The public PRO guide describes the switch and examples. The pinned OSS library defines the metric families and their producers. [Pinned Centrifuge metrics](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0/metrics.go) · [Pinned OSS server metrics](https://github.com/centrifugal/centrifugo/blob/4b6d86e23452a6fa1bd424ffe4526862efae85b8/internal/metrics/metrics.go) · [Operation-rate limits](operation-rate-limits.md#storage-rollout-and-metrics)

| Producer | Families | Scrape evidence |
|---|---|---|
| Node activity and broker traffic | `node_action_count`, `node_messages_sent_count`, `node_messages_received_count` | Subscription registration and actual broker publication traffic |
| Node publication fanout | `node_tags_filter_dropped_publications`, `node_pub_sub_lag_seconds`, `node_broadcast_duration_seconds` | Accepted and filtered publications |
| Client command completion | `client_command_duration_seconds`, `client_command_duration_seconds_histogram`, `client_num_reply_errors`, `client_num_server_unsubscribes` | Successful and rejected subscribe commands, channel-free connect and server-initiated unsubscribe. The duration Summary is deprecated and absent with native histograms. |
| Client subscription lifecycle | `client_subscriptions_accepted`, `client_subscriptions_inflight` | Subscription acceptance, forced unsubscribe, and disconnect and unsubscribe across a live route reload |
| Client history recovery | `client_recover`, `client_recovered_publications` | Recovering subscribe replies. The recovery-size histogram requires `prometheus.recovered_publications_histogram`. |
| Transport message volume and bytes | `transport_messages_sent`, `transport_messages_sent_size`, `transport_messages_received`, `transport_messages_received_size` | Client commands, replies and publication pushes |
| Broker suppression | `broker_publish_suppressed_count`, `map_broker_publish_suppressed_count`, `map_broker_remove_suppressed_count` | Duplicate server API publishes and map publishes and removals |
| Shared poll worker | `shared_poll_cycle_duration_seconds`, `shared_poll_cycle_work_duration_seconds`, `shared_poll_handler_duration_seconds`, `shared_poll_sem_wait_duration_seconds`, `shared_poll_handler_error_count`, `shared_poll_items_count`, `shared_poll_publish_count` | Tracked items via WebSocket, a timer refresh through the HTTP proxy, its failure and recovery, and a direct API publish |
| Shared poll notifications | `shared_poll_notify_count`, `shared_poll_dropped_notify_count` | Source inventory. The standalone server excludes the relay, so the notifier and queue overflow were outside the mounted scrape test. |
| Server client operation limiter | `rate_limit_client_over_limit_count` | Dry-run overruns on configured, default and unknown subscriptions |

Connection and disconnect metrics, transport frame-size histograms, API and RPC request metrics, proxy metrics, broker metrics by instance and process metrics have their own dimensions. Their declarations have no channel namespace dimension.

## Regression checks

The mounted memory-engine tests drive WebSocket connections and authenticated HTTP API calls, then parse the server's `/metrics` response. Four valid stream subscriptions produce three namespace series when resolution is enabled and one series when disabled. Four unknown channels collapse to a single value on the error series. Slash-pattern captures aggregate under the configured namespace. The live reload test remaps the same path from `before` to `after`, proves that both counter series increment, and verifies that disconnect and unsubscribe return both gauge series to zero. [Mounted regression tests](../../internal/app/namespace_metrics_test.go)

The tests passed ten consecutive runs and three race-detector runs, covering 28 inherited families and the server limiter. The enabled scrape checks ran in both naming modes.

```sh
go test ./internal/app -run '^TestAppNamespaceMetric' -count=10
go test -race ./internal/app -run '^TestAppNamespaceMetric' -count=3
```
