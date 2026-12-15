# Source register

Initial source access was on **2026-11-15**. Later reference observations are listed below. Version pins are in [baseline.md](../compatibility/baseline.md). Hierarchy follows CLAUDE.md: official docs and release notes come first, then official repositories, then provider docs, then black-box experiments. Secondary sources are leads only.

## 1. Repositories (read-only clones; nothing executed)

| Source | URL | Version / commit | License | Used for |
|---|---|---|---|---|
| Docs site | https://github.com/centrifugal/centrifugal.dev | `69da71466274f741bfe924bbf4a62a9124ec5776` (2026-11-13) | Apache-2.0 | All OSS/PRO feature semantics (`docs/`), blog posts (`blog/`), /pro comparison table (`src/pages/components/ComparisonTable.jsx`), sidebar status (`sidebars.js`) |
| Centrifugo OSS | https://github.com/centrifugal/centrifugo | tag `v6.10.3`, `4b6d86e23452a6fa1bd424ffe4526862efae85b8` | Apache-2.0 | Config keys/defaults (`internal/configtypes`), server API schema (`internal/apiproto/api.proto`), proxy schema (`internal/proxyproto/proxy.proto`), uni gRPC schema (`internal/unigrpc/unistream`), CLI. Cited as `[src]` = observed implementation, not contract |
| Client protocol | https://github.com/centrifugal/protocol | v0.23.1 (pinned by OSS go.mod); HEAD read `4455d8ea79cfd62206cc4ee6f32025da63fa1654` | MIT | `definitions/client.proto`: Command/Reply/Push wire schema |
| centrifuge library | https://github.com/centrifugal/centrifuge | OSS pins `v0.40.2-0.20261031074606-ae446d43faf0`; HEAD read `8888c6eee1c4e3a390d2fac511ccee19456f4eb4` (newer, see CORE-OQ-18) | MIT | Cross-check of codes, transports, engine capabilities (`[src]` only) |
| Centrifugo PRO releases | https://github.com/centrifugal/centrifugo-pro | README/SECURITY only, `0b35c13595ac6a77c2aa8a7abda5fdbab9ce9abc`; **no binaries downloaded** | proprietary product, public repo has no code | Versioning policy |

| centrifuge library (pinned) | module proxy | `v0.40.2-0.20261031074606-ae446d43faf0` (downloaded 2026-11-15) | MIT | Engine interfaces and extension points (overview §7, ADR-0029), re-verified at the exact pinned version |
| Admin web UI | https://github.com/centrifugal/web | `main` (embedded in OSS as `internal/webui`) | MIT (GitHub API) | Provenance PRV-04 only. Removed from our build; never copied |
| Swagger UI | https://github.com/swagger-api/swagger-ui | `v4.18.1` (per `misc/scripts/update_swagger_web.sh`) | Apache-2.0 | Provenance PRV-05 |
| Reference image | docker.io/centrifugo/centrifugo | `v6.10.3`, digest `sha256:33fdbbce7d195dde316cbde17bc1d2a17b9e345de82799d1ec3c2bb8916e3803` (verified 2026-11-15) | Apache-2.0 | Compatibility suite `ref` target (ADR-0028) |
| Go SDK | https://github.com/centrifugal/centrifuge-go | `v0.13.0` (2026-10-21) | MIT | Compatibility suite client |

## 2. Release notes

| Source | URL | Range read | Used for |
|---|---|---|---|
| OSS releases | https://github.com/centrifugal/centrifugo/releases | v6.0.0 … v6.10.3 (via `gh release view`) | Minimum versions, behavior changes (e.g. strict JSON 6.10.0, per-ns limits 6.10.3) |
| PRO releases | https://github.com/centrifugal/centrifugo-pro/releases | v6.0.0 … v6.10.3 | PRO min versions, status changes, conflicts (PRO-OQ-02/04) |
| Release-note pages in the docs repo | `release_notes/v6.8.0_oss_day1.md`, `v6.8.0_pro_day1.md` | — | v6.8.0 feature set |

## 3. Documentation pages → feature IDs

The URL uses the page front-matter `id`. Each ID points to a row in [feature-matrix.md](../compatibility/feature-matrix.md); detail lives in the annexes.

| URL | Repo path | Requirements supported (feature IDs) |
|---|---|---|
| https://centrifugal.dev/docs/getting-started/design | `docs/getting-started/design.md` | delivery/ordering/presence model (architecture overview §3, ADR-0008, ADR-0019) |
| https://centrifugal.dev/docs/getting-started/ecosystem | `docs/getting-started/ecosystem.md` | OSS-OPS-13 |
| https://centrifugal.dev/docs/getting-started/highlights | `docs/getting-started/highlights.md` | (read; context only) |
| https://centrifugal.dev/docs/getting-started/installation | `docs/getting-started/installation.md` | OSS-OPS-01, OSS-OPS-02, OSS-OPS-03, OSS-OPS-04, OSS-OPS-05, OSS-OPS-06, OSS-OPS-07 |
| https://centrifugal.dev/docs/getting-started/migration_v4 | `docs/getting-started/migration-v4.md` | OSS-PROTO-16 |
| https://centrifugal.dev/docs/getting-started/migration_v6 | `docs/getting-started/migration-v6.md` | OSS-ENG-00, OSS-TRANS-08 |
| https://centrifugal.dev/docs/pro/access_revoke | `docs/pro/access_revoke.md` | PRO-15.01, PRO-15.02, PRO-15.03 |
| https://centrifugal.dev/docs/pro/admin_idp_auth | `docs/pro/admin_idp_auth.md` | orphan duplicate page (not in sidebar); superseded by the sidebar page, see pro-feature-inventory §0 |
| https://centrifugal.dev/docs/pro/admin_ui | `docs/pro/admin_ui.md` | PRO-05.01, PRO-05.02, PRO-05.03, PRO-06.01, PRO-06.02, PRO-07.01, PRO-08.01, PRO-09.05, PRO-37.01, PRO-37.02, PRO-37.03 |
| https://centrifugal.dev/docs/pro/analytics | `docs/pro/analytics.md` | PRO-03.01, PRO-03.02, PRO-03.03, PRO-03.04, PRO-03.05, PRO-03.06, PRO-03.07, PRO-03.08, PRO-03.09, PRO-03.10 |
| https://centrifugal.dev/docs/pro/bandwidth_optimizations | `docs/pro/bandwidth_optimizations.md` | OSS-PROTO-13, PRO-23.01, PRO-23.02, PRO-23.03, PRO-23.04 |
| https://centrifugal.dev/docs/pro/capabilities | `docs/pro/capabilities.md` | PRO-17.01, PRO-17.02 |
| https://centrifugal.dev/docs/pro/cel_expressions | `docs/pro/cel_expressions.md` | PRO-19.01 |
| https://centrifugal.dev/docs/pro/channel_cache_empty | `docs/pro/channel_cache_empty.md` | orphan duplicate page (not in sidebar); superseded by the sidebar page, see pro-feature-inventory §0 |
| https://centrifugal.dev/docs/pro/channel_state_events | `docs/pro/channel_events.md` | orphan duplicate page (not in sidebar); superseded by the sidebar page, see pro-feature-inventory §0 |
| https://centrifugal.dev/docs/pro/channel_patterns | `docs/pro/channel_patterns.md` | PRO-18.01 |
| https://centrifugal.dev/docs/pro/client_authentication | `docs/pro/client_authentication.md` | PRO-10.01, PRO-10.02, PRO-11.01, PRO-11.02, PRO-11.03, PRO-11.04 |
| https://centrifugal.dev/docs/pro/client_message_batching | `docs/pro/client_msg_batching.md` | PRO-24.01 … PRO-24.06 |
| https://centrifugal.dev/docs/pro/connections | `docs/pro/connections.md` | PRO-14.01 |
| https://centrifugal.dev/docs/pro/delta_at_most_once | `docs/pro/delta_at_most_once.md` | orphan duplicate page (not in sidebar); superseded by the sidebar page, see pro-feature-inventory §0 |
| (not published: `draft: true`) | `docs/pro/dictionary_compression.md` | OSS-PROTO-14, PRO-30 (excluded) |
| https://centrifugal.dev/docs/pro/client_publications | `docs/pro/draft_client_publications.md` | PRO-29 (unlisted; excluded) |
| https://centrifugal.dev/docs/pro/event_hooks | `docs/pro/event_hooks.md` | PRO-16.01, PRO-16.02 |
| https://centrifugal.dev/docs/pro/install_and_run | `docs/pro/install_and_run.md` | PRO-36, PRO-42 |
| https://centrifugal.dev/docs/pro/map_subscriptions | `docs/pro/map_subscriptions.md` | PRO-26.01, PRO-26.02, PRO-26.03, PRO-26.04, PRO-26.05, PRO-26.06 |
| https://centrifugal.dev/docs/pro/namespace_engines | `docs/pro/namespace_engines.md` | orphan duplicate page (not in sidebar); superseded by the sidebar page, see pro-feature-inventory §0 |
| https://centrifugal.dev/docs/pro/observability_enhancements | `docs/pro/observability_enhancements.md` | PRO-09.01, PRO-09.02, PRO-09.03, PRO-09.04, PRO-09.06, PRO-09.07, PRO-09.08, PRO-09.09, PRO-09.10, PRO-09.11, PRO-35 |
| https://centrifugal.dev/docs/pro/overview | `docs/pro/overview.md` | PRO feature list, sandbox limits (PRO-36, not applicable) |
| https://centrifugal.dev/docs/pro/performance | `docs/pro/performance.md` | PRO-34.01, PRO-34.02, PRO-34.03, PRO-34.04, PRO-34.05 |
| https://centrifugal.dev/docs/pro/process_stats | `docs/pro/process_stats.md` | PRO-09.05 (orphan page) |
| https://centrifugal.dev/docs/pro/push_notifications | `docs/pro/push_notifications.md` | PRO-01.01, PRO-01.02, PRO-01.03, PRO-01.04, PRO-01.05, PRO-01.06, PRO-01.07, PRO-01.08, PRO-01.09, PRO-01.10, PRO-01.11, PRO-01.12, PRO-01.13, PRO-01.14 … (+9) |
| https://centrifugal.dev/docs/pro/rate_limiting | `docs/pro/rate_limiting.md` | PRO-04.01, PRO-04.02, PRO-04.03, PRO-04.04, PRO-04.05, PRO-04.06, PRO-04.07, PRO-04.08, PRO-04.09 |
| https://centrifugal.dev/docs/pro/scalability | `docs/pro/scalability.md` | OSS-ENG-06, OSS-ENG-19, PRO-20.01, PRO-20.02, PRO-21.01, PRO-21.02, PRO-22.01, PRO-32, PRO-32.01, PRO-32.02, PRO-33, PRO-33.01, PRO-33.02, PRO-33.03, PRO-40.01, PRO-40.02 |
| https://centrifugal.dev/docs/pro/server_api_enhancements | `docs/pro/server_api_enhancements.md` | PRO-12.01, PRO-12.02, PRO-31 |
| https://centrifugal.dev/docs/pro/server_tags_filter | `docs/pro/server_tags_filter.md` | PRO-25.01 |
| https://centrifugal.dev/docs/pro/shared_poll | `docs/pro/shared_poll.md` | PRO-27.01, PRO-27.02, PRO-27.03, PRO-27.04, PRO-27.05 |
| https://centrifugal.dev/docs/pro/tracing | `docs/pro/tracing.md` | PRO-02.01, PRO-02.02, PRO-02.03, PRO-02.04, PRO-02.05 |
| https://centrifugal.dev/docs/pro/user_status | `docs/pro/user_status.md` | PRO-13.01, PRO-13.02, PRO-13.03 |
| https://centrifugal.dev/docs/server/admin_web | `docs/server/admin_web.md` | OSS-ADM-01 |
| https://centrifugal.dev/docs/server/authentication | `docs/server/authentication.md` | OSS-AUTH-01, OSS-AUTH-02, OSS-AUTH-03, OSS-AUTH-04, OSS-AUTH-05, OSS-AUTH-06, OSS-AUTH-07, OSS-AUTH-08 |
| https://centrifugal.dev/docs/server/cache_recovery | `docs/server/cache_recovery.md` | OSS-HIST-04, OSS-HIST-05, OSS-SUB-08 |
| https://centrifugal.dev/docs/server/channel_permissions | `docs/server/channel_permissions.md` | OSS-AUTH-12, OSS-AUTH-13, OSS-AUTH-14, OSS-AUTH-15, OSS-CH-04, OSS-HIST-12, OSS-PERM-01, OSS-PERM-02, OSS-PRES-06 |
| https://centrifugal.dev/docs/server/channel_token_auth | `docs/server/channel_token_auth.md` | OSS-AUTH-09, OSS-AUTH-10, OSS-AUTH-16 |
| https://centrifugal.dev/docs/server/channels | `docs/server/channels.md` | OSS-CH-01, OSS-CH-02, OSS-CH-03, OSS-CH-04, OSS-CH-05, OSS-CH-06, OSS-HIST-01, OSS-HIST-02, OSS-HIST-03, OSS-HIST-05, OSS-HIST-06, OSS-HIST-07, OSS-HIST-08, OSS-PERM-02 … (+3) |
| https://centrifugal.dev/docs/server/codes | `docs/server/codes.md` | OSS-PROTO-08, OSS-PROTO-09 |
| https://centrifugal.dev/docs/server/configuration | `docs/server/configuration.md` | OSS-ADM-01, OSS-API-05, OSS-AUTH-00, OSS-AUTH-11, OSS-CFG-01, OSS-CFG-02, OSS-CFG-03, OSS-CFG-05, OSS-CFG-06, OSS-CFG-07, OSS-CFG-08, OSS-CFG-09, OSS-CFG-10, OSS-CFG-11 … (+20) |
| https://centrifugal.dev/docs/server/console_commands | `docs/server/console_commands.md` | OSS-CLI-01 |
| https://centrifugal.dev/docs/server/consumers | `docs/server/consumers.md` | OSS-CONS-01, OSS-CONS-02, OSS-CONS-03, OSS-CONS-04, OSS-CONS-05, OSS-CONS-06, OSS-CONS-07, OSS-CONS-08, OSS-CONS-09, OSS-CONS-10, OSS-CONS-11 |
| https://centrifugal.dev/docs/server/delta_compression | `docs/server/delta_compression.md` | OSS-SUB-09 |
| https://centrifugal.dev/docs/server/engines | `docs/server/engines.md` | OSS-ENG-00, OSS-ENG-01, OSS-ENG-02, OSS-ENG-03, OSS-ENG-04, OSS-ENG-05, OSS-ENG-06, OSS-ENG-07, OSS-ENG-08, OSS-ENG-09, OSS-ENG-10, OSS-ENG-11, OSS-ENG-12, OSS-ENG-13 … (+5) |
| https://centrifugal.dev/docs/server/history_and_recovery | `docs/server/history_and_recovery.md` | OSS-HIST-01, OSS-HIST-03, OSS-HIST-06, OSS-HIST-09, OSS-HIST-10, OSS-PROTO-15 |
| https://centrifugal.dev/docs/server/infra_tuning | `docs/server/infra_tuning.md` | OSS-OPS-10 |
| https://centrifugal.dev/docs/server/load_balancing | `docs/server/load_balancing.md` | OSS-OPS-09 |
| https://centrifugal.dev/docs/server/map_subscriptions | `docs/server/map_subscriptions.md` | OSS-API-01, OSS-SUB-04, OSS-SUB-05 |
| https://centrifugal.dev/docs/server/monitoring | `docs/server/monitoring.md` | OSS-OBS-01, OSS-OBS-03 |
| https://centrifugal.dev/docs/server/observability | `docs/server/observability.md` | OSS-OBS-01, OSS-OBS-02, OSS-OBS-04, OSS-OBS-05, OSS-OBS-07, OSS-OBS-08, PRO-09.02 |
| https://centrifugal.dev/docs/server/presence | `docs/server/presence.md` | OSS-PRES-01, OSS-PRES-02, OSS-PRES-03, OSS-PRES-04, OSS-PRES-07 |
| https://centrifugal.dev/docs/server/proxy | `docs/server/proxy.md` | OSS-PROTO-11, OSS-PROXY-01, OSS-PROXY-02, OSS-PROXY-03, OSS-PROXY-04, OSS-PROXY-05, OSS-PROXY-06, OSS-PROXY-08, OSS-PROXY-09, OSS-PROXY-10, OSS-PROXY-11, OSS-PROXY-12, OSS-PROXY-13, OSS-PROXY-14 … (+9) |
| https://centrifugal.dev/docs/server/proxy_streams | `docs/server/proxy_streams.md` | OSS-PROXY-07, OSS-SUB-07 |
| https://centrifugal.dev/docs/server/publication_filtering | `docs/server/publication_filtering.md` | OSS-SUB-10 |
| https://centrifugal.dev/docs/server/server_api | `docs/server/server_api.md` | OSS-API-01, OSS-API-02, OSS-API-03, OSS-API-04, OSS-CFG-14, OSS-SDK-04, OSS-SUB-14 |
| https://centrifugal.dev/docs/server/server_sdks | `docs/server/server_sdks.md` | OSS-OPS-12, OSS-SDK-04 |
| https://centrifugal.dev/docs/server/server_subs | `docs/server/server_subs.md` | OSS-SUB-02, OSS-SUB-03 |
| https://centrifugal.dev/docs/server/shared_poll | `docs/server/shared_poll.md` | OSS-SUB-06 |
| https://centrifugal.dev/docs/server/tls | `docs/server/tls.md` | OSS-OPS-08, OSS-TLS-01, OSS-TLS-02 |
| https://centrifugal.dev/docs/transports/client_api | `docs/transports/client_api.md` | OSS-PROTO-09, OSS-PROTO-15, OSS-SDK-01, OSS-SDK-03, OSS-SUB-01, OSS-SUB-02 |
| https://centrifugal.dev/docs/transports/client_protocol | `docs/transports/client_protocol.md` | OSS-PROTO-01, OSS-PROTO-02, OSS-PROTO-04, OSS-PROTO-05, OSS-PROTO-06, OSS-PROTO-08, OSS-PROTO-10, OSS-PROTO-15, OSS-SUB-13 |
| https://centrifugal.dev/docs/transports/client_sdk | `docs/transports/client_sdk.md` | OSS-PROTO-03, OSS-SDK-02 |
| https://centrifugal.dev/docs/transports/http_stream | `docs/transports/http_stream.md` | OSS-TRANS-03 |
| https://centrifugal.dev/docs/transports/overview | `docs/transports/overview.md` | OSS-PROTO-06 |
| https://centrifugal.dev/docs/transports/sockjs | `docs/transports/sockjs.md` | OSS-TRANS-08 |
| https://centrifugal.dev/docs/transports/sse | `docs/transports/sse.md` | OSS-TRANS-04 |
| https://centrifugal.dev/docs/transports/uni_client_protocol | `docs/transports/uni_client_protocol.md` | OSS-PROTO-11, OSS-TRANS-09 |
| https://centrifugal.dev/docs/transports/uni_grpc | `docs/transports/uni_grpc.md` | OSS-TRANS-13 |
| https://centrifugal.dev/docs/transports/uni_http_stream | `docs/transports/uni_http_stream.md` | OSS-TRANS-11 |
| https://centrifugal.dev/docs/transports/uni_sse | `docs/transports/uni_sse.md` | OSS-TRANS-12 |
| https://centrifugal.dev/docs/transports/uni_websocket | `docs/transports/uni_websocket.md` | OSS-TRANS-02, OSS-TRANS-10 |
| https://centrifugal.dev/docs/transports/websocket | `docs/transports/websocket.md` | OSS-PROTO-03, OSS-PROTO-07, OSS-TRANS-01, OSS-TRANS-02 |
| https://centrifugal.dev/docs/transports/webtransport | `docs/transports/webtransport.md` | OSS-TRANS-06 |

Blog posts cited by the annexes (e.g. `blog/2025-01-16-centrifugo-v6-released.md`, `blog/2026-07-27-app-owned-state-stream-subscriptions.md`, `blog/2026-08-17-tuning-idle-connections`) are treated as secondary to docs. Where they conflict with the docs, the conflict is recorded (PRO-OQ-08).

## 4. Third-party / provider specifications (to be read in the phase that needs them)

| Topic | Authoritative source | Needed in phase |
|---|---|---|
| WebSocket | RFC 6455, RFC 7692 (permessage-deflate), RFC 8441 (WS over HTTP/2) | 1, 3 |
| JWT / JWK / JWKS | RFC 7519, RFC 7515, RFC 7517, RFC 7518, RFC 8037 (EdDSA) | 1, 4 |
| OIDC / OAuth | OpenID Connect Core 1.0, Discovery 1.0, RFC 7636 (PKCE), RFC 9700 (OAuth security BCP) | 5 |
| CEL | https://github.com/google/cel-spec (language), cel-go docs (cost limits) | 4 |
| SSE | WHATWG HTML Living Standard §Server-sent events | 3 |
| HTTP/3 / WebTransport | RFC 9114, draft-ietf-webtrans-http3 | 3 (experimental) |
| Redis | https://redis.io/docs (Streams, PUB/SUB, sharded PUB/SUB, Cluster, Sentinel, hash-field TTL 7.4) | 2 |
| PostgreSQL | https://www.postgresql.org/docs/16/ (LISTEN/NOTIFY, advisory locks) | 2 |
| NATS | https://docs.nats.io (core, JetStream consumers/acks) | 2, 3 |
| ClickHouse | https://clickhouse.com/docs (MergeTree, TTL, Distributed, native protocol) | 6 |
| FCM | https://firebase.google.com/docs/cloud-messaging (HTTP v1 API) | 8 |
| APNs | https://developer.apple.com/documentation/usernotifications (token/cert auth, HTTP/2) | 8 |
| HMS Push Kit | https://developer.huawei.com/consumer/en/hms/huawei-pushkit | 8 |
| Web Push | RFC 8030, RFC 8291, RFC 8292, RFC 8188 | 8 |
| OpenTelemetry | https://opentelemetry.io/docs/specs/ (OTLP, env config) | 6 |
| Prometheus | https://prometheus.io/docs/practices/naming/, native histograms | 1, 6 |

These are recorded as the sources we will use; their content was **not** verified in Phase 0 beyond what the Centrifugo docs reference. Each phase re-verifies the relevant spec and records the version here.

## Reference observations on 2026-11-23

The pinned Centrifugo OSS reference image in §1 was run locally against the memory profile. CS-RPC-01 exercises OSS-SUB-12 and CS-TRANS-01 exercises the POST paths of OSS-TRANS-11 and OSS-TRANS-12 and the corresponding push framing in OSS-TRANS-09. See the [scenario catalogue](../testing/compatibility-suite.md) for scope.

## Connection labels on 2026-12-01

The public PRO v6.10.3 contract for PRO-11.01 and PRO-11.04 gives connection labels a string-to-string shape, fixes them at connect time, and includes them on subscribe callbacks independently of connection metadata. [Authentication docs at 69da714](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_authentication.md#client-labels)

For PRO-11.03, the connect proxy supplies the same string map in `result.labels` when it authenticates a tokenless connection. A client presenting a connection JWT bypasses the connect proxy. [Connect proxy response at 69da714](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_authentication.md#from-the-connect-proxy-response)

For PRO-11.02, the public contract specifies global and per-provider mapping, precedence over direct labels, skipping missing paths and gjson string conversion. The accompanying claim explorer checks mapping keys and simple paths and distinguishes a missing path from a present JSON null (empty string). Its preview also coerces values in the direct labels object. Cedrazeka validates that object against the documented string-map type and applies string conversion only to mapped values. [Authentication docs at 69da714](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_authentication.md#extracting-labels-from-jwt-claims) · [Public claim explorer at the same revision](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/src/components/auth/claims.js)

For PRO-11.04 the public contract lists seven request types with connect-time labels, independently of metadata settings. Both gRPC streaming subscription methods start with the same label-bearing `SubscribeRequest`, directly or in a stream envelope. Cedrazeka applies the subscribe rule to that initial request in both modes. [Outgoing proxy requests](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_authentication.md#outgoing-proxy-requests-always-carry-labels) · [Public proxy schema at v6.10.3](https://github.com/centrifugal/centrifugo/blob/v6.10.3/internal/proxyproto/proxy.proto)

For PRO-10.01, the beta global mapping assigns verified claim values to top-level metadata fields. The public explorer starts from the direct metadata object or an empty object, skips absent paths and copies present JSON values including null. The PRO page describes the result as fixed at connect. The pinned OSS handler also supports replacing direct metadata on refresh. Cedrazeka preserves that behavior for connections opened without metadata mapping. [PRO contract at 69da714](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_authentication.md#extracting-meta-from-jwt-claims) · [Public claim explorer](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/src/components/auth/claims.js) · [OSS v6.10.3 client handler](https://github.com/centrifugal/centrifugo/blob/v6.10.3/internal/client/handler.go)

For EXT-10 the pinned client-label contract specifies the string map, with no numerical count or byte limits. On 2026-12-01 the project owner selected separate opt-in limits for count, key bytes and value bytes. Each defaults to zero to preserve connection admission on upgrade. [Client labels at 69da714](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_authentication.md#client-labels) · [KD-24](../compatibility/known-differences.md)

## Multiple JWKS providers on 2026-12-01

For PRO-10.02 the beta configuration selects active providers by issuer and optional audience. The public routing explorer uses declaration order when an audience array matches several providers. Connection claim mappings come from the selected provider. With the mode enabled, an empty route set rejects all tokens. [PRO v6.10.3 authentication contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_authentication.md#multiple-jwks-providers) · [Routing explorer at the same revision](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/src/components/auth/jwks.js) · [Separate subscription verifier](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/channel_token_auth.md#separate-subscription-token-config)

For PRO-12.01 the pinned public API contract specifies optional issuer, audience and scope, and bearer precedence when an API key is also configured. The release notes distinguish temporary JWKS fetch failure from invalid credentials. They specify token reuse while the verifying key remains current and the need to check time on every call and repeat signature verification at least once a minute. [API authentication contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/server_api_enhancements.md#jwks-authentication) · [PRO v6.10.2 release](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.10.2)


For PRO-18.01 a slash selects pattern routing only when enabled. The complete matching route wins in static-first order, including fallback from a dead end. The interactive example documents partial literal segments, duplicate shapes and validation. The owner selected a distinct proxy extension (ADR-0033). [Channel patterns at 69da714](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/channel_patterns.md) · [Public matcher](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/src/components/channelpatterns/engine.js)

For PRO-19.01 the pinned examples use CEL as the last grant source and expose six variables. Subscribe-time delivery options retain their own permission checks. Cedrazeka uses the CEL-Go module already pinned by the repository tooling, with program cost accounting and interruption on context cancellation. [CEL contract at 69da714](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/cel_expressions.md) · [Permission order](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/channel_permissions.md) · [CEL-Go v0.32.0](https://pkg.go.dev/cel.dev/cel-go@v0.32.0/cel)

For PRO-17.01 and PRO-17.02 the pinned contract defines additive connection and subscription permissions, reconnect on changed connection rules and replacement of subscription grants on token refresh. The public permissions explorer illustrates flat wildcard matching. The extra match mode in the explorer is recorded as PRO-OQ-25. [Capabilities](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/capabilities.md) · [Channel permissions](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/channel_permissions.md) · [Capability explorer](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/src/components/capabilities/engine.js)

## Publication filters and event hooks on 2026-12-01

For PRO-25.01 the pinned public contract grants the backend control of a per-subscription filter on initial subscribe and refresh. The pinned library enforces it on broker delivery, stream recovery, map synchronization, history access and delta negotiation. [Server filter contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/server_tags_filter.md) · [Library subscription options](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0/options.go) · [Proxy schema](https://github.com/centrifugal/centrifugo/blob/v6.10.3/internal/proxyproto/proxy.proto)

The project owner requested enforcement and refresh on personal gRPC subscribe streams. The pinned direct write API bypasses the broker. EXT-19 checks each publication there as well as passing the filter to the library. [Direct write implementation](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0/client_experimental.go) · [Subscription stream protocol](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/proxy_streams.md)

For PRO-16.01–02 the event hooks page documents Redis-backed presence, including a separate presence manager, delayed vacancies, bounded queues, application acknowledgements and retry. The pinned schema confirms both RPCs. The channel configuration page includes named cache-empty proxies. The public contract leaves numeric batch and queue caps open. Cedrazeka's settings and local bounds are in the operator guide. [Event hooks](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/event_hooks.md) · [Channel options](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/channels.md) · [Service definitions](https://github.com/centrifugal/centrifugo/blob/v6.10.3/internal/proxyproto/proxy.proto)

On 2026-12-01 step 4.5 rechecked the pinned [connection listing](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/connections.md), [targeted operations](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/server_api_enhancements.md) and [user status](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/user_status.md) against the v6.10.3 public API schema and the pinned centrifuge hub and control APIs. These specify selection, token summaries, result field presence and last-online versus last-active timestamps for PRO-12.02, PRO-14.01 and PRO-13.01–03.
The custom status field and its optional validation pattern are described on `UpdateUserStatusRequest.state` in the [pinned public API schema](https://github.com/centrifugal/centrifugo/blob/4b6d86e23452a6fa1bd424ffe4526862efae85b8/internal/apiproto/api.proto). The docs site's [v6 configuration converter](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/src/components/converterv6.jsx) also names `user_status.state_regex`.

Step 4.6 verified the [blocking and token revocation contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/access_revoke.md), [client codes](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/codes.md) and [public commands](https://github.com/centrifugal/centrifugo/blob/4b6d86e23452a6fa1bd424ffe4526862efae85b8/internal/apiproto/api.proto) on 2026-12-01. The page specifies separate connection and channel invalidation, immediate blocking and Redis or PostgreSQL persistence. The owner selected opt-in enablement and uniform rejection of empty invalidation subjects.

## Admin access policy on 2026-12-02

For OSS-ADM-01, v6.10.3 registers public initialization and password login, then authenticates the legacy admin command dispatcher with the signed admin token or explicit insecure mode. For PRO-06.01 the pinned public documentation gives password access the admin role and allows viewers to inspect data while reserving changes for admins. It leaves the precise wire response to a denied command unspecified. [OSS admin handler](https://github.com/centrifugal/centrifugo/blob/4b6d86e23452a6fa1bd424ffe4526862efae85b8/internal/admin/handlers.go) · [Documented roles](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/admin_ui.md#roles)

## Admin OIDC sources checked on 2026-12-02

The pinned admin UI page specifies the public-client JWT access token, audience fallback, per-request checks, and required OIDC settings. For the confidential client flow, it specifies the HTTPS callback, `client_id` as the ID token audience, and the encrypted Secure HttpOnly cookie. The PRO v6.10.0 release notes confirm browser binding, startup without an available identity provider, CEL validation from `checkconfig`, and viewer fallback when roles are set. The release notes mention `cookie_domain` in a logout fix. The config page leaves that setting and its behavior unspecified. [Pinned admin UI docs](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/admin_ui.md#sso-for-admin-ui-oidc) · [PRO v6.10.0 release](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.10.0)

OpenID Connect Core 1.0 and Discovery 1.0, both incorporating errata set 2 (December 2023), specify code flow, ID token validation and issuer discovery. RFC 7636 (September 2015) specifies S256 PKCE. RFC 9700 (January 2025) covers exact redirect matching and the role of PKCE and nonce in binding authorization responses. The Cedrazeka session lifetime, CSRF header and session routes are recorded under EXT-07. [OIDC Core](https://openid.net/specs/openid-connect-core-1_0.html) · [OIDC Discovery](https://openid.net/specs/openid-connect-discovery-1_0.html) · [RFC 7636](https://www.rfc-editor.org/rfc/rfc7636.html) · [RFC 9700](https://www.rfc-editor.org/rfc/rfc9700.html)

## Phase 5.3 admin audit

The pinned public admin UI documentation for PRO v6.10.0 specifies an opt-in info-level process event, including viewer denials, with actor, access method, role, IP, target and result. The example uses `api.publish` and `ok`. It excludes payloads and server API calls. PostgreSQL retention, pagination, request correlation and sink failure handling are Cedrazeka extensions. Reviewed 2026-12-02. [Pinned audit contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/admin_ui.md#audit-log)

## Phase 5.4 configuration and snapshots (accessed 2026-12-02)

The pinned admin UI guide describes a serving-node configuration tree with inline documentation, a non-default filter and server-side masking. It describes beta snapshots with PostgreSQL metadata, per-node native ClickHouse writes and configurable raw-data retention. The v6.9.0 release added explicit anonymous and unfiltered connection gathering. The pinned analytics guide names both snapshot tables and specifies that label filtering happens during collection. The release notes also mention session headers and metadata. KD-37 records the narrower exported projection. The admin routes and pagination below are Cedrazeka extensions under ADR-0025. [Admin guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/admin_ui.md) · [Snapshot TTL](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/analytics.md#snapshots-ttl) · [PRO v6.9.0 release](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.9.0)

## Step 5.5 sources checked on 2026-12-03

The pinned trace guide specifies the user and channel selectors, the password token and trace API key, and saving an open stream to disk. The format is unstable. The inspector guide lists capability-dependent widgets, user actions, pre-login instance names and node aggregates. The release inventory dates the CEL filter and shutdown fix. [Trace guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/tracing.md) · [Inspector and status](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/admin_ui.md#inspector) · [Release inventory](pro-feature-inventory.md#pro-02-tracing-tracingmd--docsprotracing)

## Step 5.6 sources checked on 2026-12-03

The pinned operation limit guide specifies per-command defaults, the order of total and user checks, cleanup exceptions, dry-run accounting, override fallback and metric labels. The OSS protocol encodes map writes in publish frames and keyed track/untrack in subscription refresh frames. These are client operations even though they have no top-level protocol fields. [Operation limits](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/rate_limiting.md) · [Client dispatch](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0/client.go)

## Step 6.1 sources checked on 2026-12-03

For PRO-09.01, the pinned PRO guide documents metric segmentation by registered client name, `prometheus.additional_client_names` for custom names, and support for some official SDK names without configuration. The public guide leaves the exact PRO built-in set unspecified. The pinned protocol guide describes the overridable CONNECT `name` and gives `js`, `dart` and `swift` as examples. The pinned real-time SDK guide lists eight official clients. Cedrazeka uses the eight verified SDK defaults as its built-in names. [PRO observability guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#L9-L29) · [Client protocol guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/transports/client_protocol.md#L201-L206) · [Official SDK list](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/transports/client_sdk.md#L15-L26)

The SDK sources use the pinned Go SDK release and each other official repository's latest default-branch commit as of the 2026-11-15 baseline date.

| SDK | Default CONNECT `name` | Primary source |
|---|---|---|
| JavaScript | `js` | [Default](https://github.com/centrifugal/centrifuge-js/blob/0f427565a9bdf81bca7b5d9c3f0eccf9a900ae55/src/centrifuge.ts#L72) · [CONNECT encoding](https://github.com/centrifugal/centrifuge-js/blob/0f427565a9bdf81bca7b5d9c3f0eccf9a900ae55/src/centrifuge.ts#L1685) |
| Go | `go` | [Default](https://github.com/centrifugal/centrifuge-go/blob/v0.13.0/client.go#L178-L181) · [CONNECT encoding](https://github.com/centrifugal/centrifuge-go/blob/v0.13.0/client.go#L1898-L1902) |
| Dart | `dart` | [Default](https://github.com/centrifugal/centrifuge-dart/blob/ccdc9c0d57183a6c53bd7e6a08106dfe47e018c2/lib/src/client_config.dart#L23) · [CONNECT encoding](https://github.com/centrifugal/centrifuge-dart/blob/ccdc9c0d57183a6c53bd7e6a08106dfe47e018c2/lib/src/client.dart#L792) |
| Swift | `swift` | [Default](https://github.com/centrifugal/centrifuge-swift/blob/072d41b6a8745057116747778e8bd40cc0c8dcab/Sources/SwiftCentrifuge/Client.swift#L72) · [CONNECT encoding](https://github.com/centrifugal/centrifuge-swift/blob/072d41b6a8745057116747778e8bd40cc0c8dcab/Sources/SwiftCentrifuge/Client.swift#L1459) |
| Java | `java` | [Default](https://github.com/centrifugal/centrifuge-java/blob/a13c4efd53d6d6e6c0e341b3d40732d0578e672f/centrifuge/src/main/java/io/github/centrifugal/centrifuge/Options.java#L57) · [CONNECT encoding](https://github.com/centrifugal/centrifuge-java/blob/a13c4efd53d6d6e6c0e341b3d40732d0578e672f/centrifuge/src/main/java/io/github/centrifugal/centrifuge/Client.java#L1432) |
| Python | `python` | [Default](https://github.com/centrifugal/centrifuge-python/blob/8b9e7d3756a159ba0886fe9332a35f76145780eb/centrifuge/client.py#L313) · [CONNECT encoding](https://github.com/centrifugal/centrifuge-python/blob/8b9e7d3756a159ba0886fe9332a35f76145780eb/centrifuge/client.py#L921-L922) |
| Rust | `rust` | [Default](https://github.com/centrifugal/centrifuge-rust/blob/b46be09a0cd9c8523474259001fd7af829014722/crates/centrifuge-client/src/client.rs#L689) · [CONNECT encoding](https://github.com/centrifugal/centrifuge-rust/blob/b46be09a0cd9c8523474259001fd7af829014722/crates/centrifuge-client-core/src/machine/conn.rs#L291) |
| C# | `csharp` | [Default](https://github.com/centrifugal/centrifuge-csharp/blob/fbb20131c9a05570422b17fe25ab696f5e3041f7/src/Centrifugal.Centrifuge/ClientOptions.cs#L35) · [CONNECT encoding](https://github.com/centrifugal/centrifuge-csharp/blob/fbb20131c9a05570422b17fe25ab696f5e3041f7/src/Centrifugal.Centrifuge/Client.cs#L1220) |

## Step 6.2 sources checked on 2026-12-03

For PRO-09.02, the public observability guide specifies opt-in channel namespace resolution and uses inflight subscriptions as an example. The pinned Centrifuge source defines the families with `channel_namespace`, the namespace resolver and its channel-name cache. At that revision the successful stream and map subscribe paths omit the channel from command timing, and the subscription hub resolves it separately at gauge increment and decrement. Cedrazeka passes the channel into the timing path and records the namespace used at inflight registration. [Pinned PRO namespace setting](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#channel-namespace-resolution-for-metrics) · [Pinned collectors](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/metrics.go) · [Stream timing](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/client.go) · [Map timing](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/client_map.go) · [Subscription hub](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/hub.go)

For PRO-09.04 and PRO-39, the public guide specifies an opt-in list of client label keys, the `app_` prefix, empty values for absent keys and unchanged application-facing labels. It advises operators to select small, trusted vocabularies and gives no numeric cap or overflow policy. The pinned library reads the application map into its metric tuple cache before registration. Cedrazeka adds a projection hook at that boundary. The limits and overflow semantics are local design decisions. [Pinned PRO client-label contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#client-labels-as-prometheus-dimensions) · [Pinned metrics configuration](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/config.go) · [ADR-0038](../architecture/adr/0038-bounded-metric-dimensions.md)

On 2026-12-03, upstream master still passed the raw application map into the metrics cache during connection registration. [Centrifuge master at the checked commit](https://github.com/centrifugal/centrifuge/blob/7cc792c292fbd6c0d2612abf37fe7b3f855ca573/client.go#L4209-L4215)

## Step 6.3 sources checked on 2026-12-03

The public PRO guide pins the two enablement flags, both transports, shared ADC, resource identity and environment precedence, platform detection and the histogram and Summary mapping. The Go bridge gathers directly from a supplied Prometheus registry. Its producer converts gauges, monotonic counters, classic and native histograms and legacy summaries. [Pinned PRO contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#opentelemetry-metrics-export) · [Bridge v0.72.0](https://pkg.go.dev/go.opentelemetry.io/contrib/bridges/prometheus@v0.72.0) · [Go SDK reader v1.47.0](https://pkg.go.dev/go.opentelemetry.io/otel/sdk/metric@v1.47.0#PeriodicReader)

GCP and EC2 use the versioned OTel Go detectors. ECS v3 and v4 document the container endpoint and the task endpoint, ARN fields, region and optional zone data. Google documents ADC authentication and a maximum of 200 metric data points per request for direct SDK export. [GCP detector v1.47.0](https://pkg.go.dev/go.opentelemetry.io/contrib/detectors/gcp@v1.47.0) · [EC2 detector v2.6.0](https://pkg.go.dev/go.opentelemetry.io/contrib/detectors/aws/ec2/v2@v2.6.0) · [EC2 host identification](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/identify_ec2_instances.html) · [ECS v3](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/task-metadata-endpoint-v3.html) · [ECS v4 response](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/task-metadata-endpoint-v4-response.html) · [Google OTLP SDK configuration](https://docs.cloud.google.com/stackdriver/docs/otlp-metrics/use-sdks)

## Step 6.4 sources checked on 2026-12-03

The PRO guide describes per-node CPU and resident memory on the status screen and in the info API, refreshed every few seconds. The public v6.10.3 server protobuf specifies the wire fields, with CPU in percent and RSS in bytes. The Sentry guide defines opt-in error reporting, a project DSN, an environment and event sampling with a default of one. [Process stats guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/process_stats.md) · [Pinned public API schema](https://github.com/centrifugal/centrifugo/blob/v6.10.3/internal/apiproto/api.proto#L750-L788) · [Sentry settings](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#sentry-integration)

The error reporter uses the synchronous HTTP envelope transport from the MIT-licensed Sentry Go SDK. Cedrazeka owns sampling, field selection and queue limits. [Transport v0.50.0](https://github.com/getsentry/sentry-go/blob/v0.50.0/transport.go) · [SDK license](https://github.com/getsentry/sentry-go/blob/v0.50.0/LICENSE)

## Step 6.5 sources checked on 2026-12-03

The v6.10.3 public contract specifies opt-in export kinds, exact user and channel filters, connection header allowlists, native connections and independent startup ping and schema switches. The migration section requires probing enabled tables even with operator-managed DDL. It adds scalar subscription channels alongside earlier arrays and leaves historical rows intact. Cedrazeka's schema version ledger, deployment scope and field suppression are local extensions. [Pinned analytics and migration guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/analytics.md) · [Storage decision](../architecture/adr/0012-clickhouse-analytics.md) · [Deployment isolation](../architecture/adr/0014-multi-tenancy.md)

The storage adapter binds projected rows through clickhouse-go v2.50.0. It uses foreground inserts into distributed tables and additive column DDL. [Native driver](https://github.com/ClickHouse/clickhouse-go/tree/v2.50.0) · [Distributed table engine](https://clickhouse.com/docs/reference/engines/table-engines/special/distributed) · [Column migrations](https://clickhouse.com/docs/reference/statements/alter/column)

## Step 6.6 sources checked on 2026-12-03

The public analytics guide defines per-export row and batch limits, one immediate retry, periodic connection and subscription samples, per-command operation fields and the names and labels of flush metrics. It describes the transition to one row per subscription and namespace resolution for channels and RPC methods. The v6.10.3 release notes specify a final flush during graceful shutdown. [Pinned analytics guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/analytics.md) · [PRO v6.10.3 release](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.10.3)

## Step 6.7 sources checked on 2026-12-03

The public admin guide describes the trend catalog, four leaderboards, user and channel explorers and the experimental recorder. Its recorder uses browser-local time and exports UTC timestamps. The guide specifies export dependencies and retention gaps. Cedrazeka owns the query and CSV routes, opt-in recorder switch and access controls. [Pinned dashboard guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/admin_ui.md#analytics-dashboards) · [Pinned export guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/analytics.md)

## Step 6.8 sources checked on 2026-12-04

The pinned metric reference defines the channel state queue lag as a gauge in milliseconds with queue name and partition dimensions. It distinguishes client command limits from the distributed limiter and identifies the ClickHouse flush, batch and drop families. The Cedrazeka dashboard and alert thresholds are local operator assets. [Pinned PRO metric reference](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#pro-metrics-reference) · [Channel state hook](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/event_hooks.md#channel-state-events)

## Step 7.1 sources checked on 2026-12-05

The pinned scalability guide specifies opt-in `singleflight.enabled` for overlapping identical history, presence and presence stats requests, including automatic recovery through history. It documents `CENTRIFUGO_SINGLEFLIGHT_ENABLED` and a namespace option for sharing periodic position checks among positioned subscribers on a node. The pinned performance guide links to the scalability guide for these options. [Singleflight](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/scalability.md#L9-L48) · [Shared position sync](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/scalability.md#L50-L74)

The pinned open-source Centrifuge library exposes `UseSingleFlight`, which also covers map calls, and `SharedPositionSync` in the channel medium. All six request groups at that pin have package scope. The inherited history key concatenates the channel, offset and epoch using unescaped field separators. Cedrazeka scopes all six groups to each `Node`, quotes the channel and epoch in the history key, and wires the server flag to history and presence reads. [Pinned groups](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/node.go#L1566-L1573) · [Pinned history key](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/node.go#L1785-L1805) · [Pinned channel medium](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/channel_medium.go) · [Operator settings](../operations/read-coalescing.md)

## Step 7.2 sources checked on 2026-12-05

The pinned scalability guide documents named Redis, NATS and PostgreSQL stream brokers, named Redis presence managers, and separately configured Redis or NATS controllers for cluster coordination. The pinned map guide documents named map brokers, the `map.broker_name` selector, default map fallback and startup rejection of missing or disabled map broker references. [Per-namespace engines and custom controllers](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/scalability.md#L278-L424) · [Per-namespace map brokers](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/map_subscriptions.md#L228-L285)

The pinned open-source library exposes channel selectors for stream brokers, presence managers and map brokers. Cedrazeka uses those selectors to share namespace resolution between client subscriptions and API operations. Restart requirements protect the association between live subscriptions and their configured backend. Named NATS capability validation follows the documented limitations of the inherited data broker. [Library node configuration](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/config.go) · [OSS engine capabilities](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/server/engines.md#nats-broker) · [Operator settings](../operations/engines.md#namespace-routing)

## Step 7.3 sources checked on 2026-12-05

The pinned scalability guide documents subscription offload on Redis Sentinel and Cluster for the engine, stream broker and map broker. Presence reads use the replica client and require hash-field expiration, available since Redis 7.4. The map broker requires positive sharded Pub/Sub partitions on Redis Cluster. [Replica offload](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/scalability.md#L76-L151) · [Redis HEXPIRE](https://redis.io/docs/latest/commands/hexpire/) · [Redis Cluster map broker](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/map_subscriptions.md#L222-L226)

Sharded Pub/Sub partitions determine the Redis slots of both publications and their associated data. Precomputed tags spread partitions across slots and accept powers of two from 16 through 4096. Node grouping is experimental and assigns subscriptions by Redis node, rebuilding the assignments as topology changes. The guide documents the key-placement changes when enabling sharded Pub/Sub or switching tag schemes. [Sharded Pub/Sub, tag placement and node grouping](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/scalability.md#L153-L276) · [Sharded Pub/Sub in Redis](https://redis.io/docs/latest/develop/interact/pubsub/#sharded-pubsub)

## Step 7.4 sources checked on 2026-12-05

The pinned guide describes replica eligibility, shard-affine subscriber reads, the startup check for PostgreSQL hash compatibility, and stream history lag. It documents Redis and NATS fan-out, advisory lock ranges and startup rejection for overlapping ranges on identical primary DSNs. The stream broker uses the same configuration as the map broker. [Pinned PostgreSQL broker enhancements](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/map_subscriptions.md#postgresql-enhancements) · [Stream broker release notes](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.10.0)

The v6.8.0 notes specify replica polling for the PostgreSQL controller and primary-side writes and LISTEN/NOTIFY. Their linked configuration section is absent at the pinned documentation revision. The public server key remains open under ADR-0024. The Step 7.4 addendum documents the separate Cedrazeka configuration extension. [Controller release notes](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.8.0) · [Pinned scalability guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/scalability.md) · [Step 7.4 addendum](../plan/phase-7.md#controller-read-replica-configuration-addendum)

The v6.9.0 notes specify the shared storage connection limit and name the device and queue migration tables. The metric reference specifies eight PostgreSQL pool families with a pool label. Push documentation describes opt-in replica reads for eligible push storage operations. [Pool sizing and migration release notes](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.9.0) · [Pinned pool metric families](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#L353-L407) · [Pinned push storage contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/push_notifications.md#L653-L658)

Step 7.5 verified client frame and queue settings, channel batching and the latest-only delta conflict against the pinned client and bandwidth documentation. The server API reference specifies the 250 µs busy-send window, per-channel ordering, namespace opt-out and Redis routing. [Client message batching](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/client_msg_batching.md) · [Bandwidth optimizations](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/bandwidth_optimizations.md) · [Grouped publications](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/server_api_enhancements.md#grouped-publications)

Step 7.6 cross-checked the namespace settings, subscriber negotiation, and SDK-side debounce lifecycle on 2026-12-05. The pinned guide classifies channel compaction as beta. [Bandwidth controls](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/bandwidth_optimizations.md) · [Client wire schema](https://github.com/centrifugal/protocol/blob/v0.23.1/definitions/client.proto)

Step 7.7 verified cache defaults and sentinels, primary-backed bootstrap and reconciliation with replicas, prefix uniqueness, immediate JSON key/value snapshots, local changed ticks and the idle grace period against the pinned map subscription guide. Mounted tests used the public JSON and Protobuf codecs and the official JavaScript 5.8.0 SDK for Fossil reconstruction. The independent retained-memory budget and invalid-JSON handling are Cedrazeka decisions. [Pinned map enhancements](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/map_subscriptions.md) · [JavaScript SDK pin](https://github.com/centrifugal/centrifuge-js/tree/163dcbab9d5e23f41d1142e4631bcbabc2e2f62f) · [Operator guide](../operations/map-cache.md)

Step 7.8 checked versioned initial data, per-key Fossil negotiation, Redis and NATS notifications, namespace batching and adaptive polling against the public guide on 2026-12-05. The guide specifies proportional growth between 50% and 100% utilization and the recovery factor of 0.75. The relay has a separate work-in-progress status. [Pinned Shared Poll enhancements](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/shared_poll.md)

Step 7.9 on 2026-12-05 checked the default-off connection timer and WebSocket options, HTTP/1.1 proxy transport and codec compatibility against the pinned performance guide. The v6.10.0 notes extend the fast-client flag to all HTTP proxies. [Release notes](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.10.0) · [Pinned performance guide](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/performance.md)

The Phase 7 publishing follow-up on 2026-12-05 checked two separate upstream comparisons. The pinned guide compares OSS and PRO at a fixed Redis publication rate and reports server CPU and median API latency. The v6.9.7 release compares two PRO versions on Linux with isolated CPU sets and no Redis subscribers. It also reports increased median latency for single publishes with history. For idle connections the upstream test measures server CPU and RSS with a 25-second ping interval. [Pinned publishing results](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/performance.md#faster-publishing) · [v6.9.7 measurements](https://github.com/centrifugal/centrifugo-pro/releases/tag/v6.9.7) · [Idle WebSocket configuration and results](https://centrifugal.dev/blog/2026/08/17/tuning-idle-connections)

The history broadcast follow-up checked the pinned PRO fixed-rate history workload and public Redis EVAL key declarations, Lua error replies and ACL key checks on 2026-12-05. Cedrazeka calls its existing stream-history function in input order and returns an outcome per destination. The CPU and latency comparison uses the publisher's OSS control and a separate local OSS control. [Pinned PRO figures](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/performance.md#faster-publishing) · [Redis EVAL](https://redis.io/docs/latest/commands/eval/) · [Redis Lua API](https://redis.io/docs/latest/develop/programmability/lua-api/) · [Redis ACL](https://redis.io/docs/latest/operate/oss_and_stack/management/security/acl/)

On 2026-12-06 the broadcast comparison rechecked the two 1,000-channel rows for 256-byte publications. The vendor reports application CPU and p50 for both editions, each measured at the same offered rate. Its published table omits Redis CPU, p99 and per-publication allocation counts. [Centrifugo PRO publishing measurements](https://centrifugal.dev/docs/pro/performance#faster-publishing)

On 2026-12-12 the fresh-channel diagnostic checked how Redis 8.4.0 records the number of omitted arguments in a truncated SLOWLOG entry. The count includes the argument replaced by the omission marker. This lets the collector identify the EVAL wire format after each trial. [Redis 8.4.0 slow log](https://github.com/redis/redis/blob/60ba86f3c8b4e1ec96451171753a0a38e5c45a0c/src/slowlog.c)

On 2026-12-12 the controlled replay checked Redis 8.4.0's EVAL execution counter. Redis times the command procedure and accumulates its duration and call count for INFO commandstats. The replay uses the change in microseconds across one EVAL and times the client round trip independently. [Redis command timing](https://github.com/redis/redis/blob/60ba86f3c8b4e1ec96451171753a0a38e5c45a0c/src/server.c#L3784-L3814) · [Command statistics](https://github.com/redis/redis/blob/60ba86f3c8b4e1ec96451171753a0a38e5c45a0c/src/server.c#L3872-L3878)

### Broadcast performance comparison, 2026-12-15

For PRO-31 the public documentation describes sending a multi-channel broadcast to Redis in a few pipelined calls. Its 250 µs waiting window applies to busy single publishes. It also reports a separate JSON-only CPU comparison for 1,000-channel broadcasts. The published CPU and p50 figures for grouped publishing are relative to the vendor’s own OSS control. Grouped publishing was introduced in PRO v6.9.7. [Grouped publications](https://centrifugal.dev/docs/pro/server_api_enhancements#grouped-publications) · [Performance measurements](https://centrifugal.dev/docs/pro/performance#faster-publishing)
