# AI & dev tooling lock

Inventory date: 2026-11-15. Policy: CLAUDE.md "Claude Code skills and MCP setup" + SPEC.md §10. Nothing installed globally in this phase.

## Environment (inspected, nothing changed)

| Item | Value |
|---|---|
| Claude Code | 2.1.325 |
| Go | go1.27.4 darwin/arm64 |
| Docker | 29.9.3 (daemon running) |
| redis-server (host) | 8.4.0 — not used by the project; integration tests will use containers |
| psql (host) | 14.20 client only |
| nats-server, clickhouse | not installed (will use containers in Phase 2/5) |
| node / npx, uv / uvx | present (not used by any installed tool) |

### Pre-existing, user-level (not installed by this project, not modified)

| Kind | Name | Version / source | Note |
|---|---|---|---|
| plugin | ponytail | 4.9.0, user scope | minimalism guidance |
| skill | devops-engineer | 1.2.0, MIT, github.com/Jeffallan | user skill |
| skill | graphify | user skill | referenced by user's global CLAUDE.md |
| MCP | claude.ai Claude Docs / Google Drive / Google Sheets / Google Docs | claude.ai connectors | account-level; **not used for this repo** — no source code is sent to them |

No project-level `.claude/settings*.json` or `.mcp.json` existed.

## Installed by this project (project-local)

### Go dev tools — `tools/go.mod` (separate module, does not touch the product module)

Installed with `go get -tool` (Go ≥1.24 tool directives), checksums in `tools/go.sum`, `go mod verify` → `all modules verified`. Binaries built into gitignored `.bin/` with:
`go -C tools build -o ../.bin/ github.com/golangci/golangci-lint/v2/cmd/golangci-lint golang.org/x/vuln/cmd/govulncheck github.com/bufbuild/buf/cmd/buf`

| Tool | Version | License | Source | Purpose | Network | Smoke test |
|---|---|---|---|---|---|---|
| golangci-lint | v2.15.0 | GPL-3.0 (dev tool only, never linked into product) | github.com/golangci/golangci-lint | lint gate | none | `version` → 2.15.0 ✔ |
| govulncheck | v1.9.0 | BSD-3-Clause | golang.org/x/vuln (Go team) | vuln gate | queries vuln.go.dev (module paths/versions only, no source) | `-version` ✔ |
| buf | v1.75.0 | Apache-2.0 | github.com/bufbuild/buf | protobuf lint/breaking checks for client/server API schemas | none for lint/breaking (BSR only if explicitly used) | `--version` → 1.75.0 ✔ |

Side effect: modules were downloaded into the standard Go module cache (`$GOMODCACHE`), which is per-user cache, not an installation; no PATH, shell or global config changes.

### Project skills — `.claude/skills/` (written in-repo, no third-party code)

| Skill | Purpose |
|---|---|
| `compat-research` | how to verify behavior against the pinned baseline and update source register / matrix / open questions |
| `go-quality-gates` | exact gate commands from CLAUDE.md using the pinned tools |

## Evaluated, NOT installed (with reason)

SPEC §10 lists 28 skills. Not installed as separate skills: general Go/distributed/Redis/PostgreSQL/NATS/ClickHouse/gRPC/WebSocket/JWT/CEL/OTEL/frontend/K8s/tech-writing knowledge is already covered by the base model; a third-party skill adds supply-chain risk for no verified gain. Existing built-in skills cover `security-review`, `code-review`, `simplify`; user skill `devops-engineer` covers Docker/K8s/CI. Revisit per phase: add an in-repo skill only when a project-specific procedure exists (e.g. `protocol-golden` in Phase 1).

| MCP | Decision | Reason / what is needed |
|---|---|---|
| filesystem | not needed | Claude Code built-in Read/Write/Edit already scoped to repo |
| fetch / HTTP reader | not needed | built-in WebFetch; docs are read from pinned git clones |
| github (github/github-mcp-server) | **declined (DEC-08, 2026-11-15)** | requires a GitHub token; `gh` CLI already works read-only for release notes |
| context7 | **declined (DEC-08, 2026-11-15)** | third-party hosted service (queries leave the machine) |
| postgres / redis / clickhouse | deferred to Phase 2/5 | no local databases exist yet; reference `modelcontextprotocol/servers` postgres server is archived — pick a maintained one then, read-only, dev container DSN only |
| docker | not needed | `docker` CLI via Bash suffices |
| playwright | deferred to Admin UI phase | no UI yet |
| kubernetes/helm | deferred to Phase 7 | no dev cluster |
| memory, sequential-thinking | not installed | optional, no value over repo docs |

If any deferred MCP requires `npx`/`uvx` it would populate user-level caches (`~/.npm`, `~/.cache/uv`); per the "no global install" rule that will be raised with the user before installing.

## Decisions 2026-11-15 (ADR-0026)

- DEC-08: GitHub MCP and Context7 are not installed. Everything stays project-local: `tools/go.mod` → `.bin/`, `.claude/skills/`, and a future project `.mcp.json` only.
- `github.com/google/go-licenses/v2`: **not adopted** (step 1.6). It was replaced by the in-repo stdlib-only generator `scripts/thirdpartylicenses.go`. No new tool installed.
- Side effect, recorded for transparency: verifying centrifuge at the pinned pseudo-version (`go mod download`) put the module into the standard Go module cache (`$GOMODCACHE`), the same cache the dev tools use. This is a download cache, not an install.

## Test container images (phase 2, pinned by digest)

Pulled into the local Docker image store; used only by test compose files, never part of a Cedrazeka artifact.

| Image | Digest | License | Used by | Since |
|---|---|---|---|---|
| `redis:8.10.3-alpine` | `sha256:7958cfbb9d152f87dadfbc89f1b0b15938f0b81ff8982feb327476f4911935c3` | Redis 8: RSALv2 / SSPLv1 / AGPLv3 (tri-license; RSAL and SSPL are not OSI open source). Condition C1: using it only for tests does not make its license irrelevant; Redis is never shipped | `test/compat/docker-compose.yml` (`redis-ref`, `redis-sut`); `test/library/compose.isolated.yml` | 2.2 |
| `nats:2.15.3-alpine` | `sha256:558394a23dd3c36f2d3a64b51865fd09908010e80a542cea5e75c2af543ed62a` | NATS server: Apache-2.0. Current stable release on 2026-11-16 (same digest as `2-alpine`) | `test/compat/docker-compose.yml` (`nats-ref`, `nats-sut`) | 2.5 |
| `postgres:18.7-alpine` | `sha256:b6972e1115a4ff8eba5d7f7d19184926d1e16d7d1136ae1e1a7ebf286da0f015` | PostgreSQL License. Current release on 2026-11-16 (same digest as `18-alpine`); the docs require PostgreSQL 16+ | `test/compat/docker-compose.yml` (`postgres-ref`, `postgres-sut`) | 2.6 |
| `valkey/valkey:9.1.3-alpine` | `sha256:bf09d58e96d6b4524a15396b65b242bbe18beebbcc15a04d8ee75ddac62fae0b` | Valkey: BSD-3-Clause. Current release on 2026-11-16 (same digest as `9-alpine`) | `test/library/compose.isolated.yml` (library job, D2-6) | 2.10 |
| `golang:1.27.4-bookworm` | `sha256:4fa7c968ba93f1635670522dbb01a2c78150443e1385746924566079f36570ea` | Go: BSD-3-Clause; Debian packages under their own licenses | `test/library/compose.isolated.yml` (`tests`) | 2.10 |

Phase 2, step 2.10: the centrifuge library's own test-only modules (e.g. `github.com/quagmt/udecimal`, `github.com/prometheus/common`) were added to `$GOMODCACHE` by `go mod download` in the library module (`make library-test`). Download cache, not an install.

CI action added in step 2.10: `actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9` (v7.0.2, tag SHA from `git ls-remote` on 2026-11-16), library job results only.

### Phase 3 consumer test images

The compatibility suite starts queue providers in a dedicated Compose project. Each reference and Cedrazeka instance has its own network and data store.

| Profile | Image | Pinned manifest |
|---|---|---|
| cloud, Pub/Sub | `gcr.io/google.com/cloudsdktool/google-cloud-cli:572.0.0-emulators` | `sha256:727bf8869594d039959bddce6727aae1ea0fd464f3e5b31df55ab6fbb8e687c5` |
| cloud, SQS | `localstack/localstack:4.14` | `sha256:3ebc37595918b8accb852f8048fef2aff047d465167edd655528065b07bc364a` |
| kafka | `confluentinc/cp-kafka:8.0.0` | `sha256:9cdc8119cb39c45f0efa6da8e2220058020c7433e3ba3a3ce11a8006a18cb336` |
| azure, Service Bus | `mcr.microsoft.com/azure-messaging/servicebus-emulator` | `sha256:5a96d893b245031740f7d46e0fe5ff282d24b78c4b7d761dd57590f3f010a9b3` |
| azure, SQL Server | `mcr.microsoft.com/mssql/server:2022-latest` (linux/amd64) | `sha256:4525e3efac9f3e241cb003bb2ff2a82818b502f37e12049d788b1a9fa7e13b7f` |

The opt-in Azure profile requires operator acceptance of the Microsoft terms for both images. SQL Server uses Developer edition and a new password for each local run.

### Phase 6 analytics and snapshot test images

The [analytics fixture](../../test/analytics/compose.yml) runs two ClickHouse shards with Keeper and a separate PostgreSQL database for snapshot metadata. The [runner](../../test/analytics/run.sh) creates an isolated project with ephemeral loopback ports and a test TLS certificate per run. It removes the project and its volumes on exit.

| Image | Observed version | Pinned manifest |
|---|---|---|
| `clickhouse/clickhouse-server:25.8-alpine` | 25.8.33.6 | `sha256:87e0a5b72f5465b18eacca7c76850e7ff551c9795c50e451f5646299e5e24146` |
| `postgres:16` | 16.16 | `sha256:63e83b5a3dc36a917dccb76fe1bd2ac51f1ec9c1deb47ff20d4f04233bf6eae9` |

## Shared project skills

The instructions live in `.claude/skills/`. Each corresponding directory in `.agents/skills/` is a relative symlink for Codex discovery. ADR-0026 continues to govern project-local tooling. These instructions are authored in this repository and have no executable hooks, credentials, network permissions, or third-party packages.

| Skill | Workflow |
|---|---|
| `protocol-compatibility` | Wire behavior, SDKs and reference transcripts |
| `engine-integration` | Backend isolation, state, failover and library tests |
| `extension-architecture` | Extension seams, migration and decisions |
| `defensive-security-review` | Server-side policy, redaction, and bounded work |
| `isolated-ci` | Compose, pinned CI, dependency checks and release gates |
| `realtime-observability` | Traces, analytics, backpressure and benchmarks |
| `push-delivery` | Device lifecycle, queue behavior and provider contracts |
| `admin-contracts` | Admin API, role checks, audit and interface flows |

The architecture, operations and defensive review workflows adapt practices inspected in the local SinoMotors repositories. The instructions are specific to Cedrazeka’s Go runtime, test profiles and compatibility contract.

On 2026-11-24, all ten project skills passed `quick_validate.py` through their Codex paths. Each symlink resolved to its corresponding Claude skill file. The validation used PyYAML 6.0.4 from a temporary directory. The `isolated-ci` instructions now cover delegated parallel Compose runs, including endpoint selection and per-run logs.

## Frontend design and review skills

The following third-party skills were inspected and installed on 2026-12-03. The files live in `.claude/skills/` with relative symlinks in `.agents/skills/` for Codex discovery.

| Skill | Pinned upstream | License | Use |
|---|---|---|---|
| `frontend-design` | [anthropics/skills at `6e83444ffacecd38b93d1be8381967de84a427f6`](https://github.com/anthropics/skills/tree/6e83444ffacecd38b93d1be8381967de84a427f6/skills/frontend-design) | Apache-2.0, bundled `LICENSE.txt` | Visual direction, typography and layout. Markdown instructions only. |
| `ui-ux-pro-max` | [nextlevelbuilder/ui-ux-pro-max-skill at `5b829a25718a9156c809403bc09d259ca87e89b7`](https://github.com/nextlevelbuilder/ui-ux-pro-max-skill/tree/5b829a25718a9156c809403bc09d259ca87e89b7/.claude/skills/ui-ux-pro-max) | MIT, copied from the upstream root. The catalog retains its source and font license metadata. | Local design and UX search. The six Python scripts use the standard library. The installed skill includes its data and references. Upstream maintenance tests and fixtures were omitted. Trailing spaces in the design-system generator were normalized. |
| `web-design-guidelines` | [vercel-labs/agent-skills v1.1.0 at `5a37a6329fbad3666c3207392a6a7c0110e92efb`](https://github.com/vercel-labs/agent-skills/tree/5a37a6329fbad3666c3207392a6a7c0110e92efb/skills/web-design-guidelines) | MIT. The skill repository declares MIT and the rules repository supplies the bundled copyright and license notice. | Local UI review against bundled accessibility, interaction and performance rules. |

Vercel's bundled `references/command.md` was compared byte for byte with the [original rules at `434b7f91364665f2f733b310ec54809bf8f37937`](https://github.com/vercel-labs/web-interface-guidelines/blob/434b7f91364665f2f733b310ec54809bf8f37937/command.md). Both copies have SHA-256 `d246b026f4f29b5823a9cc857f9edf3d2507002e055e32040cadeaf3b38e0234`. Reviews read the local copy. Updating the rules is a separate, reviewed change to the pin.

Search and catalog validation run offline with `python3 -B .agents/skills/ui-ux-pro-max/scripts/search.py` and `python3 -B .agents/skills/ui-ux-pro-max/scripts/validate_data.py`. The optional `--persist` and `--preview` flags can write local output. An opened HTML preview may request fonts from `fonts.googleapis.com` and `fonts.gstatic.com`. The installation added no hooks, global settings or product dependencies.

Smoke tests generated a dashboard design system and found three React guidance matches. The catalog validator passed for 12 domains, 23 stacks and `ui-reasoning.csv`. All three Codex links resolve to the matching Claude skill files.

### Go development skills

Installed project-locally on 2026-12-05 from `h0rn3t/golang-skills` at commit `337727e86a39846695fa2ae09a69ec2b0e562740`, Apache-2.0. The source directories are under `skills/`. Project copies live in `.claude/skills/` and Codex discovers them through relative links in `.agents/skills/`. [Pinned source](https://github.com/h0rn3t/golang-skills/tree/337727e86a39846695fa2ae09a69ec2b0e562740/skills) · [License](../../.claude/skills/golang-skills.LICENSE) · [Attribution](../../.claude/skills/golang-skills.NOTICES.md)

| Project skill | Upstream directory | Use in Cedrazeka |
|---|---|---|
| `go-idioms-and-style` | `go-style-core` | Match Go idioms and local style to the module's Go version. |
| `go-error-handling` | `go-error-handling` | Review error propagation, wrapping, and handling at boundaries. |
| `go-concurrency` | `go-concurrency` | Review ownership, shared buffers, cancellation and shutdown. |
| `go-testing` | `go-testing` | Choose regression tests, race coverage and representative benchmarks. |
| `go-code-review` | `go-code-review` | Review changed behavior and the evidence for it before integration. |
| `go-security` | `go-security` | Inspect untrusted inputs, authorization and data isolation. |

The installation includes each selected skill's references and helper files. Local adaptations rename the style skill, resolve links to the selected skills locally and to other upstream material at the pinned revision, and use the project's ordinary tool permissions. The review script reads Git diffs and invokes gofmt, vet and golangci-lint. The error scanner builds a standard-library AST helper in the local cache and reads Go sources. The guides and helpers have no upload destination. Go tool invocations use the repository's normal dependency and toolchain settings.

#### Benchmarking, performance and context

Three project-local adaptations use `samber/cc-skills-golang` at commit `545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf` (MIT, Samuel Berthe). Each includes a reviewed excerpt from the indicated upstream reference. Claude reads the single copy in `.claude/skills/` and Codex follows the corresponding relative symlink in `.agents/skills/`. [Pinned catalogue](https://github.com/samber/cc-skills-golang/tree/545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf/skills) · [MIT notice](../../.claude/skills/samber-cc-skills-golang.LICENSE)

| Local skill | Upstream guide version and excerpt | Cedrazeka use |
|---|---|---|
| [golang-benchmark](../../.claude/skills/golang-benchmark/SKILL.md) | 1.3.2, `references/pprof.md` | Measure paired workloads using the existing fixtures and separate CPU, acknowledgement latency and delivery. |
| [golang-performance](../../.claude/skills/golang-performance/SKILL.md) | 1.3.2, `references/memory.md` | Investigate measured allocation, retention, caching and broker round-trip costs while checking ordering and ownership. |
| [golang-context](../../.claude/skills/golang-context/SKILL.md) | 1.3.1, `references/cancellation.md` | Carry deadlines and cancellation through requests and storage calls and assign ownership to background operations. |

The existing Go skills cover style, errors, concurrency, tests, security and review. Project skills cover quality gates, CI, backend integration and observability. The selection adds measurement, optimization and context guidance to those routes. The adaptations consist of Markdown with local Go toolchain examples and pinned source links. They use the normal project permissions and require only the existing Go toolchain.

To update, compare the three source guides and their reference excerpts at the new Git revision, review local adaptations against the current benchmark fixtures and module versions, and update the pin and license together. Check that the Claude and Codex paths resolve to the same file for each name.

Validated project discovery with the Codex app server's `skills/list` and Claude Code's initialization command list. Each returned each selected name once. The existing `APIHistory100` benchmark and its heap profile ran locally. Isolated Go examples checked propagation of a canceled parent and ownership of a copied slice.
