# ADR-0038: Bound client metric dimensions at connection registration

- Status: accepted
- Date: 2026-12-03
- Feature IDs: PRO-09.02, PRO-09.04, PRO-39

## Context

The public PRO settings enable channel namespace labels and export selected application labels as `app_*` dimensions. The pinned OSS library already declares the relevant collectors and accepts a namespace resolver. Its client metrics cache reads the same label map that the application uses. Supplying attacker-controlled combinations to that cache can grow process memory and downstream series on every new tuple. The pinned library also omits the channel from successful subscribe timing and resolves the namespace again during inflight subscription cleanup. A routing reload between registration and removal can decrement a different series.

## Decision

Use the extension procedure in ADR-0002 and ADR-0029. Build against the MIT source snapshot in `third_party/centrifuge` at the upstream module version `v0.40.2-0.20261031074606-ae446d43faf0`. The server and the compatibility and snapshot modules use a local Go replacement. The version and base commit stay pinned. [Provenance](../../legal/provenance.md)

The server validates the opt-in key list and supplies a projector through the optional `MetricsConfig.GetClientMetricLabels` callback. The library calls it once when registering an authenticated connection, before combining values or adding the connection and subscriptions to the hub. Projections run under a per-node lock. They preserve up to 16 safe values per configured key and up to 64 nonempty normalized tuples for the lifetime of the process. The fallback tuple preserves the presence of each key and assigns `other` to its nonempty values. The maximum is 80 projected tuples for four keys, including the empty tuple. Existing metric collectors and their caches use the projected tuple. Application consumers keep the original connection labels. [Projector source](../../../internal/pro/metriclabels/projection.go) · [Operator settings](../../operations/connection-metrics.md#client-labels)

Continue using the application’s live channel router as the namespace resolver with the raw-channel cache disabled. Pass the channel into successful timing for ordinary and map subscribe replies. Store the resolved namespace on the hub's inflight subscription entry and use it to remove that entry's gauge. An overwrite preserves the existing entry's namespace, while a newly accepted subscription is counted using the current route. [Namespace rules and coverage](../../operations/namespace-metrics.md)

## Alternatives considered

| Alternative | Reason |
|---|---|
| Enable the upstream collectors with the raw application map | The built-in cache would accumulate unbounded combinations before the scrape. |
| Normalize the application map in the connect handler | CEL authorization, proxy callbacks and inspection use the verified application values. |
| Relabel on scrape or in a Prometheus collector wrapper | Relabeling runs after the upstream caches and metric children have been allocated. |
| Reimplement collectors with public transport and command hooks | These hooks cannot reproduce the timing or accounting of every inherited collector, especially subscription overwrites and cleanup. |

## Consequences

Dashboards and queries can group by stable deployment labels. The export projection collapses unsafe and excess values while preserving connection identity and authorization. The per-node budget survives churn and is rebuilt on restart. Operators still classify and control the chosen values, since syntactically valid text can carry identifiers or secrets.

The local changes are confined to the metrics configuration and cache, subscribe timing and hub gauge bookkeeping. Keep the upstream license and notices, isolate the patches on future syncs and remove them when the relevant hooks and fixes are available in a supported upstream version. The isolated `make library-test` tests the production source against the pinned upstream inventory. [Library test gate](../../testing/baseline-library-tests.md)

For a configuration rollback, clear `prometheus.client_labels` and restart. Clear `prometheus.channel_namespace_resolution` before restarting to return namespace labels to empty values. A source rollback reverts the callback wiring, local library changes and Go replacements in the server, compatibility and snapshot modules together. Rollback requires a server restart and leaves existing samples subject to the metrics backend's retention policy.

The mounted tests verified 68 lifecycle series per family after 69 connections that exhausted the two-key tuple budget, and 17 series per family under 96-client concurrent churn. The tests checked the original JWT labels in CEL and the hub, counter stability, and zero inflight gauges after cleanup. The namespace tests verified subscription removal across routing reloads. [Client labels test](../../../internal/app/client_label_metrics_test.go) · [Namespace test](../../../internal/app/namespace_metrics_test.go)

## Sources

- The pinned public observability guide specifies the opt-in settings, label prefix and empty value semantics. [PRO observability contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/observability_enhancements.md)
- The pinned library declares config extension points, collector caching and subscription lifecycle bookkeeping. [Metrics config](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/config.go) · [Metrics](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/metrics.go) · [Hub](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0e6f34619e42c11935340257669a7/hub.go)
