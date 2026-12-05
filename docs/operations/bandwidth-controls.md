# Bandwidth controls

Configure these controls per channel namespace. The same settings are available under `channel.without_namespace` for unnamespaced channels. Each feature is disabled by default.

```json
{
  "channel": {
    "namespaces": [
      {
        "name": "state",
        "allowed_delta_types": ["fossil"],
        "keep_latest_publication": true,
        "delta_publish": true,
        "allow_channel_compaction": true
      },
      {
        "name": "cursors",
        "client_publish_debounce_interval": "50ms"
      }
    ]
  }
}
```

The example shows the bandwidth settings. Apply your existing namespace authorization and publication settings separately.

## Fossil deltas for at-most-once stream subscriptions

`keep_latest_publication` keeps one full publication per active local stream channel as a potential delta base. This enables delta compression without history, positioning or recovery. A subscriber requests `delta: "fossil"` in `SubscribeRequest`, which requires `allowed_delta_types: ["fossil"]`. Mark publications with the API `delta` flag, or set `delta_publish` to mark publications in the namespace by default. Subscriptions using a tags filter receive full payloads. Treat this option as a bandwidth control for live delivery. Recovery still depends on the channel's recovery configuration. [Pinned bandwidth guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/bandwidth_optimizations.md#delta-compression-for-at-most-once) · [Delta negotiation and publishing](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/delta_compression.md)

The server confirms negotiation in `SubscribeResult.delta`. In live pushes, `Publication.delta` is true only when `data` contains a Fossil patch against the preceding publication. The first publication received after each successful subscription or reconnect carries a full payload. Unmarked publications and publications without a usable, smaller patch also carry full payloads and establish a new base. In negotiated JSON mode, `data` wraps either representation in a JSON string. Protobuf carries payload or patch bytes in `data`. Legacy clients keep receiving ordinary full publications. [Client wire schema](https://github.com/centrifugal/protocol/blob/v0.23.1/definitions/client.proto#L252-L282) · [Mounted delta assertions](../../internal/app/bandwidth_delta_test.go)

The base is local to each node and is released when the channel has no remaining local subscribers. A channel can use a keyed publication as its stream base, while map subscriptions have their own per-key delta mechanism. A change to the routing of `keep_latest_publication`, including enabling or disabling it, requires a server restart. [Channel medium](../../third_party/centrifuge/channel_medium.go) · [Reload check](../../internal/app/lifecycle.go)

## Channel compaction (beta)

`allow_channel_compaction` allows a client-side subscription to negotiate a numeric channel ID with bit 0 of `SubscribeRequest.flag`. A successful negotiation supplies a positive `SubscribeResult.id`. Subsequent publication, join and leave pushes for that subscription carry `Push.id` and omit `Push.channel`. JSON uses a numeric `push.id` and Protobuf uses the varint field. Clients that omit the offer, or subscribe where compaction is disabled, receive channel names. The client can clear its ID mapping on unsubscribe or disconnect and use the ID returned by its next successful subscribe. A namespace reload affects subsequent subscribe negotiations. [Pinned bandwidth guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/bandwidth_optimizations.md#channel-compaction) · [Client wire schema](https://github.com/centrifugal/protocol/blob/v0.23.1/definitions/client.proto#L158-L182) · [Go SDK subscription lifecycle](https://github.com/centrifugal/centrifuge-go/blob/v0.13.0/subscription.go)

## Client publish debounce

`client_publish_debounce_interval` advertises a delay in `SubscribeResult.publish_debounce` in whole milliseconds. Cedrazeka accepts zero through `2147483647ms`, inclusive. Zero disables advertisement and leaves the field unset. A successful subscribe reflects the current configuration. Existing subscriptions may keep their previous interval across a reload. JavaScript 5.6.0 and 5.8.0 update an existing subscription object only when the reply contains a positive interval. When changing the interval to zero, recreate the SDK subscription to clear its previous interval. [Client wire schema](https://github.com/centrifugal/protocol/blob/v0.23.1/definitions/client.proto#L613-L631) · [Configuration validation](../../internal/config/publish_debounce_test.go) · [JavaScript 5.6.0 source](https://github.com/centrifugal/centrifuge-js/blob/08ad8055e665385b5218952ec8f206ef74d2b495/src/subscription.ts) · [JavaScript 5.8.0 source](https://github.com/centrifugal/centrifuge-js/blob/163dcbab9d5e23f41d1142e4631bcbabc2e2f62f/src/subscription.ts)

The JavaScript SDK sends the first `sub.publish` immediately and retains just the latest pending call during the interval. Stream subscriptions coalesce calls per channel. Map subscriptions coalesce calls per key. Direct `client.publish` calls bypass this policy. The SDK may resolve a call before its pending data reaches the server. Use this control for ephemeral data that can be discarded. Unsubscribing drops pending calls. JavaScript SDK 5.7.3 fixed pending debounce cleanup on disconnect, which the 5.6.0 and 5.8.0 fixture exercises explicitly. Clients without SDK support continue to publish directly. [Pinned bandwidth guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/bandwidth_optimizations.md#client-publish-debouncing) · [JavaScript 5.7.3 cleanup source](https://github.com/centrifugal/centrifuge-js/blob/e2ac483bd1d4e6c8a8d15f444233ea64315ae8f0/src/subscription.ts#L413-L416) · [SDK fixture](../../test/compat/javascript/publish-debounce.cjs)

## Verified combinations

| Control | Mounted WebSocket verification |
|---|---|
| At-most-once Fossil | JSON and Protobuf on Memory and across two Cedrazeka nodes using a local Redis broker. The Go wire fixture applies Fossil patches and verifies complete payloads, unmarked and full-payload fallbacks, and reconnect with a fresh base. |
| Channel compaction | JSON and Protobuf on Memory using the raw wire harness and official Go SDK v0.13.0. A separate JavaScript 5.5.0 smoke test verified subscribe, unsubscribe/resubscribe and reconnect in both encodings. The mounted check used stream subscriptions. |
| Client publish debounce | JavaScript 5.6.0 and 5.8.0 in JSON and Protobuf on Memory. The fixture verifies the stream and map-key behavior, unsubscribe and the difference in disconnect cleanup between these releases. |

[Compatibility test reproduction](../testing/compatibility-suite.md#phase-76-bandwidth-controls) · [JavaScript 5.5.0 source](https://github.com/centrifugal/centrifuge-js/blob/6c71051f5b442e9e7aecf907e42cda20c0a2b227/src/subscription.ts)
