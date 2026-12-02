## MODIFIED Requirements

### Requirement: Grafana dashboard generated from schema

The system SHALL generate four Grafana dashboards from the Weaver registry using Jinja2 templates:

- `dashboards/github-activity.json` (KPI dashboard): only metrics in the `github.*` namespace. It SHALL define the variables `datasource`, `job`, `target`, `org`, `repo`, `author` and `min_step`, and no variable SHALL resolve from a `github_exporter.*` or self-telemetry metric.
- `dashboards/github-activity-renovate.json` (Renovate dashboard): the `github.pr.*` and `renovate.*` metrics. It SHALL define the variables `datasource`, `job`, `target`, `org`, `repo`, `bot` and `min_step`.
- `dashboards/github-activity-prs.json` (PR dashboard): only `github.pr.*` metrics. It SHALL define the variables `datasource`, `job`, `target`, `org`, `repo`, `author` and `min_step`.
- `dashboards/github-activity-exporter.json` (exporter dashboard): every `github_exporter.*` metric of the registry and the self-telemetry runtime and HTTP client metrics. It SHALL define the variables `datasource`, `job`, `target` and `min_step`.

Every panel query SHALL be built from the metric's `annotations.prometheus.name` and `annotations.prometheus.type` in UTF-8 PromQL syntax, with names and UTF-8 label names quoted; for an imported metric the annotation comes from its refinement. Every dashboard SHALL filter every query by `job` and, for metrics recorded per target, by `exporter.target`. Every gauge query SHALL reduce its series to one per metric identity, with `max`, before the panel's own aggregation: the identity is `job`, `exporter.target` for metrics recorded per target, and every attribute the registry declares on the metric.

#### Scenario: Dashboard regenerated on schema change

- **WHEN** a metric definition changes in the registry and `make generate` is run
- **THEN** the dashboard JSON that uses the metric is updated to reflect the new metric name or attribute

#### Scenario: Query shape follows the Prometheus type

- **WHEN** `make generate` renders a panel for a metric
- **THEN** a `counter` is queried through `rate` or `increase`, a `histogram` through `histogram_quantile` over `<name>_bucket`, a `gauge` through `last_over_time` reduced with `max by` its identity, every window is `$__rate_interval`, and the metric name comes from `annotations.prometheus.name`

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

- **WHEN** the KPI or PR template queries a metric outside `github.*`, the Renovate template one outside `github.pr.*` and `renovate.*`, a panel filters by a label its metric does not declare, or the exporter template leaves a `github_exporter.*` registry metric without a panel
- **THEN** `make generate` fails

#### Scenario: KPI variables without self-metrics

- **WHEN** a target exports product metrics and no `github_exporter.*` or self-telemetry series exists for it
- **THEN** the KPI dashboard's `job` and `target` variables still list it

#### Scenario: KPI variables with some collectors off

- **WHEN** a target runs without the Dependency Dashboard collector
- **THEN** the KPI dashboard's `job` and `target` variables list it from its PR and issue series

#### Scenario: Dashboard contains panels for key metrics

- **WHEN** the KPI dashboard is imported into Grafana
- **THEN** it contains panels for: PR created/merged/closed rates globally and per repo, open PR count, oldest open PR age, open PRs by review status, PR close duration p50/p90, automerged rate, PR lines added and removed p50/p90 per repo, PR lines added and removed p90 per author, open issue count and oldest open issue age, and no `renovate.*` panel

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

## ADDED Requirements

### Requirement: Author variable on PR dashboards

The KPI and PR dashboards SHALL have a multi-select `author` variable, All by default with the value `.*`, listing the values of `github.pr.author` of every series that has it. Every PR panel of a metric that declares `github.pr.author` SHALL filter by `github.pr.author=~"$author"`. A panel of a metric that does not declare it (`github.pr.age`, `github.pr.review_status`) SHALL NOT, and `make generate` SHALL fail if one does.

#### Scenario: Select an author

- **WHEN** the user selects `author=renovate` on the KPI dashboard
- **THEN** every created, merged, closed, open, automerged, close duration and size panel shows only the PRs of `renovate`

#### Scenario: Author not recorded

- **WHEN** no target sets `collection.pr_author` and All is selected
- **THEN** the filtered panels show the same series as without the variable

### Requirement: Renovate dashboard

The Renovate dashboard SHALL show the Renovate bot's PR flow (created, merged, closed, open, automerged, automerge ratio, close duration, size) and a Dependency Dashboard row with the queue by section and the parse errors. Its PR panels SHALL filter `github.pr.author` by the `bot` variable, a text box holding a regex, default `renovate`, not named `author`, so that a link from another dashboard does not overwrite it.

#### Scenario: Default bot

- **WHEN** a target sets `collection.pr_author` and the Renovate app authors PRs
- **THEN** the Renovate dashboard shows their flow without selecting a variable

#### Scenario: Self-hosted bot

- **WHEN** the bot is the user `gjed-renovate` and the variable is set to `gjed-renovate`
- **THEN** the Renovate PR panels show the PRs of `gjed-renovate` and not those of `renovate`

### Requirement: PR dashboard

The PR dashboard SHALL break PR flow (created, merged, closed per hour, open PRs), size (lines added and removed p50/p90), close duration p50/p90 and the automerge ratio down by `github.pr.author` and by `github.org`/`github.repo`. Its by-author panels SHALL drop series without `github.pr.author`.

#### Scenario: Per-author breakdown

- **WHEN** PRs by several authors exist and a target sets `collection.pr_author`
- **THEN** each by-author panel shows one series per author

### Requirement: Dashboards link to each other

Every generated dashboard SHALL carry the same tag and a link of type `dashboards` selecting that tag, with `keepTime` and `includeVars` true. Variables with the same meaning SHALL have the same name in every dashboard that has them.

#### Scenario: Navigate with context

- **WHEN** the user follows the Renovate link from the KPI dashboard with `job`, `org` and a time range set
- **THEN** the Renovate dashboard opens with the same `job`, `org` and time range
