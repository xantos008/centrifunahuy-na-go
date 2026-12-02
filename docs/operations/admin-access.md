# Admin HTTP access

The paths below are relative to `admin.handler_prefix`. Enable the admin routes with `admin.enabled`. Set `admin.web_path` or `admin.web_proxy_address` to serve your admin UI. The built-in UI is planned for step 5.5.

With password login, `POST /admin/auth` returns a signed token. Send it in the `Authorization: token <token>` header. Explicit `admin.insecure` mode grants admin access to callers that can reach the listener. OIDC disables password login and requires `admin.insecure` to be off.

| Route | Access |
|---|---|
| `GET /admin/init` | Public. Reports the edition, insecure setting and whether the caller is authenticated. Includes public OIDC settings when OIDC is enabled. |
| `POST /admin/auth` | Public password login when OIDC is off. Throttles failed attempts per client IP. |
| `POST /admin/api` | Requires an authenticated role in secure mode. The server checks commands at dispatch. |
| `/` and static paths | Serve the configured web proxy or files under `admin.web_path`. With neither configured, the handler returns 404. |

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
