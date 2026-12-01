# ADR-0035 Server tags filters on personal gRPC proxy streams

Accepted by the project owner on 2026-12-01. Feature EXT-19, alongside PRO-25.01.

The pinned Centrifuge library implements server tags filters for broker stream and map subscriptions. A personal gRPC proxy stream writes publications directly to one client. This path bypasses the hub where the library checks the broker filter. The owner selected support for filtering these publications in Cedrazeka, including updates on a running subscription. [Public library direct write API](https://github.com/centrifugal/centrifuge/blob/ae446d43faf0/client_experimental.go) · [Filter contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/server_tags_filter.md)

The adapter owns a filter for each accepted stream. It validates the initial rule before releasing the reader, and retains the state through the lifetime of that subscription. A signed subscription refresh can install or replace the rule. Delivery holds a read lock until a matching publication is queued. A refresh takes the write lock before installing the replacement. A late refresh retains its reference to its original subscription generation. The same rule is supplied to the library for operations that still go through its handlers.

This adds no protocol fields or persistent state. Both gRPC stream directions use the same matcher. An omitted initial rule accepts all publications. Omission on refresh keeps the current rule. To remove an existing rule, resubscribe with a new backend result. Before rolling back to a binary without this extension, move the filter into the backend or end affected streams. [Operator settings](../../operations/publication-hooks.md)
