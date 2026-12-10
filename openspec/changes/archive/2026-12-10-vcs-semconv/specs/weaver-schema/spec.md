# Spec Delta

## ADDED Requirements

### Requirement: Repository identity uses the OTel vcs attributes

The registry SHALL name the owner and the repository of every product metric and exporter span with `vcs.owner.name` and `vcs.repository.name` (the repository name without the owner), referenced from the pinned OTel semantic conventions dependency and never redefined in `registry/`. It SHALL NOT define `github.org` or `github.repo`.

#### Scenario: Attributes come from the dependency

- **WHEN** the registry is resolved
- **THEN** `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full` and `vcs.change.state` carry the provenance of the OTel dependency, and no file in `registry/` defines an attribute with those keys, `github.org` or `github.repo`

#### Scenario: Open PR count keeps the semantic convention shape

- **WHEN** the registry is resolved
- **THEN** `vcs.change.count` is an updowncounter with unit `{change}`, declares `vcs.change.state`, `vcs.owner.name`, `vcs.repository.name` and `vcs.repository.url.full` by reference to the OTel dependency, plus `exporter.target`, `github.pr.label` and `github.pr.author`, and no metric named `github.pr.count` exists

### Requirement: Constants for the OTel vcs names

`internal/semconv` SHALL have constants for `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full`, `vcs.change.state` and `vcs.change.count`, generated from the pinned registry, and the code SHALL use them instead of key strings.

#### Scenario: Generated constants

- **WHEN** `make generate` runs
- **THEN** `internal/semconv` has those constants and a second run changes nothing

## MODIFIED Requirements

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

### Requirement: PR dashboard

The PR dashboard SHALL break PR flow (created, merged, closed per hour, open PRs), size (lines added and removed p50/p90), close duration p50/p90 and the automerge ratio down by `github.pr.author` and by `vcs.owner.name`/`vcs.repository.name`. Its by-author panels SHALL drop series without `github.pr.author`.

#### Scenario: Per-author breakdown

- **WHEN** PRs by several authors exist and a target sets `collection.pr_author`
- **THEN** each by-author panel shows one series per author
