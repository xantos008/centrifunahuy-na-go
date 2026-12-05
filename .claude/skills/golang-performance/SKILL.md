---
name: golang-performance
description: Optimize a measured Go bottleneck in Cedrazeka brokers, queues, transports or codecs while preserving ordering, ownership and delivery semantics.
license: MIT
---

# Optimize a measured Go bottleneck

Start from a representative workload and a profile captured with [golang-benchmark](../golang-benchmark/SKILL.md). Record the baseline revision and the resource under pressure. Measure server and broker CPU separately. When CPU profiles explain little of a slow request, examine broker round trips, blocking or queue delay.

| Observation | Experiment | Correctness check |
|---|---|---|
| Many short-lived allocations in encoding or command preparation | Preallocate a bounded slice or reuse storage within one synchronous operation | Establish when the writer releases each buffer before reusing it |
| Repeated broker round trips dominate a broadcast | Group a bounded number of destinations and account for encoded request bytes | Preserve per-channel order and result indexes, and test partial writes and lost replies |
| A small retained value holds a large input buffer | Copy the retained portion at the ownership boundary | Check heap retention as well as added allocation cost |

### Caching

Include the namespace, channel and any tenant-specific input in the cache key when they affect the result. Bound cache memory, verify invalidation, and compare hot and cold paths. Coordinate shared ownership and shutdown using [go-concurrency](../go-concurrency/SKILL.md).

Change one cost at a time. Repeat the original workload, measure a neighboring control such as publishing without history, and report any CPU, latency or memory trade-off. The [Phase 7 results](../../../docs/plan/phase-7.md#bounded-standalone-redis-broadcast) show how Cedrazeka records these comparisons.

The snippet below assumes the input has at least 16 bytes.

### Slice reslicing retains the entire backing array

A small reslice of a large slice keeps the entire original array in memory:

```go
// The view shares the input backing array.
func getHeaderView(data []byte) []byte { return data[:16] }

// The caller can retain this copy after releasing the input.
func copyHeader(data []byte) []byte {
    header := make([]byte, 16)
    copy(header, data[:16])
    return header
}
```

[Upstream guide](https://github.com/samber/cc-skills-golang/tree/545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf/skills/golang-performance) · [MIT license](../samber-cc-skills-golang.LICENSE)
