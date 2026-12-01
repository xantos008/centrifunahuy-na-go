# Connection labels

Put a top-level `labels` object in the connection JWT to attach application-defined strings to that connection. For example, an application could sign this payload with its configured connection-token key.

```json
{
  "sub": "account-42",
  "labels": {"region": "eu", "tier": "standard"}
}
```

To derive labels from claims already issued by your identity provider, configure the connection-token verifier. For example, this configuration reads one nested field and the first element in an array.

```json
{
  "client": {
    "token": {
      "labels_from_claim": [
        {"key": "region", "value": "deployment.region"},
        {"key": "tier", "value": "account.tiers.0"}
      ]
    }
  }
}
```

With direct labels `{"region":"eu","tier":"standard"}` and the claim `{"deployment":{"region":"us"}}`, the result is `{"region":"us","tier":"standard"}`. Each matching path overrides the direct label with the same key. Missing paths preserve the direct value, if present. A matched JSON null produces an empty string. Numbers and booleans become strings, and arrays and objects retain their JSON text.

Mapping keys start with an ASCII letter or underscore and may also contain digits after the first character. Use dots for nested fields, numeric segments for array indexes, and a backslash for a literal dot or reserved operator in a field name. JSON configuration requires doubling the backslash. Non-empty mappings under `client.subscription_token` fail configuration validation.

For a tokenless connection authenticated by the connect proxy, the backend supplies the labels in its response. The HTTP response below and the corresponding gRPC `ConnectResult` attach the same labels as the JWT above.

```json
{"result":{"user":"account-42","labels":{"region":"eu","tier":"standard"}}}
```

When a client presents a JWT, token verification determines the outcome and the connect proxy is skipped. When an authenticated connection subscribes through the HTTP or gRPC subscribe proxy, the backend receives the connection's labels in the request's top-level `labels` field. Forwarding works with either setting of `include_connection_meta`. A connection without direct or mapped labels is unlabeled. A non-string value in the direct labels object causes the JWT or HTTP connect reply to be rejected.

Labels belong to each connection. Two devices using the same user ID can carry different labels. Refresh keeps the original labels. To apply a changed tier or region, reconnect with updated labels from the configured authentication source.
