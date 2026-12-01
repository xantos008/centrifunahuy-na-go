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

Mapping keys start with an ASCII letter or underscore and may also contain digits after the first character. Use dots for nested fields, numeric segments for array indexes, and a backslash for a literal dot or reserved operator in a field name. JSON configuration requires doubling the backslash. In multi-provider mode, put these mappings on the selected connection provider. [Multiple JWKS providers](jwks-providers.md)

Non-empty mappings under `client.subscription_token` fail configuration validation.

For a tokenless connection authenticated by the connect proxy, the backend supplies the labels in its response. The HTTP response below and the corresponding gRPC `ConnectResult` attach the same labels as the JWT above.

```json
{"result":{"user":"account-42","labels":{"region":"eu","tier":"standard"}}}
```

When a client presents a JWT, token verification determines the outcome and the connect proxy is skipped. A non-string value in the direct labels object causes the JWT or HTTP connect reply to be rejected.

HTTP and gRPC backends receive the connection’s labels in the top-level `labels` field on subscribe, publish, RPC, refresh, sub_refresh, map_publish and map_remove requests. The initial subscribe request on a gRPC stream also carries them. Labels are forwarded with either setting of `include_connection_meta`. For an unlabeled connection the HTTP request omits the field and the gRPC request contains no label entries.

Labels belong to each connection. Two devices using the same user ID can carry different labels. Refresh keeps the original labels. To apply a changed tier or region, reconnect with updated labels from the configured authentication source.

## Optional label limits

Cedrazeka can enforce independent limits on each new connection. All three default to zero (disabled). A positive limit includes its boundary. Negative values fail configuration validation. For example, to allow up to 16 labels with keys up to 64 bytes and values up to 256 bytes.

```json
{"client":{"label_limits":{"max_count":16,"max_key_bytes":64,"max_value_bytes":256}}}
```

The check uses UTF-8 bytes after decoding and the final string map after claim mapping. A direct label replaced by a mapped claim counts once. For arrays and objects mapped into labels, the size applies to the resulting JSON text. A rejected connection keeps no partial set of labels. A JWT over a configured limit gets the invalid-token disconnect. An oversized connect-proxy result returns the internal-server-error response and logs the exceeded limit without its contents. A reload applies to subsequent connections, including reconnects. Existing connections keep their labels.

## Mapping claims to connection metadata (beta)

Use `client.token.meta_from_claim` when a backend needs a JSON value such as a permissions array. The list uses the same key and dotted-path syntax as `labels_from_claim`.

```json
{"client":{"token":{"meta_from_claim":[{"key":"permissions","value":"identity.permissions"}]}}}
```

With a direct `meta` of `{"team":"ops","permissions":["read"]}` and an `identity.permissions` claim of `["write"]`, the result is `{"team":"ops","permissions":["write"]}`. A matching path replaces the whole field and keeps its JSON type, including null. A missing path leaves the original field in place. With mappings configured, an absent or non-object direct claim starts from an empty object.

A proxy receives metadata when its `include_connection_meta` setting is enabled. Connections opened with mapping enabled retain their merged metadata across JWT and backend refresh. Reconnecting applies the current verifier configuration. Connections opened without mappings retain the existing direct-metadata refresh behavior. Subscription tokens do not support metadata mapping.
