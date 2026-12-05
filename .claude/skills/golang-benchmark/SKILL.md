---
name: golang-benchmark
description: Measure Go performance in Cedrazeka, design paired benchmarks, select pprof profiles and interpret CPU, latency and allocation results.
license: MIT
---

# Measure Go performance

Choose the unit the user experiences. For a broadcast, report the request acknowledgement time and the number of successful destinations. For WebSocket delivery, match each publication to the receiving subscriber. Record payload size, history settings, subscribers, server and broker versions, and the offered rate. The [benchmark catalogue](../../../misc/benchmarking/readme.md) contains the project fixtures and reproduction commands.

For a Go microbenchmark, run only the operation of interest and collect allocation counts. This example measures the existing 100-publication history codec from the server module root.

```sh
go test ./internal/api -run '^$' -bench '^BenchmarkJSONCodecs$/^APIHistory100$' -benchmem -count=6
```

Alternate baseline and candidate runs on the same host with the same Go version, CPU settings and fixtures. Keep the raw samples, including neutral or slower runs. For fixed-rate tests, verify errors, drops and completed work before comparing per-block CPU and latency ratios. When using published PRO results, report each implementation relative to its own OSS control.

For diagnosis, collect a separate CPU or heap profile. Put both the test executable and the profile in a temporary directory. This example shows which calls contribute the most allocated bytes.

```sh
profile_dir=$(mktemp -d)
go test ./internal/api -run '^$' -bench '^BenchmarkJSONCodecs$/^APIHistory100$' \
  -o "$profile_dir/api.test" -memprofile "$profile_dir/heap.prof"
go tool pprof -top -alloc_space "$profile_dir/api.test" "$profile_dir/heap.prof"
```

For on-CPU time, use `-cpuprofile` and inspect the profile with `go tool pprof -top` and `-top -cum`. Use the [performance skill](../golang-performance/SKILL.md) once a profile identifies a candidate change.

### Choosing between inuse_space and alloc_space

- **alloc_space** is cumulative since program start — it includes objects already freed by GC
- **inuse_space** is a point-in-time snapshot — only currently live objects
- Use `alloc_space` to find allocation hot spots for optimization. Use `inuse_space` to debug memory leaks.

[Upstream guide](https://github.com/samber/cc-skills-golang/tree/545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf/skills/golang-benchmark) · [MIT license](../samber-cc-skills-golang.LICENSE)
