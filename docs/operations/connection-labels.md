# Connection labels

Put a top-level `labels` object in the connection JWT to attach application-defined strings to that connection. For example, an application could sign this payload with its configured connection-token key.

```json
{
  "sub": "account-42",
  "labels": {"region": "eu", "tier": "standard"}
}
```

For a tokenless connection authenticated by the connect proxy, the backend supplies the labels in its response. The HTTP response below and the corresponding gRPC `ConnectResult` attach the same labels as the JWT above.

```json
{"result":{"user":"account-42","labels":{"region":"eu","tier":"standard"}}}
```

When a client presents a JWT, token verification determines the outcome and the connect proxy is skipped. When an authenticated connection subscribes through the HTTP or gRPC subscribe proxy, the backend receives the connection's labels in the request's top-level `labels` field. Forwarding works with either setting of `include_connection_meta`. An omitted, empty or null labels object produces an unlabeled connection. A non-string label value causes the JWT or HTTP connect reply to be rejected.

Labels belong to each connection. Two devices using the same user ID can carry different labels. Refresh keeps the original labels. To apply a changed tier or region, reconnect with updated labels from the configured authentication source.
