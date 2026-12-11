# weaver-schema Specification

## Purpose

Define every metric and attribute the exporter emits in an OTel Weaver registry, validate it in CI, and generate Go constants and the Grafana dashboard from it.

## Requirements

### Requirement: Weaver registry directory

The system SHALL contain a `registry/` directory at the repository root with a valid OTel Weaver semantic convention registry, including a `manifest.yaml` (the weaver default manifest name, with `file_format: definition_manifest/2.0`) and at least `attributes.yaml` and `signals.yaml`.

#### Scenario: Registry passes weaver check

- **WHEN** `weaver registry check -r registry/` is run
- **THEN** the command exits with code 0 and reports no errors and no missing `requirement_level` warnings

#### Scenario: Manifest declares OTel dependency

- **WHEN** the manifest is read
- **THEN** it declares a dependency on the official OTel semantic conventions (pinned version)

### Requirement: Metric schema covers all emitted metrics

The registry SHALL define every metric emitted by the exporter: name, instrument type (gauge/counter/histogram/updowncounter), unit, brief description, signal `requirement_level`, and all attributes with their types and requirement levels. Every metric SHALL declare an `attributes:` block listing exactly the attributes the code attaches to it. The registry SHALL declare the resource attributes the exporter sets. A metric defined by the OTel semantic conventions that the registry depends on SHALL be declared by importing it from that dependency and refining it, not by redefining it; the refinement SHALL remove any attribute the exporter never attaches. The exception is `vcs.change.count`, which the registry declares itself with the OTel name, instrument and unit: a live-check of the imported metric rejects the attributes the exporter adds and expects its `vcs.repository` entity on the resource.

#### Scenario: All metric names present in registry

- **WHEN** the registry is resolved
- **THEN** it contains definitions for: `vcs.change.count`, `github.pr.age`, `github.pr.close.duration`, `github.pr.automerged`, `github.pr.created`, `github.pr.merged`, `github.pr.closed`, `github.issue.count`, `github.issue.age`, `renovate.dashboard.queue`, `github_exporter.scrape.duration`, `github_exporter.api.errors`, `github_exporter.otlp.errors`, `github_exporter.api.rate_limit.remaining`, `github_exporter.api.rate_limit.reset`

#### Scenario: Self-telemetry metrics imported from OTel semantic conventions

- **WHEN** the registry is resolved
- **THEN** `go.memory.used`, `go.memory.limit`, `go.memory.allocated`, `go.memory.allocations`, `go.memory.gc.goal`, `go.goroutine.count`, `go.processor.limit`, `go.config.gogc`, `go.schedule.duration` and `http.client.request.duration` come from the pinned OTel semantic conventions dependency through `imports`, and no file in `registry/` redefines them or their attributes

#### Scenario: All attributes typed

- **WHEN** the registry is resolved
- **THEN** every attribute referenced by a metric signal has an explicit type (string, int, boolean) and at least one example value

#### Scenario: Every metric declares its attributes

- **WHEN** the registry is resolved
- **THEN** every metric has a `requirement_level` and an `attributes:` block, and every attribute reference has a requirement level

#### Scenario: API errors carry the endpoint

- **WHEN** the registry is resolved
- **THEN** `github_exporter.api.errors` declares `exporter.target` and `github.api.endpoint` as required attributes

#### Scenario: Rate limit gauges carry the target

- **WHEN** the registry is resolved
- **THEN** `github_exporter.api.rate_limit.remaining` and `github_exporter.api.rate_limit.reset` are gauges that declare `exporter.target` and `github.api.rate_limit.resource` as required attributes, and `github.api.rate_limit.resource` is an enum closed to the pools GitHub documents (`core`, `search`, `code_search`, `graphql`, `integration_manifest`, `source_import`, `actions_runner_registration`, `scim`, `dependency_snapshots`, `dependency_sbom`, `code_scanning_upload`, `code_scanning_autofix`, `audit_log`) plus `other`

#### Scenario: Resource attributes declared

- **WHEN** the registry is resolved
- **THEN** the attribute group `github_activity_exporter.resource` declares `service.name`, `service.version` and `service.instance.id` as required, plus the host, os, process and container attributes set by the SDK resource detectors

#### Scenario: Resource identifies the exporter

- **WHEN** the exporter exports metrics with no `OTEL_SERVICE_NAME` or `service.name` in `OTEL_RESOURCE_ATTRIBUTES`
- **THEN** the resource carries `service.name` = `github-activity-exporter`

### Requirement: Go constants generated from schema

The system SHALL generate a `internal/semconv/` Go package from the Weaver registry containing typed constants for all metric names and attribute key strings the registry defines itself, and, for every enum attribute, a constant per member value and a list of all member values. Metrics and attributes imported from the OTel semantic conventions dependency SHALL NOT get generated constants; the instrumentation libraries that record them own their names.

#### Scenario: Generated file is up to date

- **WHEN** `make generate` is run
- **THEN** `internal/semconv/metrics.go` and `internal/semconv/attributes.go` are regenerated and match the current registry

#### Scenario: Enum value list follows the registry

- **WHEN** a member is added to the `github.api.endpoint` enum and `make generate` is run
- **THEN** the generated list of `github.api.endpoint` values contains it

#### Scenario: No constants for imported metrics

- **WHEN** `make generate` is run
- **THEN** `internal/semconv/metrics.go` has no constant for any `go.*` or `http.*` metric

#### Scenario: No magic strings in collector code

- **WHEN** collector code records a metric or sets an attribute
- **THEN** it MUST reference a constant from `internal/semconv/`, not a string literal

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

### Requirement: Schema validated in CI

The system SHALL run `weaver registry check --v2 -r registry/ -p policies/registry/` as a CI step on every pull request and from `make check-schema`, failing the build if the registry is invalid or violates a registry policy.

#### Scenario: Invalid schema fails CI

- **WHEN** a PR introduces a registry YAML with a missing required field
- **THEN** the CI Weaver check job fails and blocks merge

#### Scenario: Naming contract violation fails CI

- **WHEN** a registry metric lacks `annotations.prometheus.name` or `annotations.prometheus.type`, declares a `prometheus.name` different from the metric name, or declares a `prometheus.type` that does not follow from its instrument
- **THEN** `weaver registry check` exits non-zero with a `violation` naming the metric

### Requirement: Live-check integration test

The system SHALL include an integration test that starts the exporter, collects metrics, and validates the emitted OTLP stream against the Weaver registry using `weaver registry live-check` in v2 mode with the default advice policies. Live-check SHALL fail on any metric, metric attribute or resource attribute the registry does not declare, and on any missing required attribute. The integration tests SHALL also emit every registry metric and fail unless the metric names in the live-check report are exactly the registry metric names and the report has no violation other than a missing required attribute. The OTLP run SHALL be made with self-telemetry metrics active, sending GitHub requests through the instrumented client, and with them inactive.

#### Scenario: Emitted metrics conform to schema

- **WHEN** the integration test runs
- **THEN** `weaver registry live-check` exits with code 0 (no schema violations)

#### Scenario: Self-telemetry metrics conform to schema

- **WHEN** the integration test runs with self-telemetry metrics active and GitHub requests sent through the instrumented client
- **THEN** live-check sees the `go.*` and `http.client.*` metrics, exits with code 0, and reports no undeclared metric or attribute

#### Scenario: No self-telemetry metrics when inactive

- **WHEN** the integration test runs with self-telemetry metrics inactive
- **THEN** live-check sees no `go.*` and no `http.*` metric

#### Scenario: OTLP names equal registry names

- **WHEN** the integration test emits every registry metric over OTLP without attributes
- **THEN** the metric names in the live-check report are exactly the registry metric names, with no suffix or escaping, and every violation in the report is `required_attribute_not_present`

#### Scenario: Schema violation detected

- **WHEN** a metric is emitted with a wrong attribute type (e.g., int instead of string)
- **THEN** `weaver registry live-check` exits with a non-zero code

#### Scenario: Undeclared metric detected

- **WHEN** a metric not defined in the registry is emitted
- **THEN** `weaver registry live-check` exits with a non-zero code

#### Scenario: Undeclared attribute detected

- **WHEN** a registry metric is emitted with an attribute its `attributes:` block does not declare, even one declared on another metric
- **THEN** `weaver registry live-check` exits with a non-zero code

### Requirement: Metric naming contract

Every registry metric SHALL declare its Prometheus exposure as `annotations.prometheus.name` and `annotations.prometheus.type`; a metric imported from the OTel semantic conventions dependency SHALL declare them on its refinement. `prometheus.name` SHALL equal the metric name exactly: no type or unit suffix (`_total`, `_seconds`, ...) and no underscore escaping. `prometheus.type` SHALL follow from the instrument: counter -> `counter`, updowncounter -> `gauge`, gauge -> `gauge`, histogram -> `histogram`. The only derived names SHALL be the classic histogram sample series `<name>_bucket`, `<name>_sum` and `<name>_count`. `registry/manifest.yaml` SHALL NOT restate the contract in prose; it SHALL point at the annotations. The backend requirements for these names SHALL be documented in `README.md`.

#### Scenario: Manifest states the contract

- **WHEN** `registry/manifest.yaml` is read
- **THEN** it points at the `annotations.prometheus` contract, the registry policy and the backend requirements in `README.md`, without restating the rule

#### Scenario: Every metric declares the annotation

- **WHEN** the registry is resolved
- **THEN** every metric has `annotations.prometheus.name` equal to its name and `annotations.prometheus.type` derived from its instrument, on its own definition or, for an imported metric, on its refinement

#### Scenario: Imported metric without the annotation

- **WHEN** a metric is imported from the OTel semantic conventions dependency and no refinement declares its `annotations.prometheus`
- **THEN** `weaver registry check` exits non-zero with a `violation` naming the metric

#### Scenario: Prometheus name derivable from the registry

- **WHEN** a registry metric is named `vcs.change.count`
- **THEN** its Prometheus-facing name is `vcs.change.count`, and a registry histogram named `github_exporter.scrape.duration` is exposed as the family `github_exporter.scrape.duration` with samples `github_exporter.scrape.duration_bucket`, `_sum` and `_count`

### Requirement: Prometheus exposition verified by live-check

The integration tests SHALL scrape `/metrics`, convert the exposition to live-check samples and run `weaver registry live-check` on them with a policy that fails when a family's exposed type differs from `annotations.prometheus.type`, including for imported metrics. The run SHALL use its own weaver configuration that downgrades the built-in `unexpected_instrument`, `unit_mismatch` and attribute `type_mismatch` findings, since the exposition carries no unit, exposes updowncounters as `gauge` and has only string label values. The `/metrics` run SHALL be made with self-telemetry metrics active and inactive.

#### Scenario: Exposition conforms to the contract

- **WHEN** every registry metric is recorded and `/metrics` is scraped with the Prometheus 3.x default `Accept` header (`application/openmetrics-text;version=1.0.0;escaping=allow-utf-8` first, then `text/plain;version=1.0.0;escaping=allow-utf-8`), or with `text/plain;version=1.0.0;escaping=allow-utf-8` alone
- **THEN** live-check sees exactly the registry metric names, no non-registry metric, and no violation other than a missing required attribute

#### Scenario: Self-telemetry metrics on /metrics

- **WHEN** self-telemetry metrics are active and `/metrics` is scraped
- **THEN** live-check sees the `go.*` and `http.client.*` families, each with the type its `annotations.prometheus.type` declares, and no violation; with self-telemetry metrics inactive no `go.*` or `http.*` family is exposed

#### Scenario: Suffixed name detected

- **WHEN** the exposition exposes `github.pr.automerged` as `github.pr.automerged_total`
- **THEN** live-check exits non-zero and reports the metric as not in the registry

#### Scenario: Wrong exposed type detected

- **WHEN** the exposition types `github.pr.automerged` as `gauge`
- **THEN** live-check exits non-zero with a type-mismatch violation naming `annotations.prometheus.type`

### Requirement: Span schema

The registry SHALL declare every span the exporter creates: its own spans as `definition/2` span groups with their attributes, and GitHub HTTP client spans by reference to the semconv `http.client` span of the pinned dependency, with the GraphQL operation attributes referenced from the dependency.

#### Scenario: Registry check

- **WHEN** `make check-schema` runs
- **THEN** it validates the span groups with the metrics

### Requirement: Span live-check

The live-check integration tests SHALL export the spans of collection cycles to `weaver registry live-check`, pair each span with its span group through `.weaver.toml` matchers, and fail on any violation or on any span sample that matches no span group.

#### Scenario: Undeclared span

- **WHEN** the exporter emits a span whose name matches no matcher
- **THEN** the span live-check test fails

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

The PR dashboard SHALL break PR flow (created, merged, closed per hour, open PRs), size (lines added and removed p50/p90), close duration p50/p90 and the automerge ratio down by `github.pr.author` and by `vcs.owner.name`/`vcs.repository.name`. Its by-author panels SHALL drop series without `github.pr.author`.

#### Scenario: Per-author breakdown

- **WHEN** PRs by several authors exist and a target sets `collection.pr_author`
- **THEN** each by-author panel shows one series per author

### Requirement: Dashboards link to each other

Every generated dashboard SHALL carry the same tag and a link of type `dashboards` selecting that tag, with `keepTime` and `includeVars` true. Variables with the same meaning SHALL have the same name in every dashboard that has them.

#### Scenario: Navigate with context

- **WHEN** the user follows the Renovate link from the KPI dashboard with `job`, `org` and a time range set
- **THEN** the Renovate dashboard opens with the same `job`, `org` and time range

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

### Requirement: Repository identity uses the OTel vcs attributes

The registry SHALL name the owner and the repository of every product metric and exporter span with `vcs.owner.name` and `vcs.repository.name` (the repository name without the owner), referenced from the pinned OTel semantic conventions dependency and never redefined in `registry/`. It SHALL NOT define `github.org` or `github.repo`.

#### Scenario: Attributes come from the dependency

- **WHEN** the registry is resolved
- **THEN** `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full` and `vcs.change.state` carry the provenance of the OTel dependency, and no file in `registry/` defines an attribute with those keys, `github.org` or `github.repo`

#### Scenario: Open PR count keeps the semantic convention shape

- **WHEN** the registry is resolved
- **THEN** `vcs.change.count` is an updowncounter with unit `{change}`, declares `vcs.change.state`, `vcs.owner.name`, `vcs.repository.name` and `vcs.repository.url.full` by reference to the OTel dependency, plus `exporter.target`, `github.pr.label` and `github.pr.author`

### Requirement: Constants for the OTel vcs names

`internal/semconv` SHALL have constants for `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full`, `vcs.change.state` and `vcs.change.count`, generated from the pinned registry, and the code SHALL use them instead of key strings.

#### Scenario: Generated constants

- **WHEN** `make generate` runs
- **THEN** `internal/semconv` has those constants and a second run changes nothing

### Requirement: Per-item series in the registry

The registry SHALL declare `vcs.change.duration`, `vcs.change.time_to_approval` and `vcs.change.time_to_merge` as gauges in unit `s`, with the stability of the semantic conventions v1.45.0 (`release_candidate`, `development` and `development`), and `github.issue.open.duration` as a gauge in unit `s`, each with `annotations.prometheus` of its own name and type `gauge`. The attribute group of repository attributes SHALL ref `vcs.change.id`, `vcs.change.title` and `vcs.ref.head.name`. `make generate` SHALL produce a constant for each metric and attribute.

#### Scenario: Live-check with the switches on

- **WHEN** the exporter runs with `collection.pr_items` and `collection.issue_items` on and its OTLP and `/metrics` output is live-checked against the registry
- **THEN** no violation is reported

#### Scenario: Live-check with the switches off

- **WHEN** the exporter runs with both off
- **THEN** no violation is reported and none of the four metrics is exported

### Requirement: Oldest open PRs table

The PR dashboard SHALL have a table "Oldest open PRs" of `vcs.change.duration`, sorted by duration descending and limited to the 20 longest, with one row per PR and columns for the repository, `vcs.change.id`, `vcs.change.title` and the duration. Each row SHALL link to `vcs.repository.url.full` + `/pull/` + `vcs.change.id`. The table SHALL follow the dashboard's job, target, org and repo variables.

#### Scenario: Link to the PR

- **WHEN** PR 7 of `https://github.com/acme/app` is a row
- **THEN** its link is `https://github.com/acme/app/pull/7`

### Requirement: Oldest open issues table

The KPI dashboard SHALL have a table "Oldest open issues" of `github.issue.open.duration`, sorted by duration descending and limited to the 20 longest, with columns for the repository, `github.issue.number`, `github.issue.title` and the duration. Each row SHALL link to `vcs.repository.url.full` + `/issues/` + `github.issue.number`.

#### Scenario: Link to the issue

- **WHEN** issue 12 of `https://github.com/acme/app` is a row
- **THEN** its link is `https://github.com/acme/app/issues/12`
