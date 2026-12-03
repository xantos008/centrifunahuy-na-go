# Admin console, inspector and live traces

Enable `admin.enabled` and open the admin handler prefix, including its trailing slash. The embedded console uses relative URLs on the admin listener. Set `admin.instance_name` to a public environment name such as `staging-eu` to distinguish deployments before signing in. The console uses the existing password, OIDC or explicit insecure configuration. For browser OIDC, register the console home URL as the callback. Server-side OIDC uses the configured `/admin/oidc/callback`. [Login and role settings](admin-access.md)

## Build the console

The Go binary embeds the checked-in assets from `web/admin/dist`. After editing the frontend, run the following in `web/admin` with Bun 1.4.4, then rebuild the Go binary. The generated license file is part of the embedded distribution.

```sh
bun install --frozen-lockfile
bun --bun run check
bun --bun run build
```

## Inspect a user or channel

An authenticated viewer or admin can request `GET /admin/x/v1/inspect?type=channel&entity=chat`. URL-encode the entity. A channel response contains its resolved namespace, matched pattern, redacted effective options, and any enabled presence, history and map summaries. A user lookup can include cluster connection IDs and transports, online/active timestamps, and block state with its storage backend. Connection coverage includes the responding nodes and indicates truncation after 100 rows. A failed data source sets `partial`. Push device counts depend on the later push platform. Operator actions go through the audited admin command dispatcher. When connection inspection and token revocation are enabled, an admin can look up the verified token ID for one selected connection through `GET /admin/x/v1/inspect/connection-token?user=…&node=…&client=…`. A missing connection or verified ID returns 404. The lookup response is not cached; the confirmed mutation uses the existing `revoke_token` command.

The status view reads node information from the admin `info` command. The metrics interval comes from `node.info_metrics_aggregate_interval`; rates use the counter change over that interval. Gauges represent the latest sample. Licensing data is outside the Cedrazeka product scope.

## Stream and download a trace

An admin can open a user or channel trace with `POST /admin/trace`. The path follows `admin.handler_prefix`. Use an existing admin session, the password login token in the `Authorization` header, or a separately configured `admin.api_key` in the `X-API-Key` header. The key authenticates only this route. Cookie sessions also require their CSRF header. Viewers receive HTTP 403. With audit enabled, trace starts and denials are recorded.

For example, with `admin.handler_prefix` set to `/ops` and the admin API key supplied in the local environment, this command saves up to 100 outgoing publication frames over one minute.

```sh
curl --fail --no-buffer -X POST http://127.0.0.1:8000/ops/admin/trace \
  -H "X-API-Key: ${CEDRAZEKA_ADMIN_API_KEY}" \
  -d '{"type":"channel","entity":"chat","filter":"event.type == \"push_publication\"","limit":100,"duration_seconds":60}' \
  -o chat.ndjson
```

The response contains one JSON object per line. Each record identifies its node, connection, user, channel, frame type, direction and time as applicable. Incoming records describe processed commands and can include a command ID and numeric reply error code. Outgoing records describe writes to individual connections. A publication delivered to three subscribers can produce three records. The projection omits opaque application payloads, tokens, subscription data, headers and error messages before buffering or forwarding. An operator can still see user and channel identifiers. The trace is an observation of live traffic, with no replay.

Optional Cedrazeka fields are `filter` (boolean CEL over the redacted `event`), `sample_every` (keep the first and then every Nth match, 1–1,000), `limit` (up to 100,000 retained events), and `duration_seconds` (up to 3,600). Omitted limits keep the stream open until the caller closes it, access expires, or the server shuts down. Filter variables include `event.type`, `direction`, `channel`, `user`, `client`, `node`, `id`, `code` and `time`, each accessed through `event`. Expressions are limited to 4,096 bytes, 1,000 cost units and a 10 ms evaluation budget per frame. A failed evaluation drops that frame for that reader.

## Capacity and cluster coverage

Enable the admin feature on each participating node. A node accepts up to 32 simultaneous trace subscriptions, including remote subscriptions. Each queue holds 64 frame projections. A full queue drops the newest matching copy; clients continue processing. The default metric prefix gives `cedrazeka_admin_trace_dropped_total`. Both this counter and `cedrazeka_admin_trace_incomplete_polls_total` have no user or channel labels.

The serving node registers the selector with peers before opening the response and polls every 250 ms, with a one-second survey timeout. Available peer responses are retained during a partial poll. A closed stream releases its peers; a lost requester stops renewing its leases, which expire after four seconds and are checked once per second. Events from an absent, overloaded or newly discovered peer can be missing. Check the incomplete-poll counter when investigating gaps. Cluster arrival order can differ from the frame timestamps. The server rechecks stream credentials every ten seconds and bounds a blocked network write to five seconds.
