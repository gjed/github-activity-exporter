# Per-PR and per-issue series

## Why

The count and oldest-age gauges show that something is stuck but not what: finding the PR or issue takes a hand-written GraphQL query ([#148](https://github.com/gjed/github-activity-exporter/issues/148)). xrstf/github_exporter answers it with one series per item; this exporter does not ([#184](https://github.com/gjed/github-activity-exporter/issues/184)).

## What Changes

- Add the opt-in booleans `collection.pr_items` and `collection.issue_items` (top-level default, per-target override, off by default, independent of each other), like `collection.pr_checks`.
- With `pr_items` on, record one series per open PR with the OTel semantic conventions v1.45.0 per-change gauges, all with `vcs.change.id`, `vcs.change.title`, `vcs.ref.head.name`, `vcs.repository.url.full`, `vcs.repository.name`, `vcs.owner.name` and `exporter.target`, and `github.pr.author` when `collection.pr_author` is on:
  - `vcs.change.duration` `s`: how long the PR has been open, with `vcs.change.state` (`open`, `wip`).
  - `vcs.change.time_to_approval` `s`: creation to the first approving review, for an open PR that has one.
  - `vcs.change.time_to_merge` `s`: creation to merge, for each PR merged in the last 30 days.
    The open scan adds `title` and the first approving review to its existing query, so there is no extra request; the event scan adds `title`.
- With `issue_items` on, record `github.issue.open.duration` `s` per open issue with `github.issue.number`, `github.issue.title`, `vcs.repository.url.full`, the repo attributes and `exporter.target`. It pages every open issue, 100 per request, one more request per 100 open issues per repo per cycle.
- Titles are exported with the switches; there is no separate switch. Titles of private repos reach the metrics backend.
- An item's series exist while it is open, and for `time_to_merge` for 30 days after the merge, then end. A title edit starts a new series.
- Add `export.cardinality_limit` (default 2000, the SDK default): the per-instrument limit on series, counted across all targets, past which the SDK folds the rest into `otel.metric.overflow="true"`.
- An "Oldest open PRs" table on the PR dashboard and an "Oldest open issues" table on the KPI dashboard, each row linking to the PR or issue.
- Document the series, the cardinality limit and the cost per cycle in `docs/` and the chart README.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `pr-collection`: the `collection.pr_items` setting, the three per-change gauges, the open and event scan queries, the 30-day retention of `vcs.change.time_to_merge`, the series lifecycle.
- `issue-collection`: the `collection.issue_items` setting, `github.issue.open.duration`, the open issue listing and its cost.
- `metric-export`: the `export.cardinality_limit` setting.
- `weaver-schema`: the "Oldest open PRs" and "Oldest open issues" tables, and the vcs attributes the per-change gauges add to the registry.

## Impact

- `registry/attributes.yaml`, `registry/signals.yaml`, `internal/semconv` (generated), `internal/config/config.go`, `internal/collector` (`pr.go`, `issue.go`, fixtures), `internal/exporter/provider.go`, `cmd/github-activity-exporter/main.go`, `templates/grafana/prs.json.j2`, `templates/grafana/dashboard.json.j2` and `dashboards/*.json` (generated), tests (unit, integration live-check, e2e mock), `docs/`, the chart README.
- Existing deployments are unchanged until they set a switch. With `pr_items` on, no request is added, the open and event scan queries ask for `title` (and the first approving review in the open scan), and a page of 100 open PRs costs one point more. With `issue_items` on, a target adds one request per 100 open issues per repo per cycle.
- Out of scope: labels on the item series, a separate switch for titles, any change to an existing metric.
