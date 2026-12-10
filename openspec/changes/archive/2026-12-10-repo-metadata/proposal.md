# Repository metadata gauges

## Why

Repo size, language mix and the reach of public repos sit on GitHub's repo pages, not next to the PR and issue activity the exporter already records. xrstf/github_exporter exports them; this exporter does not ([#182](https://github.com/gjed/github-activity-exporter/issues/182)).

## What Changes

- Add the opt-in boolean `collection.repo_metadata` (top-level default, per-target override, off by default), like `collection.dependabot_alerts`.
- With it on, a new collector reads each repo's metadata through the batched GraphQL query (`runRepoBatch`, `graphql_batch_size` repos per request) and records these gauges, all with `exporter.target`, `vcs.owner.name` and `vcs.repository.name`:
  - `github.repo.stars` `{star}`, `github.repo.forks` `{fork}` and `github.repo.watchers` `{watcher}` (GraphQL `watchers.totalCount`, the real subscriber count; REST `watchers_count` copies the star count).
  - `github.repo.disk.usage` `By`: GraphQL `diskUsage` (KB) × 1024.
  - `github.repo.language.size` `By` with `github.repo.language`: bytes per language, the 10 largest.
  - `github.repo.info` (value 1) with `github.repo.visibility` (`public`, `private`, `internal`), `github.repo.archived` and `github.repo.template`, so dashboards can filter by them.
- A "Repository" row on the KPI dashboard: stars, forks, watchers and disk usage per repo, and the language mix.
- With it off, nothing changes: no query reads a repo metadata field and no `github.repo.*` series exists.
- Document the metrics, the cardinality and the cost per cycle in `docs/` and the chart README.

## Capabilities

### New Capabilities

- `repo-metadata-collection`: the `collection.repo_metadata` setting, the gauges, the value mappings, the refresh behaviour, the series lifecycle and the dashboard row.

### Modified Capabilities

None. The permission check is unchanged: the fields need Metadata read, which every target already requires.

## Impact

- `registry/attributes.yaml`, `registry/signals.yaml`, `registry/traces.yaml` (collector value), `internal/semconv` (generated), `internal/config/config.go`, `internal/collector` (new collector, `Runner`), `cmd/github-activity-exporter/main.go`, `templates/grafana/dashboard.json.j2` and `dashboards/github-activity.json` (generated), tests (unit, integration live-check, e2e mock), `docs/`, the chart README.
- Existing deployments are unchanged until they set `collection.repo_metadata: true`. With it on, a target adds one batched query per `graphql_batch_size` repos per cycle, 1 point each.
- Out of scope: milestone metrics ([#183](https://github.com/gjed/github-activity-exporter/issues/183)) and per-item series ([#184](https://github.com/gjed/github-activity-exporter/issues/184)).
