# Adopt the OTel vcs semantic conventions

## Why

The README says the metrics conform to the OTel semantic convention registry, but the open PR count and the owner and repo attributes use project names (`github.pr.count`, `github.org`, `github.repo`) where semantic conventions v1.45.0 has official ones (`vcs.change.count`, `vcs.owner.name`, `vcs.repository.name`). With the same names, a backend that also receives the Collector `githubreceiver` can join the two sources, and a dashboard written for one works with the other. See [#180](https://github.com/gjed/github-activity-exporter/issues/180).

## What Changes

- **BREAKING (0.x, no `!`):** `github.org` becomes `vcs.owner.name` and `github.repo` becomes `vcs.repository.name`, on every metric of a repo, on the `github_exporter.repo` span and in every per-repo log line, so one key names a repo across the product. The stdout JSON log keys change with them.
- **BREAKING:** `github.pr.count` becomes `vcs.change.count` (updowncounter, unit `{change}`), with `vcs.change.state` instead of `github.pr.state`: `open` stays `open`, `draft` becomes `wip`. `github.pr.state` stays on `github.pr.open.by_age` and `github.pr.checks`.
- `vcs.change.count` gains `vcs.repository.url.full`, the repo's web URL as GitHub reports it, so a GitHub Enterprise target gets its own host. It is one value per repo and costs no request.
- `github.pr.label` and `github.pr.author` stay on `vcs.change.count`, which keeps the PR, Renovate and KPI dashboards' filters working.
- The registry references the OTel attributes and no longer defines `github.org` and `github.repo`; `internal/semconv` gets generated constants for the `vcs.*` names.
- Dashboards, `docs/metrics.md` (with an old to new table) and the README's conformance claim follow. The semantic convention bump to v1.45.0 is already in `registry/manifest.yaml`.
- Not in scope: per-PR series (`vcs.change.duration`, `time_to_merge`, `time_to_approval`, [#184](https://github.com/gjed/github-activity-exporter/issues/184)), `vcs.provider.name`, any new metric.

## Capabilities

### New Capabilities

### Modified Capabilities

- `pr-collection`: the open PR count is `vcs.change.count` with `vcs.change.state` and `vcs.repository.url.full`; PR counters, histograms and the age buckets name the repo with the `vcs.*` attributes.
- `weaver-schema`: the registry references the OTel `vcs.*` attributes and declares the count with the semantic convention shape; constants for them are generated; the PR dashboard breaks down by the new attributes.
- `graphql-batching`: a batched repo's series carry `vcs.repository.name`.
- `self-telemetry`: the repo spans and the log keys use `vcs.owner.name` and `vcs.repository.name`.

## Impact

- `registry/` (attributes, signals, traces), `templates/go/`, `templates/grafana/`, generated `internal/semconv/*.go` and `dashboards/*.json`.
- `internal/collector/` (PR collector: query, count attributes; log and span call sites), `internal/discovery/`, `internal/github/permissions.go`.
- `tests/integration/`, `tests/e2e/`, unit tests, `docs/`, `README.md`, chart README.
- Users: queries, alerts and dashboards on `github.pr.count`, `github.org`, `github.repo` stop matching; log parsers keyed on the two log keys change. The generated dashboards change in the same release; the release notes carry the old to new table.
