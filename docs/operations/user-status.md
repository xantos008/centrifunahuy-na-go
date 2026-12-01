# User status

Enable Redis-backed last activity and last online timestamps with a dedicated Redis configuration or by reusing the Redis engine settings.

```json
{
  "engine": {"type": "redis"},
  "user_status": {
    "enabled": true,
    "redis": {"reuse_from_engine": true},
    "expire_interval": "720h"
  }
}
```

With a dedicated backend, set `user_status.redis.address` or the corresponding Sentinel or Cluster addresses. Multiple addresses can define separate Redis shards. Use the same Redis topology, shard order and key prefix on each application node that shares users. The default expiry is 30 days. Changing storage settings requires an application restart.

Call `update_user_status` on the client with an empty JSON object when an authenticated user interacts with the application. Cedrazeka uses the connection's user ID. The RPC has no effect for anonymous connections. Set `user_status.disable_for_client` to disable these client requests while retaining the server API and automatic online updates.

The authenticated HTTP and gRPC server API methods `update_user_status`, `get_user_status` and `delete_user_status` accept a `users` array with up to 1,000 nonempty user IDs of at most 1,024 bytes each. A query returns one record for each input in order, including duplicates. The `active` and `online` timestamps are Unix seconds and are omitted when unavailable. The server update can also set an optional custom `state` of at most 1,024 bytes. Set `user_status.state_regex` to validate nonempty values, for example `^(working|away)$`. Omitting `state` or sending an empty string preserves the current value.

An explicit update sets both timestamps. Connect and periodic client presence ticks update only `online`. Both kinds of updates extend the expiry for the entire user record. For uninterrupted retention while connected, set `user_status.expire_interval` comfortably above `client.presence_update_interval` and expected backend latency. Disconnect leaves the last timestamp in place until the next update or expiry. Deletion clears the timestamps and custom state. A renewal already queued at deletion, or the next tick from a connected client, can recreate an online-only record.

Online updates run asynchronously on each application node through a bounded queue of 4,096 events. When it fills, a new event is dropped and a later presence tick can renew the status. The server logs queue saturation and Redis errors. Synchronous status operations return a temporary internal error when Redis fails. Writes and deletions are atomic per user and may partially apply across the requested users during failures. Status uses its own keys under the configured Redis prefix.
