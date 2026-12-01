# ADR-0036 · Connection selection and user status

Accepted for phase 4.5, 2026-12-01.

## Decision

The authenticated server API passes mutation selectors to the pinned library's cluster controller. Each node applies the selector to its live local clients. Connection inspection uses a separate read-only survey over the same nodes, with a fast path for a single user. The survey returns the public API's connection records. Only token identifiers and issuance times enter the records. Per-node work, result sizes and concurrent inspections have limits. A failed survey fails the entire request.

A Redis-backed service owns per-user activity and expiring last-online timestamps. Client RPC derives its user from the live connection. Server API requests supply explicit user lists. Online renewal runs outside the connection handshake. These operations are independent of channel presence.

The owner selected `connections.enabled` with a false default so existing OSS clients continue to see the documented HTTP 404 and gRPC Unimplemented for an unavailable route. The gate applies to HTTP, gRPC, batch and legacy calls.

## Rollout and rollback

Upgrade all serving nodes before using fleet-wide operations. An older node can ignore a label selector or lack the connections survey. Disable user status and stop calling these methods before rolling back. Removing the service lets Redis records expire according to their configured retention.

The public compatibility routes retain their pinned request and response types. Admin pagination and export belong to EXT-12. See the [phase plan](../../plan/phase-4.md) and [source register](../../research/source-register.md).
