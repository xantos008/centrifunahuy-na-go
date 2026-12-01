# ADR-0033 Forward channel pattern variables to opted-in proxies

Proposed wire design, 2026-12-01. The project owner selected a separate Cedrazeka extension for the proxy requirement in SPEC PRO-18. EXT-18 tracks implementation and acceptance.

## Contract

A proxy destination can opt in with `include_channel_vars: true`, either on a default proxy or on a named proxy. The default is false. Use the setting of the destination actually selected for the callback. In the proposed design the option is available in Cedrazeka naming mode. Startup validation reports an error for an enabled option in Centrifugo compatibility mode.

For example, consider a subscribe proxy handling a channel matched by `/teams/:team/user_:user`. Its HTTP request would contain these fields alongside the normal subscribe fields.

```json
{
  "channel": "/teams/ops/user_42",
  "cedrazeka_channel_vars": {"team": "ops", "user": "42"}
}
```

For gRPC the proposed field is `map<string, string> cedrazeka_channel_vars = 50001` on each applicable Cedrazeka request message. This tag is unused on the target messages at the pinned baseline. Check the descriptor and upstream changes again before allocation. JSON encoding uses the exact snake_case key above. A disabled option, a literal-only pattern or a conventional channel produces an absent JSON field and zero protobuf entries. Captures contain raw channel substrings with no URL decoding, type conversion or substitution in keys or endpoint URLs.

| Callback | Location |
|---|---|
| Subscribe, publish, map publish, map remove, subscription refresh, shared poll refresh | Request for the individual channel |
| Unidirectional and bidirectional subscribe streams | Initial SubscribeRequest, including the nested subscribe request in a stream envelope |
| Channel-state and cache-empty hooks planned in step 4.4 | Per channel event in a batch, or on the single-channel cache-empty request |
| Connect, connection refresh, RPC | No per-channel capture context |

## Resolution and rollout

Carry the selected pattern and captures from the same configuration snapshot used to dispatch the operation. Pending callbacks keep that snapshot through a reload. For event delivery, resolve and attach the captures when constructing the event, and reuse them on retries. Map keys, client-supplied payloads, JWT claims, labels and connection metadata are independent of these captures. A backend can use a capture in its policy after checking the authenticated caller’s identity. Avoid logging capture values or using them as metric dimensions.

Ship the schema and upgrade strict JSON consumers and gRPC bindings before enabling the option on a destination. Older protobuf readers can ignore the added field. Roll back by disabling the per-destination option. The upstream-compatible proxy contract keeps its original field set.

Acceptance requires HTTP and gRPC fixtures covering mid-segment and multiple captures, both subscribe stream envelopes, default and named destinations, disabled or empty maps, static precedence and concurrent reload. Include old-reader decoding and unchanged default and compatibility-mode wire transcripts. Test shared poll without a connection, and add hook coverage when step 4.4 provides the emitters.

The public PRO page describes the captures available to CEL. The pinned proxy schemas carry the original channel and define no capture map. [Channel patterns](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/channel_patterns.md) · [Public proxy schema](https://github.com/centrifugal/centrifugo/blob/v6.10.3/internal/proxyproto/proxy.proto)
