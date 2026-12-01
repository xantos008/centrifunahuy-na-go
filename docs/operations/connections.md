# Connection listing and targeted commands

Enable `connections.enabled` on every node and restart to expose `POST /api/connections` and gRPC `Connections`. The setting defaults to false. Requests use the existing server API credentials. Restrict access to trusted backends because the results include connection metadata, immutable labels and token identifiers.

List a single user's active sessions with `{"user":"alice"}`. Add a `label_filter` to narrow the result, or supply just a label filter to search the fleet. Cedrazeka also accepts a CEL `expression` over `user`, `labels` and object-valued `meta`. For example:

```json
{
  "user": "alice",
  "expression": "has(meta.team) && meta.team == 'payments'",
  "label_filter": {"key": "region", "cmp": "eq", "val": "eu"}
}
```

All supplied selectors must match. A blank request or invalid predicate returns API error 107. A failed evaluation for one client excludes that client. Results map client IDs to connection records and include subscribed channels and their sources. JWT summaries contain only `uid` and `issued_at`. An unknown ping latency is reported as −1. Channel presence can be disabled. Each node snapshots its own live clients, so connection changes during a survey can affect the result.

Both outgoing and responding nodes admit up to eight concurrent listings each. The survey deadline is two seconds. Each node scans up to 100,000 candidates. One result can contain up to 10,000 clients and 4 MiB of protobuf data, with conservative per-entry overhead. A request can contain up to 64 KiB. Capacity limits return 111, and transport or node failures fail the request. Callers receive complete results or an error. For large fleets, scope the listing by user or labels. See the [CEL execution limits](channel-authorization.md) for per-client bounds.

## Applying an operation

The `subscribe`, `unsubscribe`, `refresh` and `disconnect` methods accept `label_filter` and `all_users` independently of listing. With a nonempty `user`, the operation is scoped to that user. An empty user targets anonymous clients by default. Set `all_users: true` with an empty user to target all users including anonymous clients. Client ID, session and label selectors narrow the operation further. The disconnect whitelist still excludes the specified clients.

For example, this body for `POST /api/subscribe` subscribes every EU connection carrying the pro tier:

```json
{
  "channel": "pricing",
  "all_users": true,
  "label_filter": {
    "op": "and",
    "nodes": [
      {"key": "region", "cmp": "eq", "val": "eu"},
      {"key": "tier", "cmp": "eq", "val": "pro"}
    ]
  }
}
```

A label filter may be nested up to 64 levels and contain 1,024 nodes and membership values combined. Invalid filters are rejected before dispatch. Fleet-wide control messages scan local clients on every node. Requests with explicit `all_users` produce an info-level `server_api_audit` entry recording the method, the kinds of selectors used, and the outcome. Deploy support across the entire cluster before sending these requests.

[Public contracts and rollout decision](../architecture/adr/0036-connection-targeting-and-status.md)
