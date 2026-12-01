## Why

The GitHub Activity dashboard has no way to select PRs by author, so Renovate PRs cannot be isolated ([#132](https://github.com/gjed/github-activity-exporter/issues/132)). `github.pr.author` exists only on three histograms, never on the PR counters and gauge. Renovate's dependency-PR flow also has no dedicated view, and the dashboards do not link to each other.

## What Changes

- Add `github.pr.author` (opt-in, `collection.pr_author`) to `github.pr.count`, `github.pr.created`, `github.pr.merged`, `github.pr.closed` and `github.pr.automerged`. The setting keeps its name and default; it now covers counters and the open PR gauge too.
- Add an `author` variable to the GitHub Activity dashboard; every PR panel of a metric with the attribute honours it.
- Add a Renovate dashboard: the Renovate bot's PR flow and the Dependency Dashboard queue. The bot is the dashboard variable `bot` (default `renovate`, settable from the chart). The `renovate.*` row leaves the GitHub Activity dashboard, which breaks bookmarks to those panels.
- Add a PR dashboard: PR flow, size, close duration and automerge ratio by author and by repo.
- Link all four dashboards to each other (links bar, time range and same-named variables carried over).
- Add chart values for the two new dashboards, update docs and the e2e dashboard check.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `pr-collection`: `github.pr.author` also carried by the PR counters and the open PR gauge when `collection.pr_author` is set.
- `weaver-schema`: four generated dashboards instead of two, the `author` variable, the Renovate and PR dashboards, cross-links.
- `helm-chart`: ConfigMaps and values for the Renovate and PR dashboards, `dashboard.renovate.bot`.

## Impact

- `registry/signals.yaml`, `registry/attributes.yaml`, `internal/collector/pr.go`, `templates/grafana/*`, `dashboards/*.json` (generated), `charts/` dashboard templates, values and README, `docs/dashboards.md`, `docs/metrics.md`, `docs/configuration.md`, e2e `TestDashboardQueries`.
- Cardinality: one extra series per distinct author per repo per counter, and per state and label on `github.pr.count`, only with `collection.pr_author: true`. Off by default, so no change for existing deployments.
- The `renovate.*` row of the GitHub Activity dashboard moves to the Renovate dashboard (a layout change, not a metric change).
