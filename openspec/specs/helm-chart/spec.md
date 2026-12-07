# helm-chart Specification

## Purpose

Deploy the exporter on Kubernetes through a Helm chart that passes the config file through unchanged, wires credentials from Secrets, probes the health endpoints and runs a single hardened replica.

## Requirements

### Requirement: Config passthrough

The chart SHALL render `values.config` verbatim as YAML into a ConfigMap mounted read-only at `/etc/github-activity-exporter/config.yaml`. It SHALL NOT model, rename, default or drop config keys. The pod template SHALL carry a checksum of the rendered config.

#### Scenario: Unknown key passes through

- **WHEN** `values.config` contains a key the chart has never seen, for example `telemetry: {enabled: true}`
- **THEN** the mounted config file contains that key with the same value

#### Scenario: Config change restarts the pod

- **WHEN** any value under `values.config` changes and the release is upgraded
- **THEN** the pod template checksum annotation changes and the pod is replaced

### Requirement: Image

The chart SHALL run `ghcr.io/gjed/github-activity-exporter` with the tag `image.tag`, defaulting to the chart `appVersion` when `image.tag` is empty.

#### Scenario: Default tag

- **WHEN** the chart with `appVersion` `X.Y.Z` is installed with no `image.tag`
- **THEN** the container image is `ghcr.io/gjed/github-activity-exporter:X.Y.Z`

#### Scenario: Overridden tag

- **WHEN** `image.tag` is `latest`
- **THEN** the container image is `ghcr.io/gjed/github-activity-exporter:latest`

### Requirement: Secret source

Secret material SHALL come from one Secret: `secret.existingSecret`, or a chart-managed Secret built from `secret.data` when `secret.create` is true. Setting both, or referencing secret keys with neither, SHALL fail rendering with an error naming the values.

#### Scenario: Existing Secret

- **WHEN** `secret.existingSecret` is `exporter-creds` and `secret.env` maps `GITHUB_TOKEN` to key `github-token`
- **THEN** the container env `GITHUB_TOKEN` reads key `github-token` of Secret `exporter-creds` and the chart creates no Secret

#### Scenario: Chart-managed Secret

- **WHEN** `secret.create` is true and `secret.data` holds `github-token`
- **THEN** the chart creates a Secret with that key and the pod reads it

#### Scenario: Conflicting sources

- **WHEN** `secret.create` is true and `secret.existingSecret` is set
- **THEN** rendering fails naming both values

### Requirement: Secret exposure as env and files

Each entry of `secret.env` SHALL become a container env var read from the given Secret key. Each key listed in `secret.files` SHALL be mounted read-only at `/etc/github-activity-exporter/secrets/<key>`, readable by the container user and no other user.

#### Scenario: OTLP headers from the Secret

- **WHEN** `secret.env` maps `OTLP_HEADERS` to a key holding `authorization=Bearer x` and the config sets `export.otlp.headers_env: OTLP_HEADERS`
- **THEN** the exporter sends `authorization: Bearer x` on product OTLP requests

#### Scenario: GitHub App key as a file

- **WHEN** `secret.files` lists `app-key.pem` and the config sets `auth.app.private_key_path: /etc/github-activity-exporter/secrets/app-key.pem`
- **THEN** the exporter reads the private key from that file

### Requirement: Generic pod extensions

The chart SHALL pass `env`, `envFrom`, `extraVolumes` and `extraVolumeMounts` through to the pod unchanged.

#### Scenario: Standard OTel env var

- **WHEN** `env` contains `OTEL_RESOURCE_ATTRIBUTES=deployment.environment=prod`
- **THEN** the container has that env var

### Requirement: Health probes

The container SHALL expose the health port (`health.port`, default `10062`), with a liveness probe on `/healthz` and a readiness probe on `/readyz`. Probe timings SHALL be overridable. No Service SHALL expose the health port.

#### Scenario: Default probes

- **WHEN** the chart is installed with default values
- **THEN** liveness requests `GET /healthz` and readiness requests `GET /readyz` on port `10062`, and no Service targets port `10062`

#### Scenario: Health port mismatch

- **WHEN** the port of `config.health.listen_address`, or of the exporter default `:10062` when it is unset, differs from `health.port`
- **THEN** rendering fails naming both values

### Requirement: Prometheus bridge Service and ServiceMonitor

When `metrics.service.enabled` is true the chart SHALL create a Service for port `metrics.port` (default `9090`); when `metrics.serviceMonitor.enabled` is true it SHALL create a ServiceMonitor scraping `/metrics` through that Service. Both SHALL be off by default.

#### Scenario: Bridge Service

- **WHEN** `config.export.prometheus.enabled` and `metrics.service.enabled` are true
- **THEN** a Service exposes port `9090` and its endpoint serves `/metrics`

#### Scenario: Service without bridge

- **WHEN** `metrics.service.enabled` is true and `config.export.prometheus.enabled` is not true
- **THEN** rendering fails naming both values

#### Scenario: ServiceMonitor without Service

- **WHEN** `metrics.serviceMonitor.enabled` is true and `metrics.service.enabled` is false
- **THEN** rendering fails naming both values

### Requirement: Single replica

The Deployment SHALL run exactly one replica with the `Recreate` strategy, and the replica count SHALL NOT be configurable, because two exporters for the same targets double every counter.

#### Scenario: Upgrade never overlaps pods

- **WHEN** the release is upgraded
- **THEN** the old pod terminates before the new one starts

### Requirement: Hardened pod

The pod SHALL run as a non-root user with a read-only root filesystem, no privilege escalation, all capabilities dropped, the `RuntimeDefault` seccomp profile, no mounted service account token, and default resource requests and limits.

#### Scenario: Restricted Pod Security Standard

- **WHEN** the chart is installed with default values into a namespace enforcing the `restricted` Pod Security Standard
- **THEN** the pod is admitted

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

### Requirement: Secret env before extra env

The container env list SHALL hold every `secret.env` var before any `env` entry, so an `env` value can reference a Secret-backed var with Kubernetes `$(VAR)` expansion.

#### Scenario: Bearer header from a raw token

- **WHEN** `secret.env` maps `OTLP_TOKEN` to a key holding the raw token, `env` holds `OTLP_HEADERS` with value `authorization=Bearer $(OTLP_TOKEN)`, and the config sets `export.otlp.headers_env: OTLP_HEADERS`
- **THEN** `OTLP_TOKEN` precedes `OTLP_HEADERS` in the rendered container env and the exporter sends `authorization: Bearer <token>`

### Requirement: Artifact Hub annotations

The published chart SHALL carry the `Chart.yaml` annotations `artifacthub.io/license` (`Apache-2.0`), `artifacthub.io/links` (documentation and `support`), `artifacthub.io/images` (the exporter image at the release version, `linux/amd64` and `linux/arm64`) and `artifacthub.io/changes` (from the GitHub release notes of that version, omitted when they hold no user-visible change).

#### Scenario: Image at the release version

- **WHEN** the publish job packages release `vX.Y.Z`
- **THEN** the packaged `Chart.yaml` lists the image `ghcr.io/gjed/github-activity-exporter:X.Y.Z` in `artifacthub.io/images`

#### Scenario: Changes from the release notes

- **WHEN** the GitHub release `vX.Y.Z` has a Features bullet `* **chart:** add a value ([abc1234](…)), closes [#1](…)` and a Documentation bullet
- **THEN** the packaged `Chart.yaml` `artifacthub.io/changes` holds `kind: added`, `description: "chart: add a value"` and no entry for the Documentation bullet

#### Scenario: Change kinds

- **WHEN** the release notes have Features, Bug Fixes, Performance Improvements and Reverts bullets
- **THEN** their `artifacthub.io/changes` kinds are `added`, `fixed`, `changed` and `changed`

### Requirement: Artifact Hub repository metadata

The packaged chart SHALL NOT contain `artifacthub-repo.yml`. On every `release` event the publish job SHALL push `charts/github-activity-exporter/artifacthub-repo.yml` to `ghcr.io/gjed/charts/github-activity-exporter:artifacthub.io` with the Artifact Hub config and layer media types; a manual republish of an existing tag SHALL NOT push it.

#### Scenario: Repository metadata not packaged

- **WHEN** the chart is packaged
- **THEN** the archive contains no `artifacthub-repo.yml`

#### Scenario: Repository metadata pushed on release

- **WHEN** a release is published
- **THEN** `ghcr.io/gjed/charts/github-activity-exporter:artifacthub.io` holds `artifacthub-repo.yml` as layer `application/vnd.cncf.artifacthub.repository-metadata.layer.v1.yaml` with config `application/vnd.cncf.artifacthub.config.v1+yaml`

#### Scenario: Manual republish

- **WHEN** the workflow is dispatched from tag `vX.Y.Z`
- **THEN** the chart `X.Y.Z` is pushed and the `artifacthub.io` tag is left unchanged
