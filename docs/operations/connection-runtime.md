# Connection runtime settings

| Setting | Default | Effect |
|---|---|---|
| `client.batch_periodic_events` | `false` | Experimental. Four shared timer workers process due connection events in 10 ms buckets. A deadline rounds up to the next tick. |
| `websocket.process_commands_off_read_loop` | `false` | Dispatch each incoming WebSocket frame on a short-lived goroutine. The connection waits for it before reading the next frame. |
| `websocket.compression_prepared_message_cache_size` | `0` bytes | Budget per bidirectional WebSocket handler for sharing compressed messages. A positive value and negotiated permessage-deflate enable reuse. Negative values fail validation. |
| `<proxy>.http.use_fast_client` | `false` | Use the HTTP/1.1 client for that HTTP proxy, including a named proxy. |

Apply a server restart when changing these settings. Example configuration for a fleet with many mostly idle WebSocket clients and repeated broadcasts follows.

```json
{
  "client": { "batch_periodic_events": true },
  "websocket": {
    "process_commands_off_read_loop": true,
    "compression": true,
    "compression_prepared_message_cache_size": 10485760
  }
}
```

## Timers and read-loop offload

The timer setting groups work across connections, including pings and presence updates. Blocking presence, expiry and stale-connection callbacks run outside the timer workers. Shutdown stops the workers. Monitor CPU, allocations and the distribution of ping gaps at the intended client count. Leave enough time between the ping and its timeout for scheduling and the network. The local 10,000-client measurements include both the CPU change and additional p99 delay. [Measurements](../plan/phase-7.md#step-79-results)

Read-loop offload releases the command-processing stack after a frame finishes. Each connection has at most one frame in dispatch. Commands within that frame retain their wire order. The extra scheduler handoff can increase the latency of a single busy connection. [WebSocket command lifecycle](../../third_party/centrifuge/handler_websocket.go)

## Prepared frames

Broadcasts with matching payload bytes, WebSocket opcode and handler compression settings can share the same encoded server frame. A client must have negotiated compression. With a positive `websocket.compression_min_size`, the payload must exceed that size. The handler also excludes dictionary-encoded binary frames. Every connection still performs its own write with its own deadline.

The cache charges the owned key, compressed buffer capacity and 256 bytes per entry toward the configured budget. Oldest entries are evicted synchronously to admit a new one. An entry can serve hits for one second. Expired entries are removed on lookup or displaced under pressure. A quiet handler can retain its bounded working set until shutdown. Concurrent misses may compress independently. Temporary compression buffers, connection queues and allocator overhead are outside this budget. Oversized messages are delivered normally. [Cache](../../third_party/centrifuge/websocket_frame_cache.go)

## HTTP proxies

Set `http.use_fast_client` inside the desired proxy object, for example `client.proxy.connect.http.use_fast_client`. It applies to connect, refresh, subscribe, sub-refresh, publish, RPC, map publish/remove, shared poll refresh, cache empty and channel state. TLS verification, configured headers and status transforms follow the ordinary proxy configuration. The caller observes the earlier of the configured timeout and the request context deadline, including during response reads.

The optimized client accepts up to 16 MiB of decoded response data per successful call, including chunked responses and gzip responses transparently decompressed by the HTTP transport. A larger response is a proxy call error. This limit is specific to Cedrazeka's fast client. A backend serving larger bodies can use the default client. Protobuf gRPC proxies use their own transport. [Proxy caller](../../internal/proxy/http.go) · [Body limits](../../internal/proxy/http_fast.go)
