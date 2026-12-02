## Why

`github.pr.automerged` is added to only when a cycle's window has an automerge, so each of its series is created by its first batch, at that value. Prometheus `rate()` and `increase()` never count a series' first sample, so the first automerged batch of every repo after each exporter start is lost from the automerged panels and the automerge ratios. In the e2e run of [#156](https://github.com/gjed/github-activity-exporter/pull/156) the "PRs automerged" total showed 16.9 against 20 recorded automerges ([#157](https://github.com/gjed/github-activity-exporter/issues/157)). [#155](https://github.com/gjed/github-activity-exporter/pull/155) fixed the same cause for `github.pr.merged_by`.

## What Changes

- `github.pr.automerged` is added to every cycle, even with zero, for the same series as `github.pr.created`, `github.pr.merged` and `github.pr.closed`: the series without `github.pr.author`, and with `collection.pr_author` each author with an open PR in the repo or an event in the window.
- The summary totals note of the dashboards and `docs/dashboards.md` no longer says the first automerged PR of a repo is not counted; the clause about an author's first events stays.
- The e2e summary check bounds the automerged total tighter.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `pr-collection`: `github.pr.automerged` exists at zero from a repo's first cycle.

## Impact

- `internal/collector/pr.go`, its tests, `templates/grafana/dashboard.json.j2` and the generated dashboards, `docs/dashboards.md`, `docs/metrics.md`, `tests/e2e/dashboard_test.go`.
- Cardinality: a zero series for each repo with no automerge, and with `collection.pr_author` for each author with an open PR or an event in a repo, as the other three counters already have; the series that appear today after a repo's first automerge appear at the first cycle instead.
