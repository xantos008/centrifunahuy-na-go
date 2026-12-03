# Connection metrics

Enable the Prometheus endpoint and register the SDK names your applications send in their connect requests. For example, a desktop client that sends `name: "desktop"` can have its own series.

```json
{
  "prometheus": {
    "enabled": true,
    "additional_client_names": ["desktop"],
    "expose_transport_accept_protocol": true
  }
}
```

The `client_name` label on connection and subscription metrics uses an exact match against the built-in SDK names (`js`, `go`, `swift`, `java`, `dart`, `python`, `rust` and `csharp`) and the configured list. An empty name becomes `unnamed`. Every other unregistered name shares the value `unregistered`. An unregistered version also shares a single value. Keep the configured list to stable application names. Changes to the list or to protocol exposure take effect after a server restart.

For the current number of connections per SDK and HTTP version, run this PromQL query:

```promql
sum by (client_name, accept_protocol) (cedrazeka_client_connections_inflight)
```

The accepted counter increases when the server registers an authenticated connection. The inflight gauge falls when the connection is removed. With protocol exposure disabled, both families carry an empty `accept_protocol` label. With it enabled, WebSocket and streaming transports report the negotiated HTTP version (`h1`, `h2` or `h3`), and unidirectional gRPC reports `h2`. Subscription metrics use the client name and channel namespace. In compatibility mode the metric names have the `centrifugo_` prefix. [Public contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md)
