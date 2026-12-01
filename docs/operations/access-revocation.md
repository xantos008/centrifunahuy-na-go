# User blocking and token revocation

Cedrazeka ships with user blocking, token ID revocation and token invalidation disabled. Enable each feature independently. Set `enabled: true` for in-memory rules, or select `storage_type: "redis"` or `"database"` to enable the feature with persistent rules.

```json
{
  "user_block": { "enabled": true },
  "token_revoke": {
    "storage_type": "redis",
    "redis": {
      "address": ["redis://redis.internal:6379"],
      "prefix": "realtime-production"
    }
  },
  "user_tokens_invalidate": { "storage_type": "database" },
  "database": {
    "enabled": true,
    "postgresql": { "dsn": "postgresql://realtime@postgres.internal:5432/realtime?sslmode=verify-full" }
  }
}
```

In this example, user blocks live in memory, token IDs are revoked through Redis, and issuance cutoffs are stored in PostgreSQL. All three features can use the same backend. The `database` section is required when any feature selects `database`.

## Server API

Use the authenticated HTTP or gRPC server API. The HTTP API accepts a JSON request at `POST /api/<method>` and also supports the legacy `POST /api` command envelope. Each successful request returns an empty result object. [Server API authentication](server-api-jwks.md)

| Method | Parameters | Effect |
|---|---|---|
| `block_user` | `user`, optional `expire_at` | Disconnect existing sessions for that user and refuse future connections, including identities returned by a connect proxy. |
| `unblock_user` | `user` | Remove the block and allow new connection attempts. |
| `revoke_token` | `uid`, optional `expire_at` | Revoke any connection or subscription JWT whose verified `jti` matches `uid`. |
| `invalidate_user_tokens` | `user`, optional `issued_before`, `channel` and `expire_at` | Reject JWTs for that user with an `iat` strictly below the cutoff. With a channel, the cutoff applies only to subscription tokens for that channel. Omit the channel for a connection-token cutoff. |

```sh
expires_at=$(( $(date +%s) + 3600 ))
curl -sS -X POST http://localhost:8000/api/block_user \
  -H "X-API-Key: ${CEDRAZEKA_HTTP_API_KEY}" \
  -H "Content-Type: application/json" \
  -d "{\"user\":\"account-123\",\"expire_at\":$expires_at}"
```

Use nonempty user IDs and token IDs. User IDs, token IDs and channel names in these requests are limited to 1,024 bytes each. Use unique `jti` values across your token issuers for ID-based revocation, and populate `iat` for cutoff-based revocation. Times are integer Unix seconds. Omit `issued_before` or send zero to use the current time. Omit `expire_at` or send zero to retain the rule indefinitely. Set an expiration in the future to release the rule automatically. While a cutoff is active, a lower cutoff for the same user and channel has no effect. Equal or higher cutoffs replace the expiration.

A blocked connection closes with code `3507`. Revoked tokens are rejected on new connections and subscriptions with error `109`. Cedrazeka reviews active clients on liveness checks, which follow `client.presence_update_interval` (27 seconds by default). The connection closes with code `3005`, or the affected subscription receives unsubscribe code `2501`. Refresh checks apply as soon as the refresh runs. A revoked subscription token used on refresh closes the connection with code `3006` so clients can reconnect and obtain a fresh subscription token.

## Storage and rollout

- **Memory.** The controller distributes rules to other nodes. A restarting node can recover rules from a running peer once the controller discovers it. Keep a joining node out of client rotation until it has discovered its peers and reconciled their rules. Reconciliation runs every five seconds. A full cluster restart clears the in-memory state.
- **Redis.** Set an explicit Redis configuration per feature. All nodes must use the same backend and prefix for that feature. A single standalone, Sentinel-managed or Redis Cluster deployment is supported. Use one configured shard and set Redis persistence and eviction policies according to your retention needs. The feature keeps its rule hash and expiry index under the configured prefix.
- **PostgreSQL.** Use the same database and schema on each node. Cedrazeka initializes `cedrazeka_access_rules` and the expiry index in the configured PostgreSQL search path. Give its database role permission to initialize the schema objects and read and write the rule table. Back up the access rules with the rest of the database.

Deploy matching feature and storage settings to every node before accepting mutations. Changes to active revocation settings require a restart. For rollback, retain the durable keys and table. Nodes running without the feature enabled stop enforcing its rules.

Each feature has room for up to 65,536 rules. In memory, unblock records and superseded-rule versions retained until the earlier rules expire also count toward capacity so nodes can reconcile missed changes, and each partition of the rule table has its own smaller limit. Capacity exhaustion returns API error `111`. Use reasonably short expirations and retain token revocation rules through the affected tokens' remaining validity.

Durable rules are loaded before a node serves clients. Nodes refresh them on changes and periodically while running. If a durable reload fails, checks that depend on the affected rule table fail closed until it can be reloaded. If a mutation returns a temporary internal error, the write may already have reached the store or some nodes. Retry with the original absolute `issued_before` and `expire_at` values. At info level, the `server_api_audit` entry records the method, protocol and result code without raw user IDs, token IDs or channel names. [Design and rollout decision](../architecture/adr/0037-blocking-and-revocation.md)
