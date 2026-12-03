# Process stats and error reporting

## Per-node CPU and memory

Open **Status** in the admin console to see CPU usage and resident memory for each node. A CPU reading of 100% corresponds to one fully used CPU core. A process using several cores can exceed 100%. The console shows resident set size (RSS) in MiB.

The `info` result carries the latest sample for each node in `nodes[].process`. The `cpu` field is a percentage and can be omitted at zero. The `rss` field is measured in bytes. Before the first sample, or if a node cannot collect process metrics, the `process` field is absent and the console shows **Unavailable**. An extension that replaces the node heartbeat data callback also replaces this sample. The open **Status** view fetches fresh readings and node membership four seconds after each request finishes. Select **Refresh** to fetch immediately. [Published wire schema](https://github.com/centrifugal/centrifugo/blob/v6.10.3/internal/apiproto/api.proto#L750-L788)

macOS builds without cgo read the current RSS from the bundled `/bin/ps` during node heartbeats. If the read fails or exceeds 100 milliseconds, the node omits the sample. [macOS ps manual](https://github.com/apple-oss-distributions/adv_cmds/blob/main/ps/ps.1)

## Sentry error reporting

Enable Sentry on each node that should report errors. Set `CEDRAZEKA_SENTRY_DSN` to the project's public DSN and configure the other settings in the file or environment. In Centrifugo compatibility mode the environment variable is `CENTRIFUGO_SENTRY_DSN`. The DSN must use HTTP or HTTPS and end with the numeric project ID. It must include the public key in the URL username and omit the password, query and fragment. The configuration viewer reports whether the DSN is set and hides its value. [Published Sentry settings](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md#sentry-integration)

```json
{
  "sentry": {
    "enabled": true,
    "environment": "staging",
    "sample_rate": 0.25
  }
}
```

Restart the node after changing these settings. Reporting is disabled by default. `sample_rate` defaults to `1` and accepts values from `0` to `1`. A rate of `0` silences reporting. `environment` is optional and accepts up to 64 characters. Use a short deployment label without whitespace, control characters or slashes and avoid the reserved label `None`.

Cedrazeka reports records at `error`, `fatal` and `panic` level that pass the server's local log threshold. The report includes event ID, timestamp, severity, release, the configured environment and source code location when available. It omits the original log message, structured fields and request data. The SDK sends envelopes with authentication for the configured Sentry destination and declines redirects.

Each node buffers up to 64 reports while one is in flight. HTTP requests have a two-second timeout. Reports can be dropped if the receiver fails or the queue fills, while local logging continues. During graceful shutdown the exporter attempts to drain the queue within the server's shutdown budget.
