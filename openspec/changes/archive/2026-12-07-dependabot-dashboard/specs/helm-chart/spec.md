## MODIFIED Requirements

### Requirement: Grafana dashboard ConfigMap

The chart SHALL ship each generated dashboard in its own ConfigMap, toggled separately:

- `dashboard.kpi.enabled` creates `<fullname>-dashboard` with data key `github-activity.json`, the repository's `dashboards/github-activity.json`.
- `dashboard.exporter.enabled` creates `<fullname>-exporter-dashboard` with data key `github-activity-exporter.json`, the repository's `dashboards/github-activity-exporter.json`.
- `dashboard.renovate.enabled` creates `<fullname>-renovate-dashboard` with data key `github-activity-renovate.json`, the repository's `dashboards/github-activity-renovate.json`.
- `dashboard.prs.enabled` creates `<fullname>-prs-dashboard` with data key `github-activity-prs.json`, the repository's `dashboards/github-activity-prs.json`.
- `dashboard.dependabot.enabled` creates `<fullname>-dependabot-dashboard` with data key `github-activity-dependabot.json`, the repository's `dashboards/github-activity-dependabot.json`. Its panels have data only when a target sets `collection.dependabot_alerts`.

All default to disabled. Each ConfigMap SHALL carry its own `dashboard.<name>.labels` (default `grafana_dashboard: "1"`) and `dashboard.<name>.annotations`. Each ConfigMap SHALL render `metadata.namespace` as `dashboard.<name>.namespace` when non-empty, else `dashboard.namespace` when non-empty; with both empty it SHALL render no `metadata.namespace`, like every other chart resource, and land in the release namespace. The content SHALL be the generated file byte for byte unless `dashboard.minStep`, `dashboard.renovate.bot` or `dashboard.dependabot.githubHost` is set; a non-empty `dashboard.minStep` SHALL replace the default of the `min_step` variable of every shipped dashboard and change nothing else, a non-empty `dashboard.renovate.bot` SHALL replace the default of the `bot` variable of the Renovate dashboard and change nothing else, and a non-empty `dashboard.dependabot.githubHost` SHALL replace the default of the `github_host` variable of the Dependabot dashboard and change nothing else; rendering SHALL fail when it is not a host name, optionally with a port. Rendering SHALL fail with a message naming the replacement key when `dashboard.enabled`, `dashboard.labels` or `dashboard.annotations` is set.

#### Scenario: Dashboard matches the generated file

- **WHEN** every `dashboard.<name>.enabled` is true and `dashboard.minStep`, `dashboard.renovate.bot` and `dashboard.dependabot.githubHost` are empty
- **THEN** each ConfigMap's data equals its generated `dashboards/*.json` file at the chart's version

#### Scenario: Each dashboard toggles alone

- **WHEN** only one `dashboard.<name>.enabled` is true
- **THEN** only that dashboard's ConfigMap is rendered

#### Scenario: Separate labels and folder annotations

- **WHEN** `dashboard.kpi.annotations` and `dashboard.exporter.annotations` set different `grafana_folder` values and the labels differ
- **THEN** each ConfigMap carries only its own labels and annotations

#### Scenario: Min step override

- **WHEN** a dashboard is enabled and `dashboard.minStep` is `30m`
- **THEN** that dashboard in its ConfigMap has `min_step` defaulting to `30m` and is otherwise the same JSON document as its generated file

#### Scenario: Renovate bot override

- **WHEN** the Renovate dashboard is enabled and `dashboard.renovate.bot` is `renovate|gjed-renovate`
- **THEN** its ConfigMap has the `bot` variable defaulting to `renovate|gjed-renovate` and is otherwise the same JSON document as its generated file

#### Scenario: Dependabot link host override

- **WHEN** the Dependabot dashboard is enabled and `dashboard.dependabot.githubHost` is `github.example.com`
- **THEN** its ConfigMap has the `github_host` variable defaulting to `github.example.com` and is otherwise the same JSON document as its generated file

#### Scenario: Invalid Dependabot link host

- **WHEN** `dashboard.dependabot.githubHost` is `https://github.example.com/`
- **THEN** rendering fails and the message names `dashboard.dependabot.githubHost`

#### Scenario: Old dashboard keys

- **WHEN** `dashboard.enabled`, `dashboard.labels` or `dashboard.annotations` is set
- **THEN** rendering fails and the message names `dashboard.kpi.enabled`, `dashboard.kpi.labels` or `dashboard.kpi.annotations`

#### Scenario: Release namespace by default

- **WHEN** several dashboards are enabled and no `namespace` value is set
- **THEN** no ConfigMap renders `metadata.namespace` and all land in the release namespace

#### Scenario: Dashboard namespace

- **WHEN** several dashboards are enabled and `dashboard.namespace` is `observability`
- **THEN** their ConfigMaps render `metadata.namespace: observability` and every other chart resource stays in the release namespace

#### Scenario: Per-dashboard namespace

- **WHEN** both the KPI and the exporter dashboards are enabled, `dashboard.namespace` is `observability` and `dashboard.exporter.namespace` is `platform`
- **THEN** the KPI ConfigMap renders `metadata.namespace: observability` and the exporter ConfigMap renders `metadata.namespace: platform`
