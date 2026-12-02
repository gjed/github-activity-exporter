# Design

## Context

`templates/grafana/_macros.j2` builds every query (`expr`) and panel (`panel`, `target`). `panel` renders a 12x8 time series, `target` a range query. Gauges render `<shape> by (...) (max by (<identity>) (last_over_time(<selector>[$__rate_interval])))`, counters `rate(...[$__rate_interval])`. The e2e runner (`tests/e2e/dashboard_test.go`) rejects any range selector other than `[$__rate_interval]` and runs every target as an instant query.

## Goals / Non-Goals

**Goals:**

- Exact numbers for the selected variables and time range at the top of the KPI dashboard.
- One macro set for time series and stat panels, with the registry checks kept: unknown metric, undeclared label, wrong Prometheus type.

**Non-Goals:**

- Stat panels on the Renovate, PR or exporter dashboards.
- Thresholds, colours or links on the stats.
- Changing the existing time series panels or the per-instance reduction.

## Decisions

### D1. `type` and `w` arguments on `panel`, an `instant` argument on `target`, no parallel macros

`panel(st, title, description, unit, type="timeseries", w=0)`: `type="stat"` renders a stat panel, 4 high, `w` wide (default 4), reducing with `lastNotNull`, `interval` still `$min_step`. A time series is 12x8 as before. The grid cursor advances by the panel's width and wraps at 24, which is the old 0/12 toggle for time series. `target(..., instant=true)` renders `"instant": true, "range": false`; range targets render as before, so no other generated panel changes.

### D2. `total` shape: `sum by (...) (increase(<selector>[$__range]))`

A counter-only shape checked with `dashboard_wrong_prometheus_type` like `rate`, with the same `by` and `matchers` handling, so `dashboard_label_not_on_metric` still rejects an author filter on a metric without the label. `$__range` is the one window other than `$__rate_interval`.

### D3. "Current" is the value at the end of the selected range

A gauge stat is an instant query evaluated at the range end, over `[$__rate_interval]` like the time series, reduced with `lastNotNull`. A separate "now" query that ignores the range would disagree with the graphs below it when the range ends in the past, and the common case (range ending now) gives the same number. The description of every gauge stat says so.

### D4. Do not round `increase()`; show no decimals and say it is extrapolated

`increase()` extrapolates to the range edges, so a total can differ from the exact count by a fraction of the events of an interval or two. `round()` in the query would hide that and turn into a wrong integer whenever the error exceeds 0.5, and it would diverge from what the e2e measures. The stat panel keeps the raw value, displays it with no decimals (`"decimals": 0`, count units only) and its description states the extrapolation.

### D5. The row sums the selected targets

Stats aggregate over `$target`, `$org`, `$repo` and `$author` (counters and counts with `sum`, ages with `max`). Repeating the row per target needs a repeat variable with panel repetition, makes the row's height depend on the selection, and the dashboard's other panels already show breakdowns by repo. Select one target in the variable to see its numbers.

### D6. Open PRs exclude drafts

`github.pr.count` counts a draft PR under `draft`, not `open` (`github.pr.state` is one of the two). The panels are "Open PRs (not draft)" and "Draft PRs", the same split as the existing Open PRs by state panel, and both read the label-less series (`github.pr.label=""`) so labelled series do not count a PR twice.

### D7. e2e runs stat targets with `$__range` as the e2e window

`$__range` is substituted with the dashboard's default `now-24h` divided by `timeScale`, which covers a whole e2e run. `checkPanelTarget` accepts `[$__range]` only on an instant target and requires every stat panel's targets to be instant. Stat targets are collected with the rest, must return data, and the KPI dashboard must have some. `TestDashboardGaugesAcrossInstances` already takes every `last_over_time` target, so the gauge stats are compared with the larger single-instance value, and it now requires at least one stat target among them. A new check compares the counter stats with the events the mock recorded.

## Risks / Trade-offs

- The counter totals count events the exporter has counted: an event the mock recorded in the last cycle is not counted yet, so the e2e check bounds the total instead of comparing it to an exact number.
- The first push of a counter series is not part of an `increase()`. A series created by an author's first event after the repo's first cycle starts at its own value (see the existing note on `collection.pr_author`), so that event is missed in the total as it is in `rate()`.
