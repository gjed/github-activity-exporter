# Open Dependabot alerts per repo

## Why

The `zextras` org has 3,040 open Dependabot alerts across 68 repos (130 critical, 1,178 high), and nothing shows them outside each repo's Security tab ([#166](https://github.com/gjed/github-activity-exporter/issues/166)). The exporter already covers Renovate's Dependency Dashboard; Dependabot alerts are the other half: vulnerable versions that are already pinned, whether or not an update PR exists.

## What Changes

- Add the opt-in boolean `collection.dependabot_alerts` (top-level default, per-target override, off by default), like `collection.pr_checks`.
- With it on, a new collector reads each repo's open Dependabot alerts through the batched GraphQL query (`Repository.vulnerabilityAlerts(states: OPEN)`), paging a repo with more than 100 open alerts, and records three gauges:
  - `github.dependabot.alert.count`: open alerts per repo by `github.dependabot.alert.severity` (`critical`, `high`, `medium`, `low`), `github.dependabot.alert.ecosystem` (the GitHub ecosystems plus `other`) and `github.dependabot.alert.scope` (`runtime`, `development`), only for combinations that occur.
  - `github.dependabot.alert.age`: age in seconds of the oldest open alert per repo and severity, only for severities with open alerts.
  - `github.dependabot.alerts.enabled`: 1 or 0 per repo, from `hasVulnerabilityAlertsEnabled`, so a repo with alerts off does not look like a clean repo.
- A repo with alerts disabled, or one the credential cannot read alerts of, records `enabled=0` and no counts, and never fails its batch or the other repos.
- With it on, the startup permission check requires `vulnerability_alerts: read` for a GitHub App and probes `vulnerabilityAlerts` for a fine-grained PAT, so a missing permission fails at startup instead of reading as zero alerts. A classic PAT needs no more than `repo`.
- With it off, nothing changes: no query reads an alert field, no `github.dependabot.*` series exists and no extra permission is needed.
- Document the metrics, the series counts, the 2,000 attribute set limit per instrument and the permission in `docs/` and the chart README.

## Capabilities

### New Capabilities

- `dependabot-collection`: the `collection.dependabot_alerts` setting, the three gauges, their value mappings and the per-repo failure isolation.

### Modified Capabilities

- `github-auth`: the permission check covers Dependabot alerts when `collection.dependabot_alerts` is on.

## Impact

- `registry/attributes.yaml`, `registry/signals.yaml`, `registry/traces.yaml` (collector value), `internal/semconv` (generated), `internal/config/config.go`, `internal/collector` (new collector, `Runner`), `internal/github/permissions.go`, `cmd/github-activity-exporter/main.go`, tests (unit, integration live-check, e2e mock), `docs/`, the chart README.
- Existing deployments are unchanged until they set `collection.dependabot_alerts: true`. With it on, a target adds one batched query per `graphql_batch_size` repos per cycle, plus one query per further page of a repo with more than 100 open alerts, and needs read access to Dependabot alerts.
- No dashboard: it follows in [#167](https://github.com/gjed/github-activity-exporter/issues/167).
