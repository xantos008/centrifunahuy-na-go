# Implementation phase 5 — administration and operation rate limits

Phase 5 starts from `c407ff8`, the merge of [phase 4](https://github.com/xantos008/centrifunahuy-na-go/pull/10) into `main`. The [implementation order](../compatibility/feature-matrix.md#implementation-order) defines its scope. The inherited admin handler registers `/admin/init`, `/admin/auth` and `/admin/api` under the configured prefix. The last route dispatches multiple server API actions. Both the HTTP route and the dispatched action matter for authorization.

## Sequence and acceptance

| Step | Matrix rows | Evidence required |
|---|---|---|
| 5.1 Admin access policy | OSS-ADM-01, PRO-06.01 | Inventory public and protected routes and every action reachable through the admin dispatcher. Exercise anonymous, viewer and admin access through the mounted handler, including a custom prefix. Verify viewer reads, rejection of mutations before execution and deny-by-default handling for unclassified actions. Compare existing password, token and insecure-mode behavior with the pinned OSS baseline. |
| 5.2 OIDC and sessions | PRO-05.01–03, PRO-06.01, EXT-07 | Use a development identity provider for discovery, PKCE, claim-based access, role union and default-role cases. Exercise browser and server-side flows, issuer, signature and audience checks, state, nonce, callback binding, cookie flags, CSRF, expiry and logout. Verify startup during an IdP outage and login after recovery. |
| 5.3 Audit | PRO-06.02, EXT-08 | Check login and privileged actions for actor, role, target and outcome in the process log across log levels. Check the separate server API audit boundary. Exercise request correlation, append-only PostgreSQL storage, sink failure and access to exports. Check captured events for secrets and payloads. |
| 5.4 Configuration and snapshots | PRO-07.01 (beta), PRO-08.01, EXT-12 | Verify effective configuration and the non-defaults view on the serving node. Check redaction in HTTP responses, including nested credentials and DSNs. Exercise connection and channel snapshots with PostgreSQL and ClickHouse, gather-time label filters, retention, multi-node coverage and one unavailable node. Verify pagination, export and partial results through the versioned extension API for the applicable snapshot and connection views. |
| 5.5 Tracing and admin UI | PRO-02.01–05, PRO-37.01–03 | Exercise user and channel traces through the documented HTTP endpoint and the UI, including token and API-key access, role checks, audit, CEL filtering, redacted downloads, bounded buffering and shutdown. Test the independent UI with viewer and admin sessions, including inspector actions, instance name before login, status aggregates and custom web assets. Record which inspector data depends on the later push platform. |
| 5.6 Operation rate limits | PRO-04.01–09 | Exercise per-connection and per-user buckets in memory and per-user limits across two Redis-backed nodes. Verify configuration validation, RPC and namespace overrides, dry-run metrics, error 111, error-limit disconnects and cleanup operations under exhaustion. Measure the enabled and disabled paths under the same load. |

Use the [admin UI decision](../architecture/adr/0016-admin-ui.md), [admin API contracts](../architecture/adr/0025-admin-api-contracts.md) and [threat model](../security/threat-model.md) for all six steps. Use the [pinned inventory](../research/pro-feature-inventory.md) and [open questions](../research/open-questions.md) when a route, response or default is undocumented. Cedrazeka-specific admin endpoints belong under `/admin/x/v1/`.

## Step 5.1 progress

The mounted admin handler resolves the caller's role once per request. Its command dispatcher checks each decoded method against the viewer read allowlist before executing it. Tests inventory all 39 legacy method IDs, including reserved values with names, and cover both numeric and text forms. A memory-backed history test observes the result of admin writes and checks that denied viewer commands leave publications intact. Route tests exercise the default and custom prefixes. Viewer tests supply the role at the authentication boundary. Operator login as a viewer depends on OIDC in step 5.2. [Admin access](../operations/admin-access.md)

Step 5.1 passed local acceptance. CS-ADMIN-01 verifies password login, signed-token access, explicit insecure mode and publication delivery on both the pinned OSS server and Cedrazeka. All 53 applicable memory-profile scenarios passed in differential and golden modes. Vet, lint, admin and API tests with and without the race detector, a 30-second viewer-policy fuzz run and vulnerability scans of both Go modules passed. [Recorded reference transcript](../../test/compat/testdata/golden/m/CS-ADMIN-01.json)

## Step 5.2 progress

With OIDC enabled, the public-client flow accepts a signed access JWT from a PKCE client. The confidential flow exchanges the code on the server, checks the ID token and encrypts it in a host-only session cookie. Both paths apply access and role expressions to the verified claims on each request. The signed-password login remains available when OIDC is off. [Operator settings and session routes](../operations/admin-access.md#configure-oidc)

The mounted HTTP tests use a local TLS identity provider. They exercise PKCE exchange, state, nonce, issuer, signature, audience, role fallback and union, CSRF, expiration, logout and login after a discovery outage. They also check the public bootstrap response and re-evaluate a session on a second handler with a different role policy or signing secret. Browser behavior in these tests is modeled by an OAuth client and cookie jar. Step 5.5 covers the built-in browser UI. [Flow tests](../../internal/admin/oidc_flow_test.go)

Step 5.2 passed local acceptance. All 53 applicable memory-profile compatibility scenarios passed in differential and golden modes with OIDC off, including CS-ADMIN-01. The OIDC operator example passed strict CLI configuration validation. Vet, lint, focused unit and race tests, 30-second fuzz runs for OIDC URLs and claims policies, both module vulnerability scans and the license check passed. Step 5.3 covers admin audit events and durable storage.

## Step 5.3 progress

Admin login, logout, command and export handlers record audited actions at their authorization and execution boundaries. Mounted tests check the verified actor, role, target, request ID and outcome for password and OIDC access, including viewer denials and failed commands within an HTTP 200 response. They capture process output at info, error and none and check that fixture secrets, publication payloads and server HTTP/gRPC API calls are absent. [Operator settings and examples](../operations/admin-access.md#audit-log)

PostgreSQL 18.7 integration tests exercise the restricted service role, concurrent appends, a fixed export cutoff, filtering, cancellation and database recovery. A separate HTTP run with PostgreSQL 14.20 verified the production executable, schema provisioning, persisted events after an application restart, continued process logging during an outage and successful durable appends after recovery. Retention runs under the schema owner's credentials. [Schema and grants](../../internal/adminaudit/postgres_schema.sql) · [Storage integration tests](../../internal/adminaudit/postgres_test.go)

Step 5.3 passed local acceptance. All 53 applicable memory-profile compatibility scenarios passed in both differential and golden modes, including CS-ADMIN-01 with audit off. Formatting, vet, both project lint targets, unit and race tests, two 30-second fuzz runs (identifier normalization and export filters), both module vulnerability scans and the license check passed.

## Step 5.4 progress

The serving-node config tree masks credentials before serialization, compares against naming-mode defaults without environment overrides, and distinguishes reloaded policies from startup settings. The mounted HTTP suite covers viewer and admin reads, nested credentials and the non-default view after a reload.

Beta snapshots persist metadata in PostgreSQL and capture rows directly from each participating node into native ClickHouse. The stored coverage lists only nodes that acknowledged collection. Live pages resurvey the cluster. Both views support bounded pagination and admin-only JSON download. Anonymous-only capture uses an explicit empty user. [Routes, filters, provisioning and retention](../operations/admin-snapshots.md)

Local acceptance exercised two production server processes sharing Redis, PostgreSQL 16.16 and ClickHouse 25.8.33.6. A suspended server remained in the cluster registry: captures reported two known nodes and one responder, and resuming it restored complete live results. A 30-second retention policy removed the expired capture from listings and returned 404 for metadata and rows. Standalone and two-shard ClickHouse/Keeper storage tests covered native writes, distributed reads, tied timestamps, acknowledged-node filtering and restricted PostgreSQL cleanup.

Step 5.4 passed local acceptance. All 53 applicable memory-profile compatibility scenarios passed in each of differential and golden mode. Vet, lint, focused unit and race tests, four 30-second fuzz runs, both module vulnerability scans and the license check passed. The ClickHouse cluster test used one replica per shard. Multi-replica failover remains unverified.

## Step 5.5 progress

Bun 1.4.4 installs the frozen dependency tree and runs the TypeScript checks and Vite build for the embedded React console. Public OIDC exchanges browser-bound codes with S256 PKCE; confidential OIDC uses the existing encrypted session and CSRF header. Password and explicit insecure mode retain the legacy initialization contract. The status view uses node information from the admin dispatcher. The inspector resolves a single user or channel, reports missing node coverage, and confirms mutations before dispatch. Push device counts depend on the later push platform; licensing data is excluded by the compatibility baseline. [Console and inspector](../operations/admin-tracing.md)

The documented trace route accepts an admin session or its own API key. Frames are projected before entering a bounded per-stream queue or crossing nodes. A local producer never evaluates operator CEL or waits for HTTP or cluster I/O. The browser and HTTP client receive the same redacted NDJSON records. [Fields, access rules, sampling and limits](../operations/admin-tracing.md#stream-and-download-a-trace)

Step 5.5 passed local acceptance. Two production processes sharing Redis traced a remote client's commands and outgoing channel publications. Shutdown closed both HTTP streams. The status view matched six server counter families and both client-name gauges. Custom assets and the web proxy served under a custom prefix. Chromium exercised public PKCE as a viewer and confidential OIDC as an admin. The admin confirmed a disconnect, stopped a live trace and downloaded its NDJSON file. The browser checks parsed each downloaded record and checked the selected user.

From `web/admin`, a clean `bun install --frozen-lockfile`, `bun --bun run check` and `bun --bun run build` reproduced the embedded assets. Both Go modules passed vulnerability scans. Vet, lint, focused unit and race tests, license checks and 30-second fuzz runs for trace selectors, trace requests and inspector queries passed. The command benchmark reported zero allocations per operation with tracing disabled, idle and active (`go test -run=^$ -bench=^BenchmarkTraceCommand$ -benchmem -count=3 -cpu=1 ./internal/admintrace`). All 53 applicable memory-profile scenarios passed in each of differential and golden mode, including the legacy admin initialization response.

## Step 5.6 progress

Client operations check connection, local user and distributed user budgets in that order. Each memory layer applies its total after the command rule. A single atomic Redis operation evaluates all intervals of the selected rule. The mounted WebSocket tests check a method override shared by two connections, namespace dry-run accounting, protocol error 111, and internal errors that leave the client's error budget intact. With three subscriptions and an exhausted total, the server acknowledged all three unsubscribes and released their channels before closing with code 3509. With one shared-poll tracking slot, a client could track a new key after an over-budget untrack. [Operator settings](../operations/operation-rate-limits.md) · [WebSocket tests](../../internal/app/rate_limit_test.go)

The JSON, YAML and TOML round trips preserve the case and punctuation of legacy RPC method names. Strict CLI validation passed for the operator example in both naming modes. CS-RATE-01 compares publish replies against a source-derived transcript and checks delivery independently at a subscriber. The compared OSS reference and SUT use their original configurations. [Expected replies](../../test/compat/testdata/expected/CS-RATE-01.json)

The two-node acceptance used separate Cedrazeka processes on loopback with Redis 8.4.0. It ran once with engine connection reuse and once with a separate Redis server for rate limits. Two connections for one user shared connect, publish and RPC budgets. The subscriber observed the accepted publications, a second user retained its own budget and unsubscribe succeeded under exhaustion. Store tests exercised concurrent debits, cancellation, failure, refill and idle expiry. [Redis integration test](../../internal/pro/ratelimit/redis_test.go)

To repeat the Go and compatibility checks, run the following commands.

```sh
go vet ./...
make lint
go test -count=1 ./internal/admin ./internal/admintrace ./internal/app ./internal/client ./internal/config/... ./internal/configtypes ./internal/pro/ratelimit
go test -race -count=1 ./internal/admin ./internal/admintrace ./internal/app ./internal/client ./internal/config/... ./internal/configtypes ./internal/pro/ratelimit
go test -run='^$' -fuzz='^FuzzRateLimitFileDecode$' -fuzztime=30s -parallel=2 ./internal/config
go test -run='^$' -fuzz='^FuzzOperationBucket$' -fuzztime=30s -parallel=2 ./internal/pro/ratelimit
go test -run='^$' -bench='^BenchmarkOperationRPC$' -benchmem -count=3 -cpu=1 ./internal/pro/ratelimit
.bin/govulncheck ./...
(cd test/compat && ../../.bin/govulncheck ./...)
make licenses-check
make compat-all COMPAT_PROFILES=m
```

Set `CEDRAZEKA_TEST_RATE_LIMIT_REDIS_ADDRESS` to an isolated local Redis address to include the store test in the normal and race runs. The memory compatibility runs used the equivalent isolated Compose profile and explicit loopback ports.

On an Apple M3 Pro with Go 1.27.4 and one CPU, the median cost of the same successful in-process RPC across three runs was 742.9 ns/op with limits disabled, 941.4 ns/op with a connection bucket and 1,001 ns/op with both connection and local user buckets. All three measured 176 B/op and four allocations per operation. This benchmark measures dispatch and memory checks. Redis latency depends on the network and store.

Step 5.6 passed local acceptance. All 54 applicable CS scenarios and the additional HTTP/2 WebSocket regression passed in both differential and golden runs on the memory profile. The eight focused Go packages passed ordinary and race tests. Vet, lint for both modules, license verification and both vulnerability scans passed. The two 30-second fuzz runs completed 242,879 configuration decodes and 186,791 bucket cases. The distributed checks used standalone Redis instances. Sentinel and Cluster failover were outside this step's two-node acceptance run.

## Phase exit

Run the OIDC security suite and a route-and-action authorization matrix for all shipped admin entry points, including pagination and export. Exercise each documented role through both the browser and direct HTTP requests. Record the compatibility results for inherited behavior, the storage and two-node scenarios, and the applicable quality gates before opening the phase PR.

Local acceptance for all six steps completed on 2026-12-03 on `phase-5/admin`. The final mounted tests exercised anonymous, viewer and admin requests for all 39 legacy command IDs in both numeric and text form. Confidential OIDC sessions exercised the snapshot and live-connection routes, including authorization for subsequent pages and exports. The admin suite also covered both OIDC flows, CSRF, logout, expiry, provider recovery, redacted config, audit export, tracing and inspector access. The ordinary and race runs both passed. [Command inventory](../../internal/admin/access_test.go) · [Inspection matrix](../../internal/admin/snapshots_test.go)

The browser evidence comes from the step 5.5 Chromium runs. The PostgreSQL, ClickHouse and partial-node evidence comes from steps 5.3 and 5.4. Step 5.6 adds the two-node Redis results and final memory compatibility suite above. Push-device inspection depends on the later push platform. Snapshot replication across multiple ClickHouse replicas remains unverified.

Publication handoff is one PR from `phase-5/admin` to `main` titled **Phase 5: operator administration and client operation rate limits**. Before publication, the phase branch incorporated `main` at `70bf961` after Dependabot PRs [#11](https://github.com/xantos008/centrifunahuy-na-go/pull/11) and [#12](https://github.com/xantos008/centrifunahuy-na-go/pull/12) merged. With that dependency graph, all 54 memory scenarios and the HTTP/2 WebSocket regression passed in both modes. The affected Go packages passed race tests, and vet, lint, license verification and both vulnerability scans passed. [PR #13](https://github.com/xantos008/centrifunahuy-na-go/pull/13) merged into `main` at `b3fb0b5`. Local `main` was synchronized to that commit before phase 6 began.
