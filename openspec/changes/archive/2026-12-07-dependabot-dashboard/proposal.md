# Dependabot alerts dashboard

## Why

`github.dependabot.alert.count`, `github.dependabot.alert.age` and `github.dependabot.alerts.enabled` ([#166](https://github.com/gjed/github-activity-exporter/issues/166)) have no dashboard, so reading them means writing PromQL. Counts alone do not tell a triage owner what to fix first: which repo, and how long its critical alert has been open ([#167](https://github.com/gjed/github-activity-exporter/issues/167)).

## What Changes

- Add the fifth generated dashboard, `dashboards/github-activity-dependabot.json` (GitHub Activity Dependabot), from `templates/grafana/dependabot.json.j2`:
  - a Summary row: open alerts for each severity, repos with a critical alert, repos with alerts disabled or unreadable;
  - a table of repos ranked by critical, then high alerts, with the age of the oldest critical alert and a link to the repo's Dependabot alerts page;
  - open alerts over time by ecosystem, by scope, and by severity.
- Add a `scope` variable that filters out development dependencies, and a `github_host` text box for the link's host, so a GitHub Enterprise Server target links to its own host.
- `make generate` fails if the template queries a metric outside `github.dependabot.*`, like the PR dashboard for `github.pr.*`.
- The shared macros gain a table panel and a table-format target; the four existing dashboards render byte for byte as before.
- The chart ships the dashboard in its own ConfigMap, `dashboard.dependabot.enabled`, with `dashboard.dependabot.githubHost` to preset the link host.
- Every dashboard already links to the others through the `github-activity-exporter` tag, so the overview links to the new one without a change.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `weaver-schema`: a fifth generated dashboard, its scope, variables and panels.
- `helm-chart`: the `dashboard.dependabot` ConfigMap and the `githubHost` override.

## Impact

- `templates/grafana/` (new template, macros, `weaver.yaml`), `dashboards/` (generated), the chart (`templates/dashboard.yaml`, `values.yaml`, a symlink, an example), `tests/e2e/` (mock alert fixture, a check of the Summary row), `docs/dashboards.md`, the chart README.
- No registry, collector or config change, and no new series: the dashboard reads the three metrics that already exist, so it has data only for targets with `collection.dependabot_alerts`.
- The existing dashboards' JSON is unchanged.
