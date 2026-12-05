---
name: golang-context
description: Propagate Go request cancellation and deadlines through HTTP or gRPC handlers, proxies and storage calls, and define ownership of service-lifetime work.
license: MIT
---

# Propagate cancellation in Cedrazeka

Carry the request context from the handler into downstream proxy, database and broker calls that accept it. Derive timeouts from that parent so the earliest deadline wins. The code creating a child context owns its cancel function until it explicitly transfers both to a caller.

For work that must outlive a request, use the service-owned worker or queue and its shutdown context. If cleanup deliberately preserves request values with `context.WithoutCancel`, give it an explicit deadline and an owner that completes or joins it. Use the existing tracing and authorization boundaries for request metadata.

Test a canceled parent while downstream work is blocked, then verify that the call returns and owned workers stop. In tests use the module's supported context facilities and explicit synchronization. See [go-concurrency](../go-concurrency/SKILL.md) for goroutine ownership and [go-testing](../go-testing/SKILL.md) for regression coverage.

### `context.WithTimeout` — relative duration

```go
func (s *UserService) GetUser(ctx context.Context, id string) (*User, error) {
    ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
    defer cancel()

    return s.repo.FindByID(ctx, id)
}
```

[Upstream guide](https://github.com/samber/cc-skills-golang/tree/545e9d9aaf00df6a5ac8ff6c7bb3f977a6621bbf/skills/golang-context) · [MIT license](../samber-cc-skills-golang.LICENSE)
