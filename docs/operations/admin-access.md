# Admin HTTP access

The paths below are relative to `admin.handler_prefix`. Enable the admin routes with `admin.enabled`. The default serves the embedded Cedrazeka console. Set `admin.web_path` to serve a custom build or `admin.web_proxy_address` to proxy a running frontend.

With password login, `POST /admin/auth` returns a signed token. Send it in the `Authorization: token <token>` header. Explicit `admin.insecure` mode grants admin access to callers that can reach the listener. OIDC disables password login and requires `admin.insecure` to be off.

| Route | Access |
|---|---|
| `GET /admin/init` | Public. Reports the edition, insecure setting and whether the caller is authenticated. Includes a configured public instance name and public OIDC settings when applicable. |
| `POST /admin/auth` | Public password login when OIDC is off. Throttles failed attempts per client IP. |
| `POST /admin/api` | Requires an authenticated role in secure mode. The server checks commands at dispatch. |
| `GET /admin/x/v1/audit/export` | Admin role. Requires durable audit storage. |
| `POST /admin/trace` | Admin role. A trace-specific API key is also accepted. |
| `GET /admin/x/v1/inspect` | Authenticated viewer or admin. |
| `/` and static paths | Serve the configured web proxy, custom files or the embedded console, in that order. |

See the [configuration, snapshot and live connection routes](admin-snapshots.md) for role permissions, storage settings and paginated exports.

See the [console, inspector and trace guide](admin-tracing.md) for role-specific views, live streams and capacity limits.

## Command permissions

An admin can invoke any enabled command. Password tokens and explicit insecure mode both select this role. OIDC derives the role from verified token claims.

| Viewer operations | Methods |
|---|---|
| Inspect channels and the node | `channels`, `info` |
| Read presence and history | `presence`, `presence_stats`, `history` |
| Inspect connections and status when enabled | `connections`, `get_user_status` |
| Inspect maps | `map_read_state`, `map_read_stream`, `map_stats` |

The viewer allowlist applies to each decoded command, including numeric method IDs and requests containing several commands. The first disallowed method ends the request with HTTP 403 before that method runs. This includes RPC, which can run application-defined actions. Secured requests without valid credentials receive HTTP 401. Feature-specific configuration and data validation still apply to permitted reads.

The public PRO contract defines the two roles. Cedrazeka uses HTTP 403 for a denied viewer command. [Admin contract](../architecture/adr/0025-admin-api-contracts.md) · [Phase plan](../plan/phase-5.md)

## Configure OIDC

This example uses a public browser client registered with the identity provider. Register the `redirect_uri` exactly as used by the UI and enable the Authorization Code flow with S256 PKCE.

```json
{
  "admin": {
    "enabled": true,
    "handler_prefix": "/ops",
    "oidc": {
      "enabled": true,
      "display_name": "Company sign-in",
      "issuer": "https://id.example.com/realms/staff",
      "client_id": "cedrazeka-admin",
      "redirect_uri": "https://realtime.example.com/ops/",
      "extra_scopes": ["groups"],
      "access_cel": "'realtime-users' in claims.groups",
      "roles": [
        {"role": "admin", "cel": "'realtime-operators' in claims.groups"}
      ],
      "default_role": "viewer"
    }
  }
}
```

`display_name`, `issuer`, `client_id`, `redirect_uri`, and `access_cel` are required. Use HTTPS for the issuer and redirect URI. For local development, the issuer and browser-mode redirect may use loopback HTTP. A server-side flow always uses an HTTPS callback. The `openid` scope is always requested. `extra_scopes` accepts up to 32 entries of 1–128 bytes each. A browser access token must be a signed JWT with an audience matching `admin.oidc.audience` or, when omitted, `admin.oidc.client_id`. Configure the provider to include the claims used by your CEL rules in the access token for a browser client or the ID token for a server-side client.

An allowed user receives the union of roles matched by up to 32 CEL rules. If both roles match, the user has admin access. When rules exist but none matches, `default_role` applies and defaults to `viewer`. With an empty rule list, every user allowed by `access_cel` is an admin.

With environment configuration, use the normal `CEDRAZEKA_ADMIN_OIDC_` prefix or `CENTRIFUGO_ADMIN_OIDC_` in compatibility mode. For example, set `CEDRAZEKA_ADMIN_OIDC_EXTRA_SCOPES` to `groups profile` and `CEDRAZEKA_ADMIN_OIDC_ROLES` to the JSON role array.

### Browser login for a custom UI

1. Read `GET /admin/init`. The `oidc` object gives the UI `display_name`, `issuer`, `client_id`, `audience`, `redirect_uri`, `scopes`, and `server_side`.
2. With `server_side` false, use a standard browser OIDC client to discover the provider from `issuer`, start Authorization Code with S256 PKCE, and handle the registered redirect. The client tracks and verifies the login state and nonce.
3. Send `Authorization: Bearer <access-token>` on every authenticated admin request. Cedrazeka checks the JWT and evaluates access and role rules on each request. To display the assigned role, read `GET /admin/x/v1/oidc/session` with that header. Clear the browser client's token state on logout. If the provider issues ID and access JWTs with the same audience, configure a distinct admin API audience or require a provider-issued access-token claim in `access_cel` so only tokens intended for the API qualify.

### Server-side login for a custom UI

Register a confidential client enabled for the Authorization Code flow with S256 PKCE. Set `admin.oidc.client_secret` to the provider credential and `admin.secret` to a secret of at least 32 characters. Register the exact HTTPS callback at `/admin/oidc/callback` under the admin handler prefix. For the example above, set `admin.oidc.redirect_uri` to `https://realtime.example.com/ops/admin/oidc/callback`. The configuration's `client_id` is the required ID token audience for this flow.

| Route | UI behavior |
|---|---|
| `GET /admin/x/v1/oidc/login` | Navigate the browser to this route when `server_side` is true in the init response. The backend sets a short-lived login cookie and redirects to the provider. |
| `GET /admin/oidc/callback` | The provider redirects the browser here. Cedrazeka verifies the login state, exchanges the code with the PKCE verifier, checks the ID token and nonce, and sets the session cookie before returning the browser to the UI. |
| `GET /admin/x/v1/oidc/session` | Read `role` and `csrf_token` from the JSON response when the browser has a valid session. |
| `POST /admin/api` | Send `X-CSRF-Token` with the session's CSRF value on every cookie-authenticated command request, including reads. |
| `POST /admin/x/v1/oidc/logout` | Send `X-CSRF-Token` to clear the browser's Cedrazeka session cookie. The provider's own login session is managed by the provider. |

Use the same `admin.secret` and OIDC settings on nodes serving one admin origin. Each node verifies the signed ID token and derives permissions locally. Logging out removes the browser cookie. A previously copied stateless cookie can authenticate until expiry. Rotating `admin.secret` on all nodes invalidates existing cookies.

The login is bound to the browser that started it and expires after five minutes. The session cookie is host-only and encrypted, with `Secure`, `HttpOnly`, and `SameSite=Lax`. Its size is limited to 4 KiB, so scope the claims returned in the ID token to this application. The session expires after eight hours or at ID token expiry, whichever comes first. Start a fresh authorization code login to renew the session. Cedrazeka retains no refresh token.

Cedrazeka can start while the provider is unavailable. A server-side login that cannot discover the provider returns HTTP 503. Start a new login after recovery to retry discovery.

## Audit log

Set `admin.audit.log.enabled` to `true` and restart the server. Each login attempt and each administrative change emits an info-level process record with `component=admin_audit`, even at `log.level=error` or `none`. For example, a viewer attempting to publish produces `action=api.publish`, `role=viewer`, the target channel, and `result=denied`. An executor error produces `result=error` even when the legacy API returns HTTP 200. Successful changes produce `result=ok`. Ordinary inspection and server HTTP/gRPC API calls are outside this stream.

Password tokens identify the shared actor `admin`. OIDC records the verified subject. Anonymous attempts have role `anonymous`, and explicit insecure access has `auth=insecure`. In the public PKCE flow, have the UI call `GET /admin/x/v1/oidc/session` after the exchange. Each such call records the result of presenting the bearer token. The token exchange takes place at the identity provider. The confidential flow records the callback outcome and server-side logout.

The `ip` field comes from the socket peer. When a reverse proxy terminates the connection this is the proxy's address. The server generates `X-Request-ID` for the HTTP response and includes it as `request_id` in all events for that request. Targets come from the command's channel, user and client selectors. Bulk operations record up to 16 identifiers and the total count, and fleet-wide operations record `all_users`. Excessively long identifiers and identifiers with control characters appear as SHA-256 fingerprints. Credentials, payloads, token IDs, free-form filters and RPC parameters are excluded. Restrict access to process logs and exports because actor, IP and target fields can identify people.

### Durable storage and retention

To keep a PostgreSQL copy, enable `admin.audit.postgresql.enabled` together with `admin.audit.log.enabled`, `database.enabled` and the shared `database.postgresql.dsn`. These settings take effect on restart. Provision storage before enabling the copy.

1. As a cluster administrator, create the group role once with `CREATE ROLE cedrazeka_audit_service NOLOGIN`.
2. Apply the migration in the feature database as a dedicated schema owner. Grant the group role to the application's database login with `GRANT cedrazeka_audit_service TO your_application_login`. Use a login that has no ownership or elevated role in the audit schema. Its other feature grants can remain in their own schemas. [Audit schema and grants](../../internal/adminaudit/postgres_schema.sql)
3. Schedule retention as the schema owner using your database scheduler. For a 90-day policy, run the following statement. Without a scheduled retention policy rows accumulate until the database owner removes them.

```sql
DELETE FROM cedrazeka_audit.events
WHERE scope = 'default' AND event_time < now() - interval '90 days';
```

The service can append and read the deployment's audit events. The database enforces restrictions on direct inserts, edits, deletions and truncation by the service role. Each action goes to the process log first. A failed PostgreSQL append leaves the administrative result intact and emits an error with `component=admin_audit_sink` and the request ID. Appends share a two-second budget per request and resume on subsequent requests. A gap during an outage can be investigated in the process log. There is no automatic replay.

### Export

An admin can read `GET /admin/x/v1/audit/export` under the configured prefix when durable storage is enabled. The endpoint returns HTTP 401 for a missing identity, 403 for a viewer, 400 for invalid parameters and 503 when the store cannot serve the query. Export attempts also produce audit records.

Use `actor` and `action` for exact matches. `limit` defaults to 100 and accepts 1–500. Rows are ordered by ascending ID. For example, `GET /admin/x/v1/audit/export?action=api.publish&limit=100` returns `events` and an inclusive upper ID named `through`. When the response includes `next_after`, keep the filters and `through` and send `after=<next_after>` for the next page. Holding `through` fixed excludes later events, including the export's own audit record. Retention can remove expired rows between requests.
