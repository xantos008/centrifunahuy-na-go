# Connection labels

Put a top-level `labels` object in the connection JWT to attach application-defined strings to that connection. For example, an application could sign this payload with its configured connection-token key.

```json
{
  "sub": "account-42",
  "labels": {"region": "eu", "tier": "standard"}
}
```

When this connection subscribes through the HTTP or gRPC subscribe proxy, the backend receives `{"region":"eu","tier":"standard"}` in the request's top-level `labels` field. Forwarding works with either setting of `include_connection_meta`. An omitted, empty or null labels object produces an unlabeled connection. A label with a non-string value makes the connection token invalid.

Labels belong to each connection. Two devices using the same `sub` can carry different labels. Refresh keeps the original labels. To apply a changed tier or region, reconnect with a newly signed connection token.
