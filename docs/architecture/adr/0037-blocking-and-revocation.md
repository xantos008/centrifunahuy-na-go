# ADR-0037 · User blocking and token revocation

Accepted 2026-12-01 for step 4.6.

Each feature is enabled independently. Selecting Redis or the shared PostgreSQL database also enables the corresponding feature. The owner chose an off default to preserve the OSS method surface and requires a nonempty invalidation subject on all transports.

Check the authenticated identity against a local rule table on admission and refresh. Check live connections again after registration and on periodic liveness ticks. A blocked user is disconnected, a revoked connection token expires the connection, and a revoked subscription token expires only its subscription. Issuance cutoffs apply strictly before the threshold. Channel and connection token domains have independent cutoffs.

The cluster controller distributes changes to known nodes via acknowledged surveys. Memory-only replicas exchange versioned rules to reconcile after discovery or a missed message. Durable rules use the configured store as their authority. Load the complete working set before serving, reload after durable writes and periodically reconcile. A backend read failure closes local admission for the affected mechanism until a complete reload succeeds. A failed distributed API call can have applied on a subset of nodes. Operators can retry using the same parameters.

The live review worker rechecks local clients missed when its queue filled. A signed JWT with `iat: 0` is subject to the cutoff. Absence of the claim skips only that cutoff check. In memory, peers compare bucket digests and transfer differing pages of up to 32 changes. An unblock marker and the winning version of an overlapping rule suppress stale changes during reconciliation.

Roll out matching settings to every node before accepting mutations. Keep the durable tables and keys when rolling back. Removing enforcement from all servers immediately stops its protection.
