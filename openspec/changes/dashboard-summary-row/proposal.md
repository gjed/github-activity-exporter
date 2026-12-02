# Proposal

## Why

Every panel of the GitHub Activity dashboard is a time series, so "how many PRs are open now" or "how many PRs were merged in this period" means hovering a graph ([#137](https://github.com/gjed/github-activity-exporter/issues/137)). The first thing people look for in a KPI dashboard is the number.

## What Changes

- Add a Summary row at the top of the GitHub Activity dashboard, ahead of the existing rows, with stat panels that honour `job`, `target`, `org`, `repo` and, where the metric carries `github.pr.author`, `author`.
- Gauge stats show the value at the end of the selected time range: open PRs (not draft), draft PRs, open issues, oldest open PR and oldest open issue age, and open PRs by review status. They reuse the per-instance gauge reduction, so a restart does not double them.
- Counter stats show the total over the selected time range: PRs created, merged, closed and automerged, as `sum(increase(<selector>[$__range]))` instant queries.
- The `panel` and `target` macros gain a stat variant, the `expr` macro a `total` shape; the registry checks stay.
- The e2e dashboard check runs the stat targets as the instant queries Grafana sends, with `$__range` set, and requires data. Existing panels and the other three dashboards are unchanged.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `weaver-schema`: the generated KPI dashboard has a Summary row of stat panels; counter totals use `$__range` instead of `$__rate_interval`.

## Impact

- `templates/grafana/_macros.j2`, `templates/grafana/dashboard.json.j2`, `dashboards/github-activity.json` (generated), `docs/dashboards.md`, e2e `TestDashboardQueries` and `TestDashboardGaugesAcrossInstances`.
- No metric, collector or chart change: the chart already ships `dashboards/github-activity.json`.
- The Summary row adds ten instant queries to the dashboard, each over the selected range.
