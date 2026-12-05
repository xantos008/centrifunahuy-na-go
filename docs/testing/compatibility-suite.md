# Compatibility test suite (mandatory)

Decision: [ADR-0028](../architecture/adr/0028-compatibility-test-suite.md). The harness and first scenarios landed in implementation phase 1 ([plan](../plan/phase-1.md)).

## 1. Goal
Run the same scenarios against:
- `ref`: Centrifugo OSS v6.10.3, official image, pinned by digest;
- `sut`: our server.

The suite compares the wire behavior of both in these areas:
- protocol;
- replies and errors;
- authorization;
- subscriptions;
- history;
- recovery;
- presence;
- server API (HTTP and gRPC).

A diff fails CI unless the scenario is mapped to an **accepted** entry in [known-differences.md](../compatibility/known-differences.md).

## 2. Layout (`test/compat/`, separate Go module)

```
test/compat/
├── go.mod                     module …/test/compat; pins gorilla/websocket and nats.go (more deps only when a scenario needs them)
├── docker-compose.yml         ref (image@digest) and sut (our linux binary from .build/, mounted into alpine:3.24: no image build,
│                              no network inside Docker); per profile: node B (ref-b, sut-b) and one backend set per
│                              side (redis-ref / redis-sut …) on separate networks ref-net / sut-net, Compose `profiles:`
├── configs/<profile>/         one config per engine profile (m, r, …), identical for ref and sut (sut adds --compat=centrifugo)
├── harness/
│   ├── target.go              Target{Name, BaseURL}; COMPAT_REF_URL / COMPAT_SUT_URL (default 127.0.0.1:18000 / :28000); WaitReady
│   ├── client.go              Session; raw WS client (exact JSON frames, batches, pings answered, close codes); HTTP API calls
│   ├── transcript.go          Transcript, Event, Normalize, Diff (line diff of canonical JSON, no HTML escaping)
│   ├── profile.go             profiles (nodes, backends), Profiles(t, …) filter, node lists, side-bound Session.Compose/Exec
│   ├── isolation.go           CS-ISO-01 (C2), run by TestMain before any scenario of a profile with backends
│   ├── run.go                 Run(t, name, scenario) per COMPAT_MODE = diff | golden | record; golden load/save
│   └── token.go               HS256 test tokens (RS/ES/EdDSA added with CS-AUTH-01)
├── scenarios/                 one file per area (below), plain Go test functions
└── testdata/golden/<profile>/ recorded ref transcripts per profile (committed)
```

Run modes (Makefile targets):

| Target | What it does |
|---|---|
| `make compat-up` / `make compat-down` | cross-compile the linux binary into `test/compat/.build/`, start / stop the targets and backends of `PROFILE` (default `m`; `down -v` flushes that profile's backends) |
| `make compat` | run all scenarios on ref and sut, diff. **CI default** |
| `make compat-golden` | sut vs committed golden transcripts (no ref container needed) |
| `make compat-record COMPAT_RECORD=CS-…[,…]` | re-record the **named** scenarios from ref, only after the diff is investigated and its cause established; there is no record-all (phase-2 condition C3) |
| `make compat PROFILE=r` | run against one engine profile (scenarios outside it are skipped) |
| `make compat-all COMPAT_PROFILES="m r …"` | for each profile: down, up, diff, golden, down |

## 3. Transcript and normalization
An Event is one of:
- `ws_send{frame}` / `ws_recv{frame}` (JSON, or decoded Protobuf rendered as canonical JSON);
- `ws_close{code, reason}`;
- `http{method, path, status, headers(allowlist), body}`;
- `grpc{method, code, body}`.

Normalization replaces **only** these values with stable placeholders (`<client:1>`, `<epoch:1>`…). Values are numbered in order of first appearance, so equality *within* a transcript is still checked. Scenarios must not use the volatile key names inside their own payloads.

| Field | Why volatile |
|---|---|
| `client`, `session` IDs | random UUIDs |
| `epoch` | random per stream |
| node `uid`, `name`, `version`, `uptime`, metrics in `info` | per process |
| timestamps (`time`, `expires`, `ttl` countdowns) | wall clock |
| order of map-valued results (presence, channels) | unordered upstream |
| `Server`/`Date` HTTP headers | per process (headers are not recorded at all) |
| `token` values in client commands and admin login replies | client tokens can contain expiry times and random ECDSA signatures. Admin login tokens contain signing timestamps and are replayed unchanged in subsequent authenticated requests. |
| the per-run suffix of channel names (`Session.Ch`) → `RUN` | keeps long-running targets' memory state (history, presence) apart between runs |
| keys of maps keyed by client ID (presence results) | numbered like `client` values, in a stable order (by `user`, then ID) |
| `info`: `metrics` and `uptime` dropped, all other values reduced to their type (`KeysOnly`) | node counters and observed-metric sets depend on process history; `uptime` is omitted (zero) while a node is younger than 1 s, so its presence depends on timing |
| Cedrazeka `info` in CS-API-02/03: validate and remove only `result.nodes[].process` before the OSS shape comparison | this optional PRO message is additive in either naming mode. A present sample has positive integral RSS in bytes and finite nonnegative CPU percent. A zero CPU scalar may be omitted. |

Never normalized: codes, messages, field presence or absence, offsets, `recovered`/`was_recovering`, data payloads, order of frames within a connection. Adding a normalization rule requires a KD entry or an amendment to this doc in the same PR.

## 4. Scenario catalogue (phase 1 delivers the ★ subset; the rest grows with each phase)

**Status 2026-11-15:** all ★ scenarios are implemented and green in diff mode (ref vs sut) and golden mode on the memory profile, plus CS-PUB-01, CS-HIST-01 (memory only; the R/P profiles come in phase 2). Test-config specifics: `ping_interval` 2s / `pong_timeout` 1s (CS-PROTO-04), and `allow_publish_for_client` in `pub:` so publisher and subscriber are separate sockets. CS-PROTO-03 records only the first reaction per malformed frame.

**Status 2026-11-16 (phase 2, step 2.2):** profile `r` (Redis 8 standalone, two nodes per target) is green in diff and golden mode for CS-PUB-01, CS-HIST-01, CS-REC-01/02, CS-PRES-01; `golden/r` is byte-identical to `golden/m` for these five.

**Status 2026-11-16 (phase 2, step 2.3):** these new scenarios are green in diff and golden mode:
- CS-HIST-02, CS-HIST-04, CS-REC-03, CS-REC-04, CS-PUB-03, CS-PUB-04 and CS-PUB-05 on `m` and `r`;
- CS-REC-05 on `r`;
- CS-ENG-CFG on `m`, plus the variants `r-opt` and `r-lists`.

**Status 2026-11-16 (phase 2, step 2.4):** Redis topologies `rs` (Sentinel), `rc` (Cluster, 3 masters) and `rsh` (2 shards), two nodes per target, are green in diff and golden mode for their tagged scenarios. Their golden files are byte-identical to `golden/r`.

**Status 2026-11-16 (phase 2, step 2.5):** NATS profiles `n` (NATS broker + Redis presence manager, two nodes per target) and `n-raw` (raw mode + wildcards, one node) are green in diff and golden mode. On `n` these are: CS-PUB-01, CS-PUB-04, CS-PUB-05, CS-PRES-01 and the new CS-HIST-03. On `n-raw` this is the new CS-PUB-06.

**Status 2026-11-16 (phase 2, step 2.6):** PostgreSQL profiles are green in diff and golden mode:
- `p`: PG broker and PG controller without NOTIFY, memory presence, two nodes per target. Tagged scenarios: CS-HIST-01/02/04, CS-PUB-01/03/04/05, CS-REC-01/02/04/05 and the new CS-PUB-07.
- `p-notify`: the same with `use_notify` on, one node. CS-PUB-07 uses the same golden content as `p`. CS-CONS-02 also exercises a dedicated application outbox.

`sut-default` does not run on `p*`: the PG table prefix is `cf` in both modes, so it would join the sut cluster through the controller. Where a scenario publishes and then subscribes, it calls `s.AwaitDelivery()`. On `p*` this waits 500 ms for the outbox and records a note; elsewhere it does nothing.

**Status 2026-11-16 (phase 2, step 2.7):** the multi-node scenarios CS-ENG-01..05, CS-ENG-03b and CS-PRES-02 are green in diff and golden mode on their profiles. For `rs`, `rc`, `rsh` and `n`, their golden files are byte-identical to `golden/r`. For `p`, CS-ENG-03 and CS-ENG-04 are identical to `golden/r`. CS-ENG-01 and CS-ENG-05 differ only by the always-tracked position. In CS-ENG-02, presence is per node.

**Status 2026-11-16 (phase 2, step 2.8):** CS-ENG-06 on `r`, `n`, `p` and CS-ENG-07 on `rs` are green in diff and golden mode. While the backend is down, publish fails on all three. Subscribe fails only on Redis; NATS and PG accept it.

**Status 2026-11-16 (phase 2, step 2.9):** CS-NAME-02 (sut-only) is green on `r` and `n`.

Configs: `configs/r` is `configs/m` plus the engine section; `rs`, `rc`, `rsh` differ from `r` only in `engine.redis.address`; `r-opt` and `r-lists` are `r` plus one option each. Regenerate them with `jq` when `m` changes (see the step 2.3 notes in the plan). Note: `version` is a volatile key, so publication versions in CS-PUB-05 appear as placeholders. Equal versions keep equal placeholders, which is all the scenario needs.

**Phase 2** ([plan](../plan/phase-2.md)) adds engine profiles (`r`, `r-opt`, `r-lists`, `rs`, `rc`, `rsh`, `n`, `n-raw`, `p`, `p-notify`), two nodes per target, and the CS-ENG, CS-ISO and new CS-HIST/REC/PUB scenarios; see the profile and scenario tables below.

Each scenario lists the engine profiles it runs on: `M` memory, `R` Redis, `N` NATS (broker only), `P` PostgreSQL (broker and controller only; no presence).

### CS-PROTO: protocol and codecs (OSS-PROTO-*)
- ★ CS-PROTO-01: JSON connect, subscribe, publish, receive; batch of several commands in one frame (newline-delimited). M
- ★ CS-PROTO-02: the same over Protobuf (`?format=protobuf`, varint-delimited). M
- ★ CS-PROTO-03: strict JSON → 3501: duplicate keys, invalid UTF-8, trailing data, unknown command. M
- ★ CS-PROTO-04: empty-frame ping/pong; pong timeout disconnect code. M
- CS-PROTO-05: message size limit, decompression limit, permessage-deflate negotiation. M
- CS-PROTO-06: draft fields `flag`/`dict`/`profile` are tolerated. M

### CS-AUTH: connection authentication (OSS-AUTH-*)
- ★ CS-AUTH-01: valid HS256 token; RS256, ES256, EdDSA with configured public keys. M
- ★ CS-AUTH-02: expired token → 109; bad signature → 3500 (verify code table); `alg=none` rejected; alg confusion (RS key, HS token). M
- TestAppServerAPIJWKS exercises authenticated HTTP and gRPC Info calls, API-key precedence, independent issuers, scope checks, cold endpoint outages and recovery. Server verifier unit tests cover cached token expiry and key rotation (PRO-12.01).
- TestAppJWKSProviders uses local TLS issuers, independent connection and subscription configurations and a WebSocket client. It checks signed subscription acceptance and the mapped identity observed by the HTTP subscribe callback. This is native Go integration evidence for PRO-10.02.
- CS-AUTH-03: `aud`/`iss` checks; `nbf` handling (INFRA-CONFLICT-10); JWKS from a local static server. M
- CS-AUTH-04: refresh flow (`expires` → refresh command); `info` and `channels` claims. M
- CS-AUTH-05: connect proxy (HTTP backend fake, identical for both targets). M

### CS-SUB: subscriptions and permissions (OSS-PERM, OSS-SUB-*, OSS-CH)
- ★ CS-SUB-01: namespace permission matrix: `allow_subscribe_for_client`, `allow_subscribe_for_anonymous`, protected, user-limited `#` channels, unknown namespace → 102. M
- ★ CS-SUB-02: subscription token (valid, expired, wrong channel). M
- CS-SUB-03: server-side subscriptions (`subs` claim, `subscribe` API) and join/leave pushes. M R
- CS-SUB-04: channel limit (128), name length (255), already subscribed → 105. M
- CS-SUB-05: subscribe proxy; tags filter (`tf`); delta (fossil) negotiation. M
- CS-SUB-06 uses the dedicated `r-personal` node on `r` to check automatic personal subscriptions, replacement disconnect 3504 and cross-node delivery.

### Map and shared poll subscriptions

- CS-MAP-01 follows one recoverable map on `m`, `r-lists` and `p-notify` through its initial state, live updates and removals, two recovery pages and a fresh subscription.
- CS-MAP-02 on `r` and `p` checks a rejected client write, then a backend-approved publish and remove with a rewritten key and tags. The writer gets 107 on both applied operations.
- CS-MAP-03 on `r` compares ephemeral and persistent map state after reconnect. CS-MAP-04 on the same alternate node checks per-client and per-user presence map entries as two sockets join and leave.
- CS-POLL-01 on `r` checks signed tracked keys, a backend refresh, versioned cross-node direct publications, reconnect with a known version and untracking.
- CS-POLL-02 on `r` tracks a key whose refresh callback supplies data without a version. The server assigns a positive version and rejects direct publishing with 108.

### CS-PUB: publication (OSS-API-01, OSS-SUB)
- ★ CS-PUB-01: client publish allowed or denied by namespace; server API publish with `tags`, `idempotency_key`, `skip_history`. M R N P
- CS-PUB-02: `broadcast` to many channels; batch API, ordered and `parallel`. M R
- CS-PUB-07: transactional publishing through the documented SQL surface of the PostgreSQL broker (KD-11). `cf_stream_publish` inside an application transaction: COMMIT delivers, ROLLBACK leaves no trace (the offset is reused). Also `p_idempotency_key` and `p_version` suppression (`out_suppressed`, `out_suppress_reason`), `cf_stream_publish_strict` raising `publish suppressed: version`, `cf_stream_top_position`, `cf_stream_remove_history`, and the signatures of all `cf_stream_*` functions. P (`p`, `p-notify`)
- CS-PUB-06: NATS raw mode (`channel_replacements` `:`→`.`) and `allow_wildcards`. A raw NATS message reaches channel subscribers unchanged; API and client publications reach the raw subject without wrapping; a wildcard channel receives matching subjects. N (`n-raw`)

### CS-HIST: history (OSS-HIST-*)
- ★ CS-HIST-01: `history` with `limit` unset (position only), `limit`, `since`, `reverse`; `history_size`/`history_ttl` trimming; max limit 300. M R P
- CS-HIST-02: `history_remove` keeps the top position; `history_meta_ttl`. M R P
- CS-HIST-03: history-based features on a NATS broker. Observed on ref: the config loads and startup succeeds. At runtime, API and client `history`, `history_remove`, subscribe with `recoverable`/`recover`, cache recovery, auto cache recovery, forced positioning and fossil delta each give `108 not available`. A plain subscribe and a publish succeed, and publish results carry no offset/epoch. N

### CS-REC: recovery and positioning (OSS-SUB-08/09, OSS-HIST)
- ★ CS-REC-01: reconnect with `recover`, `epoch`, `offset` within the window → `recovered=true`, exact missed publications, no duplicates. M R P
- ★ CS-REC-02: gap larger than the history → `recovered=false` and the new position. M R P
- CS-REC-03: epoch change (history reset, backend restart for memory) → `recovered=false`. M R
- CS-REC-04: `recovery_max_publication_limit`; cache recovery mode (latest publication). M R
- CS-REC-05: concurrent publish during subscribe-with-recover (1000 iterations, loss/duplicate check). R P
- CS-REC-06: a connection JWT creates a server-side subscription in a namespace with automatic cache recovery. The WebSocket and unidirectional HTTP-stream connect replies each contain only the latest publication. The clients send neither a recovery request nor a previous position. The `p` profile waits for outbox delivery before connecting. M R P
- CS-REC-07 waits for the stream metadata TTL to elapse while a positioned server-side subscriber answers pings. The next publication starts a fresh epoch at offset 1 and the WebSocket closes with code 3010. M R P

### CS-PRES: presence (OSS-PRES-*)
- ★ CS-PRES-01: `presence` and `presence_stats` via client and API; join/leave pushes. M R
- CS-PRES-02: presence TTL expiry after a node crash (`docker kill` of B): B's client leaves A's `presence_stats` within `presence_ttl` + `presence_update_interval` + 3 s. Bounded poll, last answer recorded. R (`r`)
- CS-PRES-03: `presence` and `presence_stats` return error 103 before the client subscribes to a channel with subscriber-only presence. After subscribing, the presence reply carries `conn_info` from the connection JWT and `chan_info` from the subscription JWT. The `p` profile uses per-node memory presence. M R P

### CS-API: server API (OSS-API-01..04)
- ★ CS-API-01: auth: `X-API-Key`, `?api_key=`, `Authorization: apikey`; bad key → 401 with empty body; non-POST → 405; bad JSON → 400; unknown path → 404. M
- ★ CS-API-02: every HTTP route (21) with a minimal valid request and one invalid request (error code and message). M
- CS-API-03: the 21 OSS methods over the keyed gRPC API on M. The harness reuses CS-API-02 inputs and the generated service descriptor. An unauthenticated Info gets status 16. All 19 PRO-only methods return status 12 and their HTTP paths return 404 on the pinned reference. The loopback endpoints for ref and sut default to ports 18010 and 28010 and can be overridden with `COMPAT_REF_GRPC_ADDR` and `COMPAT_SUT_GRPC_ADDR`.
- CS-API-04: `error_mode` variants; `disconnect`, `unsubscribe`, `refresh` by user across 2 nodes. M R
- CS-API-05 compares plaintext on `m` with verified TLS on `rsh`. It checks reflection, the unary Publish descriptor, default and per-request error handling, and gRPC status details.

### CS-ADMIN: admin HTTP API (OSS-ADM-01)

- CS-ADMIN-01 compares anonymous initialization, password login, authenticated initialization and an admin API publication delivered to a WebSocket subscriber. The memory profile mounts the routes under `/ops`. Separate loopback services explicitly enable insecure mode and exercise initialization and delivery without a token. Their default ports are 18009 and 28009. Isolated stacks can override the endpoints with `COMPAT_REF_ADMIN_INSECURE_URL` and `COMPAT_SUT_ADMIN_INSECURE_URL`.

### CS-RPC: client RPC (phase 3)

- CS-RPC-01 runs on the ping-only `m` profile. The custom RPC ping method returns an empty result. The default name and an unknown method return error 104. Verified in diff and golden mode.
- CS-RPC-02 exercises the RPC proxy over gRPC on `r` and HTTP on `p`. The `probe` namespace echoes the request data or returns application error 470. An unqualified unknown method returns 108 with proxying outside namespaces disabled. An unknown namespace returns 104. Verified in diff and golden mode on both profiles.
- CS-RPC-03 calls a backend that waits for cancellation. On `r` and `p`, the one-second proxy deadline produces temporary error 100. A second RPC on the same WebSocket checks that the backend observed its request context ending. A third RPC echoes data.
- CS-RPC-04 uses separate WebSocket clients to observe handler entry, then cancellation after peer disconnect. Both HTTP and gRPC callbacks use the alternate `r-concurrent` node on `r`.
- CS-RPC-05 enables proxying outside namespaces on the alternate node. An unqualified `echo` reaches the HTTP callback and returns the original payload.

### CS-PROXY: application callbacks (phase 3)

Each server calls a separate instance of `cmd/proxyfixture` on its private Compose network. Profiles `m` and `p` use HTTP JSON. Profile `r` uses the generated gRPC proxy service. The fixture has no published host ports. CS-PROXY-01..03 passed in diff and golden mode on all three profiles.

- CS-PROXY-01 uses a tokenless connect callback to grant a server-side subscription. The namespace has automatic cache recovery disabled. Both WebSocket and unidirectional HTTP-stream connect with the callback override off and on. The scenario checks the latest publication at offset 2 and the connection/subscription info in presence.
- CS-PROXY-02 uses a connection JWT and subscribes to a proxied channel. It checks reply data, connection info from the JWT and channel info from the subscribe callback in presence, and propagation of application error 470 when the callback rejects the subscription.
- CS-PROXY-03 publishes through the client protocol. The callback rewrites the data, attaches a tag and sets `skip_history` on the second publication. A separate subscriber checks both deliveries. Memory and Redis retain only the first publication. The PostgreSQL stream broker retains both with consecutive offsets. A third request receives the callback's rejection.
- CS-PROXY-04 starts two connections with expiring JWTs. One receives updated connection info in presence and can still receive a publication. The other closes with code 3005 after the callback reports expiry. Both callbacks require the JWT connection meta. Runs on `r` and `p`.
- CS-PROXY-05 starts two expiring subscriptions on one WebSocket. Renewal updates channel info in presence and preserves the original connection info. Expiry produces an unsubscribe push (2501) for the second channel. The first still receives a publication. Both callbacks require the channel name and JWT connection meta. In both refresh scenarios the PostgreSQL stream broker includes the stream epoch and offset in delivered publications. Redis omits those fields on these channels.
- CS-PROXY-06 checks named subscribe, publish and RPC callbacks in one namespace. Each callback requires its own static routing marker. A default RPC on the same client echoes the original payload. Runs on `r` and `p`.
- CS-PROXY-07 checks subscribe data and tagged publications on unidirectional and bidirectional gRPC streams, client publish over the bidirectional stream, rejection 108 for publish on the unidirectional stream, application rejection 470 and unsubscribe 2500 when the backend stream is interrupted. Runs on `r`.
- CS-PROXY-08 on `r` and `p` waits for real connection and subscription refresh retries after an initial backend failure. Changed presence metadata and a subsequent delivery establish that both leases survived.
- CS-PROXY-09 on `r` and `p` compares header precedence for a WebSocket client. The fixture reports the marker it actually received via gRPC or HTTP.
- CS-PROXY-10 on `m` checks the connect callback status transforms and default temporary error 100.
- CS-PROXY-11 on `r` delays the first reply from a named subscription stream. The client retries the subscription and receives a later publication. A second namespace routes subscription renewal to the named backend.
- CS-PROXY-12 on `m` and `r` compares a signed subscription, a user's personal channel with a `#user` suffix and a regular proxied subscription. The scenario checks the source of channel metadata and delivery on all three.
- CS-PROXY-13 on `r` and `p` observes expiry when a refresh backend returns a custom error or disconnect without a result. It covers connection and subscription refresh separately.
- CS-PROXY-14 starts with an authenticated unidirectional gRPC connection. A subsequent tokenless connection checks which transport metadata reaches the HTTP callback on `p` and the gRPC callback on `r`. The fixture observes the configured gRPC credential and compressor.
- CS-PROXY-15 on `m` and `r` returns publication options from the backend. It checks version and epoch changes, repeated idempotency keys, Fossil delta delivery and the resulting channel history.

### CS-TRANS: other transports (phase 3)

- CS-TRANS-01: unidirectional SSE and HTTP-stream POST connect, initial subscription, framing and API publication delivery. Verified in diff and golden mode on `m`.
- CS-TRANS-02 exercises unidirectional WebSocket via a first-frame connect request and via `cf_connect`. Both clients receive an API publication, a disconnect push and a WebSocket close frame with code 4001 and the configured reason. M
- CS-TRANS-03 checks the public unidirectional gRPC service on `m`, including binary publication data and end of stream.
- CS-TRANS-04 sends commands to the emulation endpoint for an SSE GET and an HTTP-stream POST connection, then checks subscription, delivery, unsubscribe and disconnect on `m`.
- CS-TRANS-05 checks HTTP 404 on the former SockJS root and info endpoints on `m`.
- CS-TRANS-06 compares the static-certificate WebTransport handshake on `rsh` for JSON and Protobuf. The pinned golden captures TLS alert `no_application_protocol`. The Cedrazeka default and compatibility modes must complete a verified HTTP/3 session and deliver matching publications over both encodings (KD-09).
- CS-TRANS-07 compares a bidirectional WebSocket client connect over HTTP/2 extended CONNECT on `m`. The server advertises the HTTP/2 setting, accepts the tunnel and replies to the first masked WebSocket frame. TestCedrazekaUniWebSocketHTTP2 separately verifies a unidirectional connect push followed by a fresh connection on the repaired server (KD-18).
- CS-TRANS-08 on `m` checks the public init endpoint and configured or default connection rejections on the three unidirectional client endpoints.
- CS-TRANS-09 on `m` compares binary commands sent to HTTP-stream and emulation, the subscribe/unsubscribe replies and non-UTF-8 publication bytes.

### Async consumers

| Scenario | Profile | Observable contract |
|---|---|---|
| CS-CONS-01 | `r-opt` | Redis Streams command and raw publication modes, acknowledged entries and repeat delivery attempts on a pending entry. |
| CS-CONS-02 | `p-notify` | Committed application outbox rows deliver in order. A rolled-back publication stays out of history. The consumer removes processed rows including an unknown command. |
| CS-CONS-03 | `n` | JetStream retains unacknowledged work for redelivery and advances the durable consumer acknowledgement floor after processing. |
| CS-CONS-04 | `cloud` | SQS command delivery, SNS envelopes and deletion of processed messages. |
| CS-CONS-05 | `cloud` | Pub/Sub method-attribute and command-envelope messages delivered in order with distinct message IDs. |
| CS-CONS-06 | `kafka` | Envelope commands, tagged raw publication, committed offsets and zero lag for the two consumer groups. |
| CS-CONS-07 | `azure` | Method-property and command-envelope deliveries over AMQP, followed by inspection of the command queue and its dead-letter queue. |

The Azure profile uses Microsoft’s Service Bus emulator and SQL Server Linux. It runs locally with its own Compose project. Acceptance of the terms for both components is supplied by the operator. The local entry point is `ACCEPT_EULA=Y test/compat/azure.sh diff golden`. [Microsoft emulator setup](https://learn.microsoft.com/en-us/azure/service-bus-messaging/test-locally-with-service-bus-emulator)

After the delivery comparison, the script runs `TestAzureServiceBusConsumer_DrainAcksInFlight` on the dedicated `compat-drain` queue. The test holds a delivery inside the handler, cancels consumption and observes the locked message before releasing the handler. It checks that shutdown finishes and both queues are empty. Run `ACCEPT_EULA=Y test/compat/azure.sh drain` to repeat just this check on a single emulator.

### CS-ENG: multi-node (phase 2)
Two sut nodes against two ref nodes. Each scenario first waits until `info` on both nodes lists two nodes. `Session.OnB` points calls and new connections at node B.
- CS-ENG-01: cross-node fan-out. The subscriber is on A; on B, a client publish, an API publish, and a second subscriber whose join and leave A receives. R (`r`, `rs`, `rc`, `rsh`) N P
- CS-ENG-02: `presence` and `presence_stats` from the client and the API, on both nodes. On P they are per node (memory presence). R (`r`, `rs`, `rc`, `rsh`) N P
- CS-ENG-03: `info` lists both nodes; after `docker compose stop` of B, A lists one node within 20 s; B is started again. R N P
- CS-ENG-03b: B replaced by a one-off copy with `configs/p-noctl` (PG broker without controller, OQ-ENG-03). Neither node lists the other, and an API publish on B still reaches A. P
- CS-ENG-04: `subscribe`, `unsubscribe`, `refresh` and `disconnect` by user, called on A, for a user connected to B. R N P
- CS-ENG-05: position on A, publications via A's API, then `history` and recovery on B. R (`r`, `rc`) P
- CS-ENG-06: the broker backend is stopped; the API publish error and one subscribe attempt are recorded. After the start, publish and subscribe work again within 30 s, and a fresh channel delivers. R (`r`) N P
- CS-ENG-07: `SENTINEL FAILOVER mymaster`. Once a new master is elected, publishing works again within 30 s, and history holds the publications made before the failover. Then delivery must work for 5 s without a miss (unrecorded probes, ~20/s) before one delivered publication is recorded. R (`rs`)

### CS-NAME: names (sut-only, ADR-0022)
- ★ CS-NAME-01: default and compatibility modes expose their respective metrics prefixes. The branded HTTP error-mode headers are exercised here. The environment and gRPC service-name checks are covered by the separate server tests in `internal/brand/e2e`.
- CS-NAME-02: on `r` and `n`, default mode prefixes Redis keys and channels and NATS subjects with `cedrazeka`, compatibility mode with `centrifugo`; checked in the shared sut backends (Redis presence key, Redis `PUBSUB CHANNELS`, NATS `/subsz`). PG `table_prefix` is `cf` in both modes.

### PRO and EXTENSION

- CS-SERVER-TAGS-FILTER-01 and -02 use signed subscriptions, tagged publications and ordered delivery markers on the memory profile. They check stream and cache recovery, map state/catch-up/removal, history denial, client-filter intersection and delta negotiation. On Redis, -03 changes a direct stream's rule over JWT refresh and checks both unidirectional and bidirectional gRPC delivery against allowed and excluded tags. [Source contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/server_tags_filter.md)
- CS-CHANNEL-STATE-01 uses two Cedrazeka nodes on profile `r` with their own Redis prefix. The fixture records occupancy, verifies that a quick resubscription suppresses vacancy, returns an application error to the first vacated request and observes the retry. These scenarios check fields, offsets and actual deliveries directly in diff and golden modes. [Pinned preview contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/event_hooks.md)
- CS-RATE-01 on the memory profile checks a per-connection publish override on `sut-default`. It observes temporary error 111, a fresh budget on a second connection for the same user, and the two accepted publications at a subscriber. Both modes compare the replies with the public operation-limit contract. [Expected replies](../../test/compat/testdata/expected/CS-RATE-01.json)
- CS-CAPS-01 uses two WebSocket clients on the memory profile. It combines exact and wildcard connection grants, observes real publications and checks the scope and removal of a subscription grant in a closed namespace. [Expected transcript](../../test/compat/testdata/expected/CS-CAPS-01.json) · [Pinned capability contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/capabilities.md)
- CS-LABEL-01 drives five WebSockets for one user. Two receive distinct JWT labels, one receives proxy labels and one connection from each authentication source has no labels. The connect backend identifies its transport on tokenless connects. The subscribe backend returns the client ID and labels it received over HTTP on `m` and gRPC on `r`. On `m`, a successful client refresh supplies different labels and both labeled JWT sockets keep their original values. [Pinned label contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_authentication.md#client-labels)
- CS-META-01 uses `sut-default` on memory/HTTP and Redis/gRPC with metadata forwarding enabled for subscribe and disabled for publish. It observes claim types, exact large integers, null versus absent fields and independent labels. On memory it also refreshes the JWT and opens a second connection. [Expected callbacks](../../test/compat/testdata/expected/CS-META-01.json)
- CS-LABEL-02 configures global JWT claim mapping on `sut-default` in the same profiles. It checks the HTTP and gRPC subscribe callbacks for collisions, missing paths, JSON conversion, a subscription token and a new connection. Profile `m` also exercises client refresh. Both diff and golden modes compare these observations with the source-derived expectation. [Expected callbacks](../../test/compat/testdata/expected/CS-LABEL-02.json)
- CS-LABEL-03, CS-LABEL-04 and CS-LABEL-05 use real client connections to observe labels on publish/RPC, map publish/remove and server-driven connection/subscription refresh respectively. The Redis profile (`r`) exercises gRPC and the PostgreSQL profile (`p`) exercises HTTP. Each compares the data returned by the fixture with a source-derived transcript. [Publish and RPC](../../test/compat/testdata/expected/CS-LABEL-03.json) · [Map operations](../../test/compat/testdata/expected/CS-LABEL-04.json) · [Refresh callbacks](../../test/compat/testdata/expected/CS-LABEL-05.json)
- CS-LABEL-06 checks the optional Cedrazeka admission limits for direct JWT labels, mapped labels and connect-proxy results on `sut-default` in the memory/HTTP and Redis/gRPC profiles. It covers multibyte strings and inclusive limits, with the primary SUT as the default-configuration control. [Expected results](../../test/compat/testdata/expected/CS-LABEL-06.json)
- PRO scenarios are sut-only. Expected transcripts are hand-written from the docs; each file cites the doc path and the docs commit.
- EXTENSION scenarios are sut-only, plus a check that every UPSTREAM golden transcript is unchanged with default config.

For the channel state store tests, start a disposable Redis container bound to loopback, set `CEDRAZEKA_TEST_STATE_REDIS_PORT` to its mapped port, then run `go test -race -count=1 ./internal/pro/channelstate`. To exercise Redis Cluster, run the compiled Linux test binary on the isolated `rc1-sut` node after the `rc-init-sut` job has finished. Set the port to 6379, `CEDRAZEKA_TEST_STATE_REDIS_CLUSTER=1` and the test user/password environment variables `CEDRAZEKA_TEST_STATE_REDIS_USER` and `CEDRAZEKA_TEST_STATE_REDIS_PASSWORD` to the Compose fixture credentials. Tests use an independent key prefix per test. They check shared presence, crash expiry, leased retry and eviction of the oldest queued event.

## 5. Determinism rules
- No sleeps as synchronization. Wait for an expected event with a deadline (default 5 s; recorded in the transcript on timeout).
- Fixed test keys and secrets live in `harness/token.go` (test-only values, not secrets).
- Each scenario uses unique channel names (`cs-<id>-<rand>`) and normalizes the random suffix, so scenarios can run in parallel against one target.
- Backends are flushed between engine profiles, not between scenarios.
- **Exception: waiting out a configured TTL.** CS-HIST-02 sleeps for fixed periods, because every history read extends the meta TTL, so polling would keep the state alive. Each wait leaves more than a second of margin, because the memory engine counts TTLs in whole seconds and sweeps once a second. Waits for a state change (a backend coming back) poll with `Session.APIUntil` and record only the last answer.
- **Outcome scenarios** (CS-REC-05) do their work in a throw-away session and record one note with the checked counts.
- **CS-ISO-01 (isolation, phase-2 condition C2)** runs in `TestMain` for every profile with backends, before any scenario; a failure aborts the profile. It checks that every server container is attached only to its side's network, that each backend hostname (`redis`, …) resolves inside every server container to that side's backend container, that the two sides' backends share no mount, and that a probe key written through one side's Redis is absent on the other. Verified to fail (2026-11-16) when `sut` is also attached to `ref-net` and when the `redis` alias on `sut-net` points to `redis-ref`.

## 6. Exit criteria per implementation phase
Each phase in the [feature matrix](../compatibility/feature-matrix.md#implementation-order) names the CS-* groups that must be green on all applicable engine profiles. A matrix row moves to `verified` only when its scenarios are green in `make compat` (diff mode).

When running an additional local Compose stack, set `COMPAT_COMPOSE_FILE` and `COMPOSE_PROJECT_NAME` to the file and project used for startup. Point the HTTP and gRPC overrides at that stack's published ports. Before a lifecycle action such as restart, the harness checks the side's node A HTTP address against the published Compose binding. This check also applies when a scenario controls a backend or node B.


### Phase 4.5 connection targeting and user status

On the Redis profile, two dedicated Cedrazeka nodes share a prefix and enable connection inspection and user status. CS-CONNECTION-TARGETS-01 checks observed WebSocket recipients, anonymous and unrelated clients, CEL and label selection, and signed token summaries. CS-USER-STATUS-01 observes client activity, disabled RPC, online renewal, expiry and deletion from opposite nodes. CS-USER-STATUS-02 checks optional state through gRPC and both HTTP API forms. These three scenarios assert the public PRO contract directly in diff and golden modes. CS-API-03 continues to check the disabled HTTP and gRPC routes against the OSS reference on memory.

### Phase 4.6 blocking and revocation

CS-ACCESS-REVOKE-01 through -04 run on two dedicated Cedrazeka nodes per store. The Redis controller profile exercises process memory and Redis rules. The PostgreSQL profile exercises database rules. The scenarios check block/unblock and unrelated delivery, connection and subscription JWTs on admission and refresh, established clients, exact channel cutoffs, missing subjects, and the result of restarting both nodes. The dedicated targets keep these changes out of the default OSS comparisons. The expectations come from the pinned contract and client codes. [Scenarios](../../test/compat/scenarios/revocation_test.go) · [Sources](../research/source-register.md)

### Phase 7.6 bandwidth controls

`make compat-up PROFILE=m` starts the dedicated `sut-bandwidth` service alongside the usual memory fixtures. It uses `configs/m-bandwidth/config.json` and listens on `127.0.0.1:28012` by default. When running an isolated stack, include `sut-bandwidth` in the Compose startup and set `COMPAT_SUT_BANDWIDTH_URL` to its published HTTP endpoint.

- CS-CHANNEL-COMPACTION-01 checks stream subscribe negotiation, positive numeric IDs, JSON identifier field presence, and publication delivery in JSON and Protobuf. Compatible and legacy clients share a channel. It also checks a disabled namespace, unsubscribe, a new subscription without an offer and negotiation after reconnect. The diff run compares a legacy publication push against the pinned OSS reference. The golden run asserts the same Cedrazeka behavior directly.
- CS-CHANNEL-COMPACTION-02 uses the official Go SDK v0.13.0 in both encodings and checks delivery before and after resubscribe and a server-initiated reconnect. Both harness modes run the SDK assertions against `sut-bandwidth`. [Mounted compaction scenarios](../../test/compat/scenarios/channel_compaction_test.go)
- `TestAppAtMostOnceFossil` and `TestAppAtMostOnceFossilReload` run with the app package on memory. The JSON and Protobuf fixtures exercise the negotiated full payload, Fossil patch reconstruction, unmarked and small-payload fallbacks, and a fresh base after reconnect. To repeat the two-node variant, start a disposable Redis server bound to loopback, set `CEDRAZEKA_TEST_REDIS_ADDR` to its address and run `go test -race -tags=integration ./internal/app -run '^TestAppAtMostOnceFossilRedis$' -count=1`. The two nodes share a per-run broker prefix. [Memory fixture](../../internal/app/bandwidth_delta_test.go) · [Redis fixture](../../internal/app/bandwidth_delta_integration_test.go)

Run the compaction scenarios on the mounted memory profile with either harness mode.

```sh
make compat-up PROFILE=m
COMPAT_PROFILE=m COMPAT_MODE=diff go -C test/compat test ./scenarios -count=1 -run '^TestCS_CHANNEL_COMPACTION_'
COMPAT_PROFILE=m COMPAT_MODE=golden go -C test/compat test ./scenarios -count=1 -run '^TestCS_CHANNEL_COMPACTION_'
make compat-down PROFILE=m
```

`TestAppPublishDebounceSubscribeResult` checks the interval for stream and map subscriptions and the default zero value when disabled. The optional JavaScript fixture mounts an app on loopback and runs both encodings against the published JavaScript SDK bundles. Use Node.js 22 or later. Run the following from the repository root to reproduce the acceptance checks against 5.6.0 and 5.8.0. These releases exercise the behavior before and after the SDK's disconnect cleanup fix in 5.7.3.

```sh
sdk_root=$(mktemp -d)
for version in 5.6.0 5.8.0; do
  mkdir "$sdk_root/$version"
  npm pack --ignore-scripts --pack-destination "$sdk_root/$version" "centrifuge@$version"
  tar -xzf "$sdk_root/$version/centrifuge-$version.tgz" -C "$sdk_root/$version"
  TEST_CENTRIFUGE_JS_PACKAGE="$sdk_root/$version/package" \
    go test ./internal/app -count=1 -run '^TestAppPublishDebounce'
done
```

[Operator settings and verification matrix](../operations/bandwidth-controls.md) · [Go fixture launcher](../../internal/app/publish_debounce_test.go) · [JavaScript assertions](../../test/compat/javascript/publish-debounce.cjs)

### Map cache and full-state snapshots

The opt-in `sut-bandwidth` service on the memory profile also enables a cached map source and a Fossil stream namespace. `CS-MAP-FULL-STATE-01` checks the initial key/value snapshot, patch reconstruction, removal and fresh state after reconnect. Its assertions target the public contract on Cedrazeka in diff and golden modes. The ordinary map scenarios retain their OSS comparisons. [Fixture configuration](../../test/compat/configs/m-bandwidth/config.json) · [Full-state scenario](../../test/compat/scenarios/map_full_state_test.go)

```sh
make compat-up PROFILE=m
COMPAT_MODE=diff COMPAT_PROFILE=m go -C test/compat test ./scenarios -count=1 -run '^TestCS_MAP_FULL_STATE_01$'
COMPAT_MODE=golden COMPAT_PROFILE=m go -C test/compat test ./scenarios -count=1 -run '^TestCS_MAP_FULL_STATE_01$'
make compat-down PROFILE=m
```

For the JavaScript SDK test use the 5.8.0 package from the preceding example with `TEST_CENTRIFUGE_JS_PACKAGE` and run `go test ./internal/app -run '^TestAppMapFullStateJavaScript$' -count=1`. The two-node Redis and physical PostgreSQL fixtures cover primary reads, missed notifications and independent presentation on each server. [Stage commands](../plan/phase-7.md#reproducing-the-checks)
