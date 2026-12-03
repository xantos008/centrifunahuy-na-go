# Implementation phase 4 — authorization

Phase 3 reached `main` through [PR #9](https://github.com/xantos008/centrifunahuy-na-go/pull/9) at `b4d38f7`. The [implementation order](../compatibility/feature-matrix.md#implementation-order) defines the scope below. Use the [pinned public contracts](../compatibility/baseline.md) and preserve the beta status of claim-to-meta mapping and multi-JWKS, and the preview status of channel state events.

## Sequence and acceptance

| Step | Matrix rows | Evidence required |
|---|---|---|
| 4.1 Connection identity | PRO-11.01–04, PRO-10.01, EXT-10 | Verify direct and mapped claims, overlapping keys and missing paths. Cover JWT and connect proxy entry points, immutable labels across refresh, HTTP and gRPC callbacks, and configured size and count boundaries. |
| 4.2 Key providers and server API authentication | PRO-10.02, PRO-12.01, EXT-06 | Exercise issuer and audience selection, provider-specific mappings, connection and subscription token separation, key rotation and fetch failures. Cover endpoint restrictions, bearer scope and API-key precedence for HTTP and gRPC. |
| 4.3 Channel authorization | PRO-17.01–02, PRO-18.01, PRO-19.01, EXT-09 | Table-test operation, grant source and precedence. Cover overlapping capabilities, pattern conflicts and captured variables. Fuzz patterns and CEL, exercise cost and deadline exhaustion, and verify that failed evaluation grants no access. |
| 4.4 Publication filtering and event hooks | PRO-25.01, PRO-16.01–02 | Exercise the server tags filter for live delivery, recovery and map subscriptions. Check its interaction with client filters, delta and history. Verify occupied/vacated events and cache-empty recovery, including retry and failure behavior. |
| 4.5 Connection targeting and user status | PRO-12.02, PRO-14.01, PRO-13.01–03 | Select connections on two nodes and verify which clients receive each operation. Cover label filters, CEL selection, all-users targeting and unrelated clients. Verify client/server status updates, online renewal, expiry and deletion on Redis. |
| 4.6 Blocking and revocation | PRO-15.01–03 | Verify block/unblock, revocation by token ID and invalidation by issue time across two nodes. Cover established connections, new connections, refresh and subscription tokens with each supported store. |

## Step 4.1 progress

The token verifier reads direct JWT labels after its signature and registered-claim checks. The connect handler attaches them with `centrifuge.ConnectReply.Labels`. The subscribe handler uses the library's immutable `Client.Labels()` for both callback transports. CS-LABEL-01 checks concurrent connections for one user, a client refresh on the memory profile and an unlabeled connection. The existing HTTP request-body test checks that the unlabeled subscribe request omits the field. [Usage](../operations/connection-labels.md) · [Expected callback transcript](../../test/compat/testdata/expected/CS-LABEL-01.json)

Tokenless connections now attach the labels supplied by the connect proxy through the same library field. CS-LABEL-01 checks labeled and unlabeled proxy results alongside JWTs for the same user. The client handler tests also cover rejection of an invalid JWT with the proxy enabled.

Global `client.token.labels_from_claim` reads claim paths from a verified connection JWT. CS-LABEL-02 observes the result on subscribe callbacks over HTTP and gRPC, checks that a subscription token preserves connection labels, and verifies fresh labels on reconnect. Unit tests cover reload and distinguish missing paths from explicit null. Provider-specific mapping belongs to step 4.2. [Expected callback transcript](../../test/compat/testdata/expected/CS-LABEL-02.json)

CS-LABEL-03 through CS-LABEL-05 cover publish, RPC, both map writes and both server-driven refreshes over gRPC on Redis and HTTP on PostgreSQL. HTTP request-body tests cover labels with metadata forwarding both enabled and disabled. Streaming tests check the initial `SubscribeRequest` on both gRPC stream types.

Global `client.token.meta_from_claim` (beta) merges typed JWT claims with the direct metadata object at connection time. CS-META-01 observes the merged object on the opt-in subscribe callback, checks the opt-out publish callback, and covers JWT refresh and reconnect on memory. [Callback transcript](../../test/compat/testdata/expected/CS-META-01.json)

EXT-10 checks the final connection labels from JWTs and connect proxies. CS-LABEL-06 exercises the configured boundaries over HTTP and gRPC. Each cap defaults to zero (disabled) to preserve existing connection admission. The public upstream thresholds remain unknown. [Usage](../operations/connection-labels.md#optional-label-limits) · [KD-24](../compatibility/known-differences.md) · [PRO-OQ-15](../research/open-questions.md)

Step 4.1 acceptance is complete on the local phase branch. Step 4.2 covers provider-specific mappings and server API authentication. Phase 4 integration and publication remain pending.

## Step 4.2 progress

Client multi-JWKS and provider-specific mappings are implemented on the phase branch. Verifier tests exercise overlapping audiences, key isolation, rotation, unavailable endpoints and concurrent reload. TestAppJWKSProviders exercises connection and subscription verification over WebSocket and checks the identity delivered to the HTTP callback. Shared fetch tests cover TLS, redirect policy, decoded response size and opt-in private-address blocking. [Operator settings](../operations/jwks-providers.md)

Server API JWKS verifies signed bearer tokens independently for HTTP and gRPC. TestAppServerAPIJWKS exercises both transports with and without API keys, including scope checks, precedence, temporary key-fetch failures and recovery. Verifier tests cover the one-minute signature cache, key rotation and the one-second clock tolerance. Authentication on gRPC reflection is covered by stream interceptor tests. Step 4.2 acceptance is complete on the local phase branch. [Bearer configuration](../operations/server-api-jwks.md)

## Step 4.3 progress

The channel router resolves named patterns for client and server API lookups. The app tests cover precedence, permission denial, whole-channel regex matching and unknown channels. The config tests cover conflicts, fallback and captures across reload. The requested proxy extension has a separate wire design under EXT-18. [Channel authorization](../operations/channel-authorization.md) · [Proxy extension](../architecture/adr/0033-channel-pattern-vars-in-proxies.md)

Compiled CEL grants now cover subscription, publication, history, presence and presence stats. The same subscribe policy can grant channels requested during connection establishment. Coverage includes precedence, pattern captures, metadata and labels, cancellation and work limits.

Connection capabilities now combine exact, wildcard and regex grants. Subscription capabilities are scoped to a live channel and its authorization source. Tests exercise JWT, unary and streaming proxy inputs, reconnect after a grant change, expiry and refresh of subscription grants, and unsubscribe during an in-flight refresh. CS-CAPS-01 observes two clients publishing and subscribing on the memory profile and checks denial before and after the authorized subscription. [Expected WebSocket transcript](../../test/compat/testdata/expected/CS-CAPS-01.json)

Step 4.3 acceptance is complete on the local phase branch. The supported match modes follow the pinned feature contract. The extra match mode in the public explorer remains an open research question. Step 4.4 covers publication filters and event hooks. [PRO-OQ-25](../research/open-questions.md) · [Operator guide](../operations/channel-authorization.md)

## Step 4.4 progress

Broker stream and map delivery use the pinned library's server tags filters. Cedrazeka additionally enforces the rule on direct gRPC stream writes, including token refresh. CS-SERVER-TAGS-FILTER-01 through -03 exercise live delivery, both recovery modes, map catch-up, delta negotiation, client history and both direct stream directions. CS-CHANNEL-STATE-01 observes two nodes, cancellation of a pending vacancy and a retried backend event. TestAppCacheEmpty observes the cache hook on actual WebSockets, including disconnect 3004. Redis store tests exercise node loss, fencing, retries and bounded retention. Step 4.4 acceptance is complete on the local phase branch. [Operator settings](../operations/publication-hooks.md)

## Step 4.5 progress

CS-CONNECTION-TARGETS-01 observes actual WebSocket recipients on two Redis-backed nodes for subscribe, unsubscribe, refresh and disconnect. Queries combine user, immutable labels and bounded CEL, with JWT summaries checked on live sessions. The owner selected opt-in inspection under `connections.enabled`. CS-API-03 preserves the disabled HTTP and gRPC behavior against the OSS reference.

CS-USER-STATUS-01 and -02 cover online renewal, activity, deletion, TTL, and optional state across client RPC, legacy HTTP, modern HTTP and gRPC. Redis tests exercise two independent application shards and batch operations across distinct slots on a three-primary Redis Cluster. Step 4.5 acceptance is complete on the local phase branch. Step 4.6 covers blocking and revocation. [Connection settings](../operations/connections.md) · [User status settings](../operations/user-status.md)

## Step 4.6 progress

CS-ACCESS-REVOKE-01 through -04 exercise memory, Redis and PostgreSQL on pairs of nodes. They cover blocking and unblocking, token ID revocation, connection and channel-specific issuance cutoffs, live expiry and refresh. After a single memory node restarts, its surviving peer restores all three rule types, including channel-specific cutoffs. Restarting both nodes clears memory rules and preserves durable rules. The owner selected independent opt-ins and a required nonempty subject for invalidation. The default method surface is covered by the OSS API comparison. [Operator settings](../operations/access-revocation.md) · [KD-36](../compatibility/known-differences.md)

The scoped race tests, both module vulnerability scans and the pinned library comparison passed. The library comparison reproduced all 1,531 baseline outcomes, including five expected skips. Thirty-second fuzz runs passed for CEL policy, channel routing and memory survey messages. On an Apple M3 Pro with Go 1.27.4 and `GOMAXPROCS=1`, five paired runs against step 4.5 reproduced the default connect, refresh and subscribe-token allocation counts (15, 12 and 13). Median times were 1,687/1,728, 1,587/1,729 and 1,925/1,837 ns/op respectively, with overlapping sample ranges.

## Phase exit

Local acceptance completed on 2026-12-02 on `phase-4/authorization`. The 13 compatibility profiles passed in differential and golden modes. They cover `m`, `r`, `r-opt`, `r-lists`, `rs`, `rc`, `rsh`, `n`, `n-raw`, `p`, `p-notify`, `cloud` and `kafka`. The existing OSS transcripts matched the pinned reference and goldens. Eight new phase-specific transcripts cover labels, metadata and capabilities. The authorization tests cover grant sources and precedence, CEL cost exhaustion, live clients on two nodes and recovery after node loss.

Phase 4 merged into `main` on 2026-12-02 at `c407ff8`. [PR #10](https://github.com/xantos008/centrifunahuy-na-go/pull/10)

The separate channel-variable proxy extension, EXT-18, has its requested design in ADR-0033. Its wire contract remains proposed. [Compatibility suite](../testing/compatibility-suite.md)
