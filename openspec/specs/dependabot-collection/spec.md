# dependabot-collection Specification

## Purpose

Defines how the exporter reads the open Dependabot alerts of each repo, behind `collection.dependabot_alerts`, and turns them into severity, ecosystem and scope counts, the age of the oldest alert and a per-repo enabled flag, without letting a repo with alerts off or unreadable fail its batch.

## Requirements

### Requirement: Dependabot alerts setting

The system SHALL read the boolean `collection.dependabot_alerts` at the top level as the default for every target, and `collection.dependabot_alerts` on a target as its override. The default SHALL be `false`. A non-boolean value SHALL fail startup. When it is false for a target, the target SHALL read no Dependabot alert field and export no `github.dependabot.*` series.

#### Scenario: Setting default off

- **WHEN** neither the top level nor the target sets `collection.dependabot_alerts`
- **THEN** the target exports no `github.dependabot.*` series and sends no query that reads an alert

#### Scenario: Setting target override

- **WHEN** the top level sets `collection.dependabot_alerts: true` and a target sets `collection.dependabot_alerts: false`
- **THEN** that target exports no `github.dependabot.*` series and the other targets do

#### Scenario: Setting invalid value

- **WHEN** `collection.dependabot_alerts` is set to `maybe`
- **THEN** startup fails with an error naming `dependabot_alerts`

### Requirement: Open alert count

When the setting is on, the system SHALL export gauge `github.dependabot.alert.count`, the number of open Dependabot alerts of a repo, with one data point per `github.dependabot.alert.severity`, `github.dependabot.alert.ecosystem` and `github.dependabot.alert.scope` that has an open alert. A combination with no open alert SHALL have no data point. A repo with more than 100 open alerts SHALL be counted in full, read in pages.

#### Scenario: Alerts in several combinations

- **WHEN** a repo has two open critical npm runtime alerts, one high maven development alert and no other
- **THEN** the gauge is 2 for `critical`, `npm`, `runtime` and 1 for `high`, `maven`, `development`, with no other data point for the repo

#### Scenario: More than 100 open alerts

- **WHEN** a repo has 250 open alerts
- **THEN** the exporter reads three pages and the data points add up to 250

#### Scenario: Closed alerts disappear

- **WHEN** the last open alert of a combination is fixed or dismissed
- **THEN** the next cycle exports no data point for that combination

### Requirement: Alert value mappings

The severity, ecosystem and scope attributes SHALL be closed enums declared in the registry. GitHub's `MODERATE` SHALL be `medium`. A severity outside the enum, `UNKNOWN` or missing SHALL be `low`, an ecosystem outside it or missing `other`, and a missing scope `runtime`.

#### Scenario: Enum values

- **WHEN** the registry is read
- **THEN** severity is `critical`, `high`, `medium` or `low`, ecosystem is `actions`, `composer`, `erlang`, `go`, `maven`, `npm`, `nuget`, `pip`, `pub`, `rubygems`, `rust`, `swift` or `other`, and scope is `runtime` or `development`

#### Scenario: Moderate is medium

- **WHEN** an open alert has the severity `MODERATE`
- **THEN** it is counted under `github.dependabot.alert.severity="medium"`

#### Scenario: Unknown ecosystem and severity

- **WHEN** an open alert has an ecosystem GitHub added after the registry, and the severity `UNKNOWN`
- **THEN** it is counted under `github.dependabot.alert.ecosystem="other"` and `github.dependabot.alert.severity="low"`

#### Scenario: Missing scope

- **WHEN** an open alert has no dependency scope
- **THEN** it is counted under `github.dependabot.alert.scope="runtime"`

### Requirement: Oldest open alert age

When the setting is on, the system SHALL export gauge `github.dependabot.alert.age`, the age in seconds of the oldest open alert of a repo, with one data point per `github.dependabot.alert.severity` that has an open alert. The age is the time since the alert's `createdAt` when the exporter reads it. A severity with no open alert SHALL have no data point.

#### Scenario: Oldest per severity

- **WHEN** a repo has open high alerts created 3 days and 40 days ago and an open low alert created 1 day ago
- **THEN** `github.dependabot.alert.age` is about 40 days for `high` and about 1 day for `low`, with no data point for `critical` and `medium`

### Requirement: Alerts enabled gauge

When the setting is on, the system SHALL export gauge `github.dependabot.alerts.enabled` with one data point per repo collected in the cycle: 1 when the repo has Dependabot alerts enabled and the credential can read them, 0 otherwise.

#### Scenario: Alerts enabled

- **WHEN** a repo has `hasVulnerabilityAlertsEnabled` true and no open alert
- **THEN** `github.dependabot.alerts.enabled` is 1 and the repo has no `github.dependabot.alert.count` or `github.dependabot.alert.age` data point

#### Scenario: Alerts disabled

- **WHEN** a repo has `hasVulnerabilityAlertsEnabled` false
- **THEN** `github.dependabot.alerts.enabled` is 0 and the repo has no count or age data point

### Requirement: Alert failure isolation

A repo whose alerts are disabled, or whose alerts GitHub refuses to the credential with a `FORBIDDEN` error, SHALL export `github.dependabot.alerts.enabled` 0 and no count or age, and SHALL NOT fail its batch, the other repos of the batch or the other collectors. The exporter SHALL log a refused read once per repo and cycle at most, with the request's trace context, and SHALL NOT log a credential. Any other error on a repo SHALL fail that repo only, as in the other collectors.

#### Scenario: Forbidden repo in a batch

- **WHEN** one repo of a batch answers `FORBIDDEN` on `vulnerabilityAlerts` and the others succeed
- **THEN** that repo exports `github.dependabot.alerts.enabled` 0, the others export their counts, and no repo is reported failed

#### Scenario: Other error

- **WHEN** a repo of a batch answers a GraphQL error other than `FORBIDDEN` or a resource limit
- **THEN** that repo is reported failed and exports no Dependabot series that cycle, and the others export theirs

### Requirement: Alert reads share the target's budget

The collector SHALL run its batches through the target's shared limiter, read `graphql_batch_size` repos per query, and record each batch as a `github_exporter.batch` span under a `github_exporter.collect` span with `github_exporter.collector` `dependabot`.

#### Scenario: Batches use the limiter

- **WHEN** a target with `concurrency: 2` collects 100 repos with the setting on
- **THEN** no more than 2 of its Dependabot batches run at the same time, within the limit of its other collectors
