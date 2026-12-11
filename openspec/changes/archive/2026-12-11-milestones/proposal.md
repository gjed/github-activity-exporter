# Milestone progress gauges

## Why

Teams that plan releases with milestones see burn-down and overdue dates only on each repo's milestone page. xrstf/github_exporter exports milestone progress; this exporter does not ([#183](https://github.com/gjed/github-activity-exporter/issues/183)).

## What Changes

- Add the opt-in boolean `collection.milestones` (top-level default, per-target override, off by default), like `collection.dependabot_alerts` and `collection.repo_metadata`.
- With it on, a new collector reads the open milestones of each repo, and the milestones closed in the last 30 days, through the batched GraphQL query (`runRepoBatch`, `graphql_batch_size` repos per request), and records these gauges, all with `exporter.target`, `vcs.owner.name` and `vcs.repository.name`:
  - `github.milestone.items` `{item}` with `github.milestone.number`, `github.milestone.title`, `github.milestone.item.kind` (`issue`, `pull_request`) and `github.milestone.item.state` (`open`, `closed`, and `merged` for pull requests).
  - `github.milestone.due` `s`: the due date as Unix seconds, recorded only for a milestone that has one, with `github.milestone.number` and `github.milestone.title`.
- A "Milestones" row on the KPI dashboard: progress per milestone (closed and merged items against all items) and the overdue milestones (past due with open items).
- With it off, nothing changes: no query reads a milestone and no `github.milestone.*` series exists.
- Document the metrics, the cardinality and the cost per cycle in `docs/` and the chart README.

## Capabilities

### New Capabilities

- `milestone-collection`: the `collection.milestones` setting, the two gauges, the 30-day window, the series lifecycle, the failure isolation and the dashboard row.

### Modified Capabilities

None. The permission check is unchanged: milestones and their issue and pull request counts need Issues read and Pull requests read, which every target already requires.

## Impact

- `registry/attributes.yaml`, `registry/signals.yaml`, `registry/traces.yaml` (collector value), `internal/semconv` (generated), `internal/config/config.go`, `internal/collector` (new collector, `Runner`), `cmd/github-activity-exporter/main.go`, `templates/grafana/dashboard.json.j2` and `dashboards/github-activity.json` (generated), tests (unit, integration live-check, e2e mock), `docs/`, the chart README.
- Existing deployments are unchanged until they set `collection.milestones: true`. With it on, a target adds one batched query per `graphql_batch_size` repos per cycle, plus one more for the repos that closed a milestone in the last 30 days, 1 point each.
- Out of scope: per-item series ([#184](https://github.com/gjed/github-activity-exporter/issues/184)) and any change to an existing metric.
