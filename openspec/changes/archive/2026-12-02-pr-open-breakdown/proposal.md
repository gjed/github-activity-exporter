# Open PR breakdown: age buckets and checks state

## Why

`github.pr.age` reports only the oldest open PR of a repo, so a repo with one PR from 2018 looks like a repo whose 40 PRs are all five months old ([#148](https://github.com/gjed/github-activity-exporter/issues/148)). And `github.pr.count` says how many bot PRs are open, not why they are not merged: failing checks, a merge conflict, or no automerge ([#149](https://github.com/gjed/github-activity-exporter/issues/149)). Both questions needed a one-off GraphQL dump.

Both read the same open-PR scan and both add a dimension to it, so they share one cardinality decision.

## What Changes

- Add gauge `github.pr.open.by_age`: open PRs per age bucket (`<1d`, `1-7d`, `7-30d`, `30-90d`, `90d+`) with the `github.pr.state` and `github.pr.label` dimensions of `github.pr.count`. The buckets are fixed in code and the gauge is always on; the age comes from the `createdAt` the open scan already reads, so no extra request.
- Add the opt-in boolean `collection.pr_checks` (top-level default, per-target override, off by default), like `collection.pr_author`.
- With it on, the open scan also reads `mergeable` and the head commit's `statusCheckRollup { state }`, with its own query shape and a page size of 25, and the exporter records gauge `github.pr.checks`: open PRs by `github.pr.state`, `github.pr.label`, `github.pr.checks_state` (`success`, `failure`, `pending`, `error`, `none`) and `github.pr.mergeable` (`mergeable`, `conflicting`, `unknown`).
- With it off, both scans send the same queries as before and no series changes except the new always-on `github.pr.open.by_age`.
- With it on, the startup permission check probes the fields the query reads and exits with an error naming the missing permission, instead of the open scan silently returning nothing.
- Document the series counts, the 2,000 attribute set limit per instrument and the permission in `docs/`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `pr-collection`: `github.pr.open.by_age`, the `collection.pr_checks` setting, `github.pr.checks` and the open scan's query shape with it on.
- `github-auth`: the permission check covers commit statuses and checks when `collection.pr_checks` is on.

## Impact

- `registry/attributes.yaml`, `registry/signals.yaml`, `templates/go/attributes.go.j2`, `internal/semconv` (generated), `internal/config/config.go`, `internal/collector/pr.go`, `internal/collector/pr_fixture.go`, `internal/github/permissions.go`, `cmd/github-activity-exporter/main.go`, tests (unit, integration live-check, e2e mock), `docs/`, the chart README.
- Existing deployments get one new gauge, `github.pr.open.by_age`, at most 10 series per repo for each label plus one (see design). `github.pr.count` and every other series are unchanged, and the generated dashboards are unchanged.
- `collection.pr_checks: true` adds up to 30 `github.pr.checks` series per repo for each label plus one, and needs read access to commit statuses and checks for a fine-grained PAT or GitHub App.
