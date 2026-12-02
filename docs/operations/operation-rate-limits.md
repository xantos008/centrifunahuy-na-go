# Client operation rate limits

Configure the layers under `client.rate_limit`. All four are disabled by default. This example measures per-connection traffic, enforces a shared RPC budget across nodes and disconnects a client whose commands repeatedly produce protocol errors.

```json
{
  "engine": {"type": "redis"},
  "prometheus": {"enabled": true, "channel_namespace_resolution": true},
  "client": {
    "rate_limit": {
      "client_command": {
        "enabled": true,
        "dry_run": true,
        "default": {"enabled": true, "buckets": [{"rate": 20, "interval": "1s"}]},
        "total": {"enabled": true, "buckets": [{"rate": 100, "interval": "1s"}]}
      },
      "redis_user_command": {
        "enabled": true,
        "redis": {"reuse_from_engine": true},
        "rpc": {
          "method_overrides": [
            {"method": "report", "enabled": true, "buckets": [{"rate": 2, "interval": "30s"}]}
          ]
        }
      },
      "client_error": {
        "enabled": true,
        "total": {"enabled": true, "buckets": [{"rate": 10, "interval": "5s"}]}
      }
    }
  }
}
```

| Layer | Budget shared by | Operations |
|---|---|---|
| `client_command` | One connection, including anonymous clients | Subscribe, unsubscribe, publish, history, presence, presence_stats, refresh, sub_refresh, RPC, map_publish, map_remove, track and untrack |
| `user_command` | All connections for one authenticated user on the serving node | The same operations plus connect |
| `redis_user_command` | All nodes using the same Redis shards, prefix and policy | Authenticated user operations including connect. Cleanup stays local. This layer has per-command limits only. |
| `client_error` | One connection | Client error replies and per-connection cleanup overruns. Internal server errors are exempt. |

## Choosing a policy

Each enabled bucket starts with `rate` tokens and replenishes continuously over `interval`. The interval must be between one second and one hour inclusive and the rate must be positive. Multiple buckets on the same rule must all admit the operation. For example, a short window can constrain bursts while a longer window caps sustained traffic. Validation also checks policies in disabled layers.

Each command gets its own bucket from `default` unless it has an explicit policy. A matching enabled `namespace_overrides` entry for a channel command, or `method_overrides` entry for an RPC method, replaces the base rule. An enabled override with empty buckets uses the layer default. The legacy RPC map `method_override` preserves case and dots in method names, emits a deprecation warning and conflicts with the array form.

The server checks the connection layer, the local user layer and then Redis. Within a memory layer, a permitted command consumes its own budget and then checks `total`. Tokens consumed in an earlier layer remain spent if a later layer refuses the operation. A client sees temporary error `111` on refusal. Clients handling publish or RPC retries should back off long enough for the configured bucket to refill.

Unsubscribe and shared-poll untrack complete even after their own or aggregate budget is exhausted. They still check the memory totals. Repeatedly exceeding a cleanup command's own enforced connection bucket counts toward `client_error`. Exceeding a user bucket or only a total during cleanup does not charge the error budget. An enforced error limit closes the connection with code `3509`, which instructs SDKs to stop reconnecting.

## Storage, rollout and metrics

`user_command` stores at most 4,096 user/rule balances in each of 32 shards. An idle balance can be discarded after its longest interval. A full shard refuses a new balance until a slot is available. Connection balances end with the connection. Node restarts clear its memory balances.

Configure the same ordered Redis shards, database and prefix across the nodes sharing a user budget. Use a distinct prefix for each independent deployment. Set `redis_user_command.redis.address` for dedicated storage or reuse the Redis engine settings as in the example. Each limited operation checks and updates all its intervals in one atomic Redis call. Idle records expire. Changing a rule's buckets selects a fresh Redis balance, so nodes running different policies during rollout may enforce independent budgets. Rate-limit configuration and namespace metric resolution require a process restart.

A Redis check failure returns temporary error `100` in enforcement mode. In dry run the request proceeds. The counter `cedrazeka_rate_limit_redis_errors_total` records either failure. Cleanup commands and anonymous users do not need a Redis check.

Set `dry_run` independently on any layer to consume tokens and count over-limit events while permitting the operation. On the error layer this counts would-be disconnects. Inspect `cedrazeka_rate_limit_client_over_limit_count{layer,command,namespace,dry_run}`. RPC labels include a method name only for a configured override. Namespace labels are empty by default. With `prometheus.channel_namespace_resolution`, configured namespaces use their names, the default namespace stays empty, and unknown namespaces use `?`. Compatibility mode uses the `centrifugo_` metric prefix. [Pinned public contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/rate_limiting.md)
