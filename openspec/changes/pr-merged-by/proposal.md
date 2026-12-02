## Why

The PR counters say how many PRs were merged per repo, not who merged them, so "who merges the Renovate PRs, and who leaves them piling up" cannot be answered from the metrics ([#147](https://github.com/gjed/github-activity-exporter/issues/147)). `github.pr.author` does not help: for Renovate PRs the author is always the bot.

## What Changes

- Add attribute `github.pr.merged_by`, the login of the user who merged the PR, to `github.pr.merged`. It is opt-in, set by the new boolean `collection.pr_merged_by` (top level default, per-target override, off by default), exactly like `collection.pr_author`.
- Fetch `mergedBy { login }` with the existing PR query; no extra request.
- Document the cardinality: one series per merger per repo, multiplied by the authors when `collection.pr_author` is on.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `pr-collection`: `github.pr.merged` carries `github.pr.merged_by` when `collection.pr_merged_by` is set; the setting itself.

## Impact

- `registry/attributes.yaml`, `registry/signals.yaml`, `internal/semconv` (generated), `internal/config/config.go`, `internal/collector/pr.go`, `cmd/github-activity-exporter/main.go`, tests, `docs/metrics.md`, `docs/configuration.md`, the chart README.
- Cardinality grows only with `collection.pr_merged_by: true`. Off by default, so no change for existing deployments; the generated dashboards are unchanged.
