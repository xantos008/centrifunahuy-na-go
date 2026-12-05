# Known differences from the baseline

These are deliberate deviations from OSS/PRO v6.10.3 behavior, and places where we cannot verify parity. A compatibility-suite diff (ADR-0028) is allowed only for scenarios mapped to an `accepted` entry here. Extensions are also listed as EXT-* rows in the feature matrix. Every entry needs a reason and a status. Accepted entries need an ADR.

Status values:
- `proposed`: Phase 0 recommendation.
- `pending DEC-nn`: blocked on a user decision (see [open-questions.md](../research/open-questions.md) §A).
- `accepted`.

## Not implemented

| # | Item | Reason | Status |
|---|---|---|---|
| KD-01 | SockJS transport, Tarantool engine | Removed upstream in v6 | accepted (fact) |
| KD-02 | Shared poll relay (PRO-27.05) | Upstream says "in progress, not officially supported" | proposed |
| KD-03 | Dictionary compression (PRO-30); connect `flag`/`dict`/`profile` fields are decoded and ignored | Upstream page is `draft: true`, unreleased | accepted (DEC-06, ADR-0024) |
| KD-04 | Ephemeral client publications / schemas (PRO-29) | Page unlisted; no release note | accepted (DEC-06, ADR-0024) |
| KD-05 | PRO licensing: license keys, sandbox limits, license-expiry metric | Not a product feature for us; must not be replicated | accepted |
| KD-06 | Anonymous usage stats reporting (`usage_stats`) | Our product sends no telemetry. The inherited reporter (`internal/usage`) is never started (step 1.3); the config key is accepted and ignored | accepted |
| KD-07 | Redis `history_use_lists` (deprecated upstream) | Deprecated; limitations differ between docs and code (INFRA-CONFLICT-04) | inherited, deprecated, not recommended (D2-4; CS-HIST-01 on `r-lists` confirms forward order for `reverse: true`) |
| KD-08 | Bidirectional gRPC client transport | Does not exist upstream; the user declined it | accepted (DEC-03, ADR-0021) |

## Transport behavior

| ID | Upstream observation | Cedrazeka behavior | Status |
|---|---|---|---|
| KD-09 | The WebTransport listener with a static certificate rejects HTTP/3 negotiation with TLS alert 120. | Both naming modes negotiate `h3` and serve the client stream. CS-TRANS-06 checks each side of the difference. | Accepted by [ADR-0031](../architecture/adr/0031-webtransport-http3-alpn.md). |
| KD-18 | The unidirectional WebSocket handler can terminate the server after accepting an HTTP/2 connection. | The connection loop keeps the HTTP/2 request alive and delivers the initial connect push. | Accepted by [ADR-0032](../architecture/adr/0032-unidirectional-websocket-http2.md). |

## Same feature, different internals (not observable through public APIs)

| # | Item | Difference | Status |
|---|---|---|---|
| KD-10 | Redis / PostgreSQL / NATS data layout | Inherited from upstream at import (DEC-01), but **not a contract**: default prefixes differ (ADR-0022), and PRO modules add keys and control messages. **Mixed clusters with Centrifugo nodes are not supported** | accepted (DEC-05, ADR-0023) |
| KD-11 | PostgreSQL transactional publishing | The exception to KD-10: the SQL surface apps call (`cf_stream_*` functions etc.) is a public contract and matches the docs. Verified black-box in CS-PUB-07 (phase-2 step 2.6): identical function signatures and result columns, commit/rollback, idempotency, version suppression, `_strict`, top position, history removal | accepted (CS-PUB-07, 2026-11-16) |
| KD-12 | ClickHouse schema | Our own versioned DDL. The pinned guide provides example schemas for the five exports (PRO-OQ-10). Column semantics follow the documented export fields. Cedrazeka adds a deployment scope, a schema version ledger and named inserts that preserve legacy subscription arrays. [Migration](../operations/clickhouse-analytics.md#provisioning-startup-and-migration) | implemented (6.5) |
| KD-13 | Push device ID format | Upstream format is not public (PRO-OQ-16). Ours is opaque and sortable | proposed |
| KD-14 | Singleflight, shared position sync, rate-limit internals | We match the documented observable result, not the internal algorithm | accepted (CLAUDE.md) |
| KD-15 | Admin UI look and text | Our own design and copy. The inherited embedded upstream UI (`internal/webui`) is removed from the build | accepted (CLAUDE.md, ADR-0016, ADR-0022) |
| KD-16 | Admin HTTP API shape | OSS admin endpoints inherited unchanged; documented PRO endpoints implemented to the docs; anything else only under `/admin/x/v1/*` and labeled EXTENSION. The experimental recorder and its CSV require the Cedrazeka setting `clickhouse_analytics.flight_recorder.enabled`. [Dashboard behavior](../operations/clickhouse-analytics.md#query-stored-events-in-the-console) | accepted (DEC-07, ADR-0025) |
| KD-17 | Product names | Default mode uses own names (`CEDRAZEKA_*` env, `cedrazeka_*` metrics, own gRPC packages and Kafka headers). `compat: centrifugo` restores `CENTRIFUGO_*`, `centrifugo_*`, and the upstream gRPC service names and Kafka headers | accepted (DEC-04, ADR-0022); names per DEC-12 |

## Stricter than upstream (security hardening beyond the docs)

| # | Item | Upstream (documented) | Ours | Status |
|---|---|---|---|---|
| KD-20 | JWKS fetch (client and server API) | Template/regex safety check for dynamic JWKS (OSS 6.7.0); other protections undocumented (OQ-AUTH-02) | Client and server API JWKS use same-origin redirects, a 1 MiB decoded cap, a one-second timeout and optional dial-time private-address blocking. New client providers and server API verifiers require fixed HTTPS endpoints. | implemented |
| KD-21 | Admin OIDC | PKCE, discovery, per-request token checks. Server flow uses an encrypted Secure HttpOnly cookie and binds login to the originating browser. | Server flow checks state and nonce. Host-only cookies expire after five minutes for login and at the earlier of eight hours or ID token expiry for sessions. Cookie-authenticated POSTs require `X-CSRF-Token`. Session routes live under `/admin/x/v1/oidc/`. Renew with a fresh authorization code login. [Admin session contract](../operations/admin-access.md#server-side-login-for-a-custom-ui) | implemented and tested (5.2, EXT-07, PRO-OQ-11) |
| KD-22 | Audit log | Process log line `component=admin_audit`; server API calls are not audited | Same log line, plus an optional durable append-only sink and request IDs | implemented (5.3), off by default; [storage and export](../operations/admin-access.md#durable-storage-and-retention) |
| KD-23 | CEL | Resource limits undocumented | 10,000 cost units, 10 ms deadline, 4,096 expression bytes, 64 KiB JSON metadata and nesting depth 64. Evaluation failures grant no access. | implemented |
| KD-24 | Labels | Size limits undocumented (PRO-OQ-15) | Optional `client.label_limits` caps on final count and decoded key/value byte lengths. Each defaults to zero (disabled) per the project owner. | implemented (EXT-10) |
| KD-25 | gRPC server API | No auth by default | Same default (compatibility), plus a startup WARN when exposed without a key | proposed |
| KD-26 | gRPC server reflection | Describes `centrifugal.centrifugo.api.CentrifugoApi` | In default mode the API service is `cedrazeka.api.v1.Api`, but reflection still describes only the upstream name; `grpcurl` by our name needs `api/proto/cedrazeka/api.proto` | accepted (limitation; ADR-0022), revisit in phase 9 |
| KD-27 | Prometheus client-label budgets | The public PRO guide advises trusted, finite value sets and defines `app_*` names and empty values. It leaves numeric limits and overflow semantics unspecified. | Cedrazeka validates up to four keys, admits 16 safe values per key and admits 64 nonempty tuples per process. Overflow uses `other` and preserves empty values. These limits apply to metric export. [Operator settings](../operations/connection-metrics.md#client-labels) | accepted ([ADR-0038](../architecture/adr/0038-bounded-metric-dimensions.md)) |

## Observability behavior

| ID | Upstream observation | Cedrazeka behavior | Status |
|---|---|---|---|
| KD-28 | The OSS library at the pinned revision omits the channel from successful subscribe timing and resolves the namespace again during inflight subscription removal. The public PRO guide specifies opt-in namespace resolution. | Successful stream and map client subscribe timing includes the channel namespace when enabled. Each inflight subscription decrements the same namespace series that recorded its increment, including across routing reloads. [Namespace rules](../operations/namespace-metrics.md) | accepted ([ADR-0038](../architecture/adr/0038-bounded-metric-dimensions.md)) |
| KD-29 | The pinned OSS server defines the optional `NodeResult.process` protobuf field and leaves it unset. The public PRO guide describes per-node readings. | The authenticated info API includes a sample after two successful reads. An older peer or an unavailable sample leaves the field absent. The admin Status view shows CPU percent and RSS in MiB. [Process stats](../operations/process-and-error-reporting.md) | implemented (6.4) |

## Extensions (additive, off by default or invisible to compatible clients)

| # | Item | Why |
|---|---|---|
| KD-30 | Readiness endpoint with backend checks | Upstream `/health` always returns 200 `{}` (INFRA-CONFLICT-18). We keep `/health` identical and add a separate readiness path |
| KD-31 | Snapshot coverage fields (`nodes_responded`, `nodes_known`, partial flag) | SPEC requires them; not documented upstream |
| KD-32 | Analytics field suppression / PII controls beyond `export_users`/`export_channels` | Cedrazeka clears configured columns before storage and filters sensitive header names and values. The dashboard also enforces suppression when reading historical rows. [Privacy settings](../operations/clickhouse-analytics.md#select-and-suppress-event-data) |
| KD-33 | Multi-tenancy | Upstream has no first-class tenant, only patterns. v1 is deployment-per-tenant. New PRO storage carries a constant `scope` (EXT-05) so full multi-tenancy stays possible (DEC-02, ADR-0014) |
| KD-34 | Server-controlled tags on personal gRPC proxy streams (EXT-19) | The owner requested hot refresh and enforcement on both direct stream directions. The pinned direct writer bypasses hub filtering. [ADR-0035](../architecture/adr/0035-direct-stream-tags-filter.md) |
| KD-35 | Connection inspection opt-in | The owner chose `connections.enabled` (default false) to preserve OSS HTTP 404 and gRPC Unimplemented. Enable it on each node for the PRO listing. Cedrazeka bounds scans and response size. [Settings](../operations/connections.md) |
| KD-36 | Access revocation opt-in and invalidation subject | Each feature requires an explicit opt-in or a persistent storage selection. The owner requires a nonempty `invalidate_user_tokens.user` across transports. Empty and omitted subjects both return error 107, protecting anonymous sessions. [Settings](../operations/access-revocation.md) |
| KD-37 | Snapshot data and access | The v6.9.0 notes mention headers and metadata in snapshot responses. The versioned Cedrazeka view exposes IDs, SDK, transport, labels and subscription names. It omits arbitrary headers and opaque application data that may contain credentials. Viewers can inspect redacted config and rows. Bulk download and snapshot creation require an admin. [Inspection contract](../operations/admin-snapshots.md) |
| KD-38 | Trace representation and access | The public trace API has an unstable stream format. Cedrazeka streams NDJSON frame metadata, omits opaque payloads and credentials before replication, and reserves capture and download for admins. Optional CEL, sampling, count and time bounds apply to this projection. [Trace limits](../operations/admin-tracing.md) |
| KD-39 | Map cache memory and full-state value limits | A separate estimated 128 MiB budget per broker cache applies to retained data, including pins and unlimited channel-count mode. Derived streams serialize JSON values and reject filtered grants. [Cache limits and authorization](../operations/map-cache.md) |
| KD-40 | Shared Poll retention and notification limits | Cedrazeka limits retained payloads to 128 MiB per node, accepts hints up to 256 KiB and 4,096 items, and caps pending batches at 4,096 keys. Timer polling supplies current values after a missed hint or cache miss. [Operator settings](../operations/shared-poll.md) |
| KD-41 | Fast HTTP proxy response size | Cedrazeka bounds decoded successful responses at 16 MiB per request in fast HTTP/1.1 mode. The upstream public performance guide gives no limit. [Proxy settings](../operations/connection-runtime.md#http-proxies) |
