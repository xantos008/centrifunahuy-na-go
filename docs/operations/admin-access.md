# Admin HTTP access

The paths below are relative to `admin.handler_prefix`. The current login uses the configured admin password. A successful login returns a signed token to send in the `Authorization: token <token>` header. Explicit `admin.insecure` mode grants admin access to callers that can reach the listener.

| Route | Access |
|---|---|
| `/admin/init` | Public. Reports the edition, insecure setting and whether the caller is authenticated. |
| `POST /admin/auth` | Public login. Verifies the configured password and throttles failed attempts per client IP. |
| `POST /admin/api` | Requires an authenticated role in secure mode. The server checks commands at dispatch. |
| `/` and static paths | Serve the configured web proxy or files under `admin.web_path`. With neither configured, the handler returns 404. |

## Command permissions

An admin can invoke any enabled command. Password tokens and explicit insecure mode both select this role. The viewer policy is ready for OIDC role assignment in step 5.2.

| Viewer operations | Methods |
|---|---|
| Inspect channels and the node | `channels`, `info` |
| Read presence and history | `presence`, `presence_stats`, `history` |
| Inspect connections and status when enabled | `connections`, `get_user_status` |
| Inspect maps | `map_read_state`, `map_read_stream`, `map_stats` |

The viewer allowlist applies to each decoded command, including numeric method IDs and requests containing several commands. The first disallowed method ends the request with HTTP 403 before that method runs. This includes RPC, which can run application-defined actions. Secured requests without valid credentials receive HTTP 401. Feature-specific configuration and data validation still apply to permitted reads.

The public PRO contract defines the two roles. Cedrazeka uses HTTP 403 for a denied viewer command. [Admin contract](../architecture/adr/0025-admin-api-contracts.md) · [Phase plan](../plan/phase-5.md)
