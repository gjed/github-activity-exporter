## MODIFIED Requirements

### Requirement: Grafana dashboard generated from schema

The system SHALL generate five Grafana dashboards from the Weaver registry using Jinja2 templates:

- `dashboards/github-activity.json` (KPI dashboard): only metrics in the `github.*` namespace. It SHALL define the variables `datasource`, `job`, `target`, `org`, `repo`, `author` and `min_step`, and no variable SHALL resolve from a `github_exporter.*` or self-telemetry metric.
- `dashboards/github-activity-renovate.json` (Renovate dashboard): the `github.pr.*` and `renovate.*` metrics. It SHALL define the variables `datasource`, `job`, `target`, `org`, `repo`, `bot` and `min_step`.
- `dashboards/github-activity-prs.json` (PR dashboard): only `github.pr.*` metrics. It SHALL define the variables `datasource`, `job`, `target`, `org`, `repo`, `author` and `min_step`.
- `dashboards/github-activity-dependabot.json` (Dependabot dashboard): only `github.dependabot.*` metrics. It SHALL define the variables `datasource`, `job`, `target`, `org`, `repo`, `scope`, `github_host` and `min_step`.
- `dashboards/github-activity-exporter.json` (exporter dashboard): every `github_exporter.*` metric of the registry and the self-telemetry runtime and HTTP client metrics. It SHALL define the variables `datasource`, `job`, `target` and `min_step`.

Every panel query SHALL be built from the metric's `annotations.prometheus.name` and `annotations.prometheus.type` in UTF-8 PromQL syntax, with names and UTF-8 label names quoted; for an imported metric the annotation comes from its refinement. Every dashboard SHALL filter every query by `job` and, for metrics recorded per target, by `exporter.target`. Every gauge query SHALL reduce its series to one per metric identity, with `max`, before the panel's own aggregation: the identity is `job`, `exporter.target` for metrics recorded per target, and every attribute the registry declares on the metric.

#### Scenario: Dashboard regenerated on schema change

- **WHEN** a metric definition changes in the registry and `make generate` is run
- **THEN** the dashboard JSON that uses the metric is updated to reflect the new metric name or attribute

#### Scenario: Query shape follows the Prometheus type

- **WHEN** `make generate` renders a panel for a metric
- **THEN** a `counter` is queried through `rate` over `$__rate_interval`, or through `increase` over `$__range` as an instant query for a stat panel, a `histogram` through `histogram_quantile` over `<name>_bucket`, a `gauge` through `last_over_time` reduced with `max by` its identity, every other window is `$__rate_interval`, and the metric name comes from `annotations.prometheus.name`

#### Scenario: Gauge identity follows the registry

- **WHEN** a gauge metric gains or loses an attribute in the registry and `make generate` is run
- **THEN** the identity of every gauge query of that metric gains or loses the attribute, with no template change

#### Scenario: Gauge panels across exporter processes

- **WHEN** two exporter processes with different `service.instance.id` write the same gauge series to one backend inside one `$__rate_interval` window
- **THEN** every gauge panel of every dashboard takes, per metric identity, the larger of the values the processes wrote, before the panel's own aggregation, so two processes that write the same values show the value of one process, not their sum

#### Scenario: Panel Min interval from a variable

- **WHEN** `make generate` renders a dashboard
- **THEN** every panel's Min interval is `$min_step`, a constant variable whose default is at least twice the default `export.interval` and twice the default `collection_interval`

#### Scenario: Continuous panels with a long collection interval

- **WHEN** the exporter runs with `collection_interval: 15m` and the default `export.interval`
- **THEN** every `rate()` panel of every dashboard, except a ratio of rates, has a value at every step of the dashboard's default Min interval, though that interval is shorter than `collection_interval`

#### Scenario: Panel references an unknown metric

- **WHEN** a template references a metric the registry does not define, or a panel needs a Prometheus type the metric does not have
- **THEN** `make generate` fails

#### Scenario: Dashboard scope enforced at generation

- **WHEN** the KPI template queries a metric outside `github.*`, the PR template one outside `github.pr.*`, the Dependabot template one outside `github.dependabot.*`, the Renovate template one outside `github.pr.*` and `renovate.*`, a panel filters by a label its metric does not declare, or the exporter template leaves a `github_exporter.*` registry metric without a panel
- **THEN** `make generate` fails

#### Scenario: KPI variables without self-metrics

- **WHEN** a target exports product metrics and no `github_exporter.*` or self-telemetry series exists for it
- **THEN** the KPI dashboard's `job` and `target` variables still list it

#### Scenario: KPI variables with some collectors off

- **WHEN** a target runs without the Dependency Dashboard collector
- **THEN** the KPI dashboard's `job` and `target` variables list it from its PR and issue series

#### Scenario: Dashboard contains panels for key metrics

- **WHEN** the KPI dashboard is imported into Grafana
- **THEN** it contains a Summary row and panels for: PR created/merged/closed rates globally and per repo, open PR count, oldest open PR age, open PRs by review status, PR close duration p50/p90, automerged rate, PR lines added and removed p50/p90 per repo, PR lines added and removed p90 per author, open issue count and oldest open issue age, and no `renovate.*` panel

#### Scenario: Exporter dashboard contains panels for the exporter

- **WHEN** the exporter dashboard is imported into Grafana
- **THEN** it contains panels for: collection cycle duration p50/p90 and overruns per target, GitHub API errors per target and endpoint, OTLP push errors, rate limit remaining and time until reset per target and pool, and a separate self-telemetry row with runtime memory by type, heap goal and limit, heap allocation rate, goroutine count, and GitHub API request latency p50/p90 per `url.template` and `http.response.status_code`

#### Scenario: Dependency Dashboard row without the collector

- **WHEN** no target enables the Renovate Dependency Dashboard collector
- **THEN** only the Renovate dashboard's Dependency Dashboard row shows no data

#### Scenario: Exporter internals row without self-telemetry metrics

- **WHEN** self-telemetry metrics are inactive
- **THEN** every KPI dashboard panel shows data, and only the exporter dashboard's self-telemetry row shows no data

#### Scenario: Per-author panel without the author attribute

- **WHEN** no target sets `collection.pr_author: true`
- **THEN** the KPI dashboard's per-author PR size panel, the PR dashboard's by-author panels and every Renovate dashboard PR panel have no series, and every other panel of the KPI and PR dashboards shows data

#### Scenario: Summary row on the KPI dashboard

- **WHEN** the KPI dashboard is imported into Grafana
- **THEN** its first row is a Summary row of stat panels: open PRs (not draft), draft PRs, open issues, oldest open PR age, oldest open issue age, open PRs by review status, and PRs created, merged, closed and automerged

#### Scenario: Summary gauges at the end of the range

- **WHEN** a Summary gauge stat is evaluated for a time range
- **THEN** it is an instant query at the end of the range, reduced with `lastNotNull`, over the selected `job`, `target`, `org` and `repo` (and `author` where the metric carries `github.pr.author`), taking one value per metric identity before summing, so two exporter processes that write the same values show the value of one

#### Scenario: Summary counter totals

- **WHEN** a Summary counter stat is evaluated for a time range
- **THEN** it is the `increase` of the counter over that range as an instant query, summed over the selected series, with the extrapolation to the range edges stated in the panel description

## ADDED Requirements

### Requirement: Dependabot dashboard

The Dependabot dashboard SHALL show, from `github.dependabot.alert.count`, `github.dependabot.alert.age` and `github.dependabot.alerts.enabled`:

- A Summary row of stat panels: open alerts for each severity (critical, high, medium, low), the number of repos with a critical alert, and the number of repos with `github.dependabot.alerts.enabled` 0. A count stat SHALL show 0, not no data, while the target records `github.dependabot.alerts.enabled`, and no data while it does not. The description of the disabled-alerts panel SHALL say that 0 means alerts are disabled on the repo or the credential cannot read them.
- A table of repos ranked by open critical alerts, then open high alerts, both descending, with the age of the oldest open critical alert and a link on the repo to `https://<github_host>/<org>/<repo>/security/dependabot`. A repo with alerts and none critical or high SHALL show 0, not an empty cell.
- Breakdowns of open alerts over time by `github.dependabot.alert.ecosystem` and by `github.dependabot.alert.scope`, and a trend of open alerts by `github.dependabot.alert.severity`.

#### Scenario: Severity totals

- **WHEN** a repo has one critical, one high and one medium open alert
- **THEN** the Summary row shows 1 critical, 1 high, 1 medium and 0 low alerts

#### Scenario: Repos with alerts off

- **WHEN** a target collects Dependabot alerts and one of its repos has `github.dependabot.alerts.enabled` 0
- **THEN** the Summary row counts that repo under repos with alerts disabled, and no alert panel counts it as clean

#### Scenario: Ranking

- **WHEN** repo A has two critical alerts and repo B has one critical and five high
- **THEN** the table lists A before B, and B before a repo with no critical alert and ten high ones

#### Scenario: Collection off

- **WHEN** no target sets `collection.dependabot_alerts`
- **THEN** every panel of the Dependabot dashboard has no data

### Requirement: Dependabot dashboard variables

The `scope` variable SHALL be a multi-select, All by default with the value `.*`, listing the values of `github.dependabot.alert.scope`; choosing `runtime` filters out development dependencies. Every `github.dependabot.alert.count` query SHALL filter by it except the breakdown by scope, which shows the whole split. `github.dependabot.alert.age` has no scope attribute and SHALL NOT be filtered, and the description of every panel that reads it SHALL say so. The `github_host` variable SHALL be a text box, default `github.com`, that the link uses as its host. There SHALL be no `team` variable: GitHub has no source of repo ownership the exporter can read.

#### Scenario: Development dependencies filtered out

- **WHEN** the user selects `scope=runtime`
- **THEN** the Summary row, the table, the ecosystem breakdown and the trend count only runtime alerts, and the age of the oldest critical alert is unchanged

#### Scenario: Link to the alerts

- **WHEN** the user follows the link of the row of repo `acme/web` with `github_host` set to `github.example.com`
- **THEN** the browser opens `https://github.example.com/acme/web/security/dependabot`
