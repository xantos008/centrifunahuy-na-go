# Cedrazeka repository instructions

Use [CLAUDE.md](CLAUDE.md) for repository workflow and [SPEC.md](SPEC.md) for product requirements. Use the [feature matrix implementation order](docs/compatibility/feature-matrix.md#implementation-order) for current phase numbering and the corresponding phase plan for acceptance criteria.

Project skills are maintained in `.claude/skills` and exposed to Codex through `.agents/skills`. Read the relevant skill before changing a wire contract, test infrastructure, or product subsystem.

For Go changes use `go-idioms-and-style` and `go-error-handling` when writing code, `go-concurrency` for shared state and lifetimes, and `go-testing` for regression coverage. Use `go-security` when inputs, permissions or data boundaries change and `go-code-review` for the final review. Follow the module's declared Go version and the existing project quality gates. For request cancellation and deadlines use `golang-context`. Use `golang-benchmark` to measure a workload and `golang-performance` to optimize a bottleneck identified in those measurements. The [tooling lock](docs/ai/tooling-lock.md#go-development-skills) records the project selections and sources.

## Graphify maintenance

Refresh the local Graphify index after each accepted numbered step and again after the full phase is merged into `main`. Run the Graphify skill's incremental update from the repository root, including changed documentation and removed files. Verify a symbol or documented relationship from the step in the refreshed graph. Record the indexed commit in the local Graphify output and report it in the handoff. Keep generated graphs and caches local.

## Subagents and delegation

GPT-6.2 Astra with high reasoning leads the work. It handles complex analysis, planning, investigation of subtle bugs, and authors new or complex code. It owns integration and final review.

Delegate routine implementation following an established pattern, test execution, and small edits to GPT-6.2 Sol with medium reasoning. Give each subagent a bounded assignment, the relevant files, and acceptance checks. Keep simultaneous edits and test stacks isolated. Have the subagent return changed paths, commands, results, and unexpected observations. Bring unexplained failures back to Astra for diagnosis.

## Local Git and handoff

Local branches, commits and merges are authorized. Check branch ancestry before merging or branching. Use one local integration branch for each numbered phase. Test each substep before committing it on the phase branch or merging it from a local working branch. Keep substep integration local to the phase branch. Each numbered phase reaches `main` through a single PR for the entire phase, opened after all acceptance checks in the phase plan pass. Track phase acceptance criteria separately from local and remote merge status. Close the phase after the complete phase is merged into `main`.

The agent pushes the accepted phase branch, opens its pull request, and shares the PR link and verification results with the user. The user merges the pull request. Confirm the phase is in `origin/main` and synchronize local `main` with `origin/main` before starting the next numbered phase branch. Always branch the next numbered phase from that synchronized `main`. If a later phase branch already descends from an earlier phase branch, preserve its commits and specify the order in which the PRs should reach remote `main`.

Give each proposed or completed commit a descriptive subject, a body explaining behavior and verification, and the exact paths included. Provide a PR title, target and source branches, summary and test results when a change is ready to publish.
