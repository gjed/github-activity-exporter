# repo-metadata-collection Specification

## Purpose

Defines how the exporter reads the stars, forks, watchers, disk usage, languages and flags of each repo, behind `collection.repo_metadata`, and records them as the `github.repo.*` gauges, refreshed every cycle, with a Repository row on the KPI dashboard.

## Requirements

### Requirement: Repo metadata setting

The system SHALL read the boolean `collection.repo_metadata` at the top level as the default for every target, and `collection.repo_metadata` on a target as its override. The default SHALL be `false`. A non-boolean value SHALL fail startup. When it is false for a target, the target SHALL read no repo metadata field and export no `github.repo.*` series.

#### Scenario: Setting default off

- **WHEN** neither the top level nor the target sets `collection.repo_metadata`
- **THEN** the target exports no `github.repo.*` series and sends no query that reads a repo metadata field

#### Scenario: Setting target override

- **WHEN** the top level sets `collection.repo_metadata: true` and a target sets `collection.repo_metadata: false`
- **THEN** that target exports no `github.repo.*` series and the other targets do

#### Scenario: Setting invalid value

- **WHEN** `collection.repo_metadata` is set to `maybe`
- **THEN** startup fails with an error naming `repo_metadata`

### Requirement: Repo counts and size

When the setting is on, the system SHALL export, once per repo collected in the cycle, the gauges `github.repo.stars` (unit `{star}`, GraphQL `stargazerCount`), `github.repo.forks` (`{fork}`, `forkCount`), `github.repo.watchers` (`{watcher}`, `watchers.totalCount`, not the REST `watchers_count`, which copies the star count) and `github.repo.disk.usage` (`By`, GraphQL `diskUsage` in KB multiplied by 1024), each with `exporter.target`, `vcs.owner.name` and `vcs.repository.name`. A repo whose `diskUsage` is null SHALL have no `github.repo.disk.usage` data point.

#### Scenario: Counts of a repo

- **WHEN** a repo has 12 stars, 3 forks, 5 watchers and a `diskUsage` of 2048
- **THEN** its gauges are 12, 3, 5 and 2097152 bytes

#### Scenario: Watchers differ from stars

- **WHEN** a repo has 40 stars and 2 watchers
- **THEN** `github.repo.watchers` is 2

#### Scenario: Empty repo

- **WHEN** a repo's `diskUsage` is null
- **THEN** it has no `github.repo.disk.usage` data point and its other gauges are exported

### Requirement: Language sizes

When the setting is on, the system SHALL export gauge `github.repo.language.size` (unit `By`) with attribute `github.repo.language`, one data point per language among the 10 largest of the repo by size, the value being the bytes GitHub counts for it. A repo with no detected language SHALL have no data point.

#### Scenario: Top 10 languages

- **WHEN** a repo has 12 languages
- **THEN** `github.repo.language.size` has the 10 largest, and none for the two smallest

#### Scenario: No language

- **WHEN** a repo has no detected language
- **THEN** it has no `github.repo.language.size` data point and its other gauges are exported

### Requirement: Repo info gauge

When the setting is on, the system SHALL export gauge `github.repo.info` with value 1, once per repo collected in the cycle, with `github.repo.visibility` (`public`, `private` or `internal`, GraphQL's `PUBLIC`, `PRIVATE`, `INTERNAL` lowercased), and the boolean attributes `github.repo.archived` and `github.repo.template`. A visibility value outside the enum SHALL be exported as `private`.

#### Scenario: Visibility mapping

- **WHEN** repos have the visibility `PUBLIC`, `PRIVATE` and `INTERNAL`
- **THEN** their `github.repo.info` series have `github.repo.visibility` `public`, `private` and `internal`

#### Scenario: Flags

- **WHEN** a repo is archived and a template
- **THEN** its `github.repo.info` series has `github.repo.archived` true and `github.repo.template` true

### Requirement: Refresh and series lifecycle

The collector SHALL read every repo of the target in every collection cycle, `graphql_batch_size` repos per query, and export the values of the latest cycle. A repo that leaves discovery SHALL have no `github.repo.*` series from the next cycle. A repo whose read fails SHALL export no `github.repo.*` series that cycle, SHALL be counted in the failed repos of the collector's `github_exporter.collect` span, and SHALL NOT fail the other repos of its batch or the other collectors. A language that leaves a repo's 10 largest SHALL have no data point from the next cycle.

#### Scenario: Repo leaves discovery

- **WHEN** a repo is archived and discovery stops listing it
- **THEN** the next cycle exports no `github.repo.*` series for it

#### Scenario: One repo fails

- **WHEN** one repo of a batch answers a GraphQL error and the others succeed
- **THEN** that repo is reported failed and exports no `github.repo.*` series that cycle, and the others export theirs

#### Scenario: Values follow the repo

- **WHEN** a repo gains a star between two cycles
- **THEN** the next cycle exports the new `github.repo.stars`

### Requirement: Repo metadata reads share the target's budget

The collector SHALL run its batches through the target's shared limiter, read `graphql_batch_size` repos per query, and record each batch as a `github_exporter.batch` span under a `github_exporter.collect` span with `github_exporter.collector` `repo_metadata`. It SHALL need no permission beyond the Metadata read every target requires.

#### Scenario: Batches use the limiter

- **WHEN** a target with `concurrency: 2` collects 100 repos with the setting on
- **THEN** no more than 2 of its repo metadata batches run at the same time, within the limit of its other collectors

#### Scenario: Permission check unchanged

- **WHEN** the setting is on and the credential has Metadata read
- **THEN** the startup permission check passes with no requirement added

### Requirement: Repository dashboard row

The KPI dashboard (`dashboards/github-activity.json`) SHALL have a "Repository" row with panels for stars, forks and watchers per repo, disk usage per repo and the language mix (bytes per `github.repo.language`), each filtered by the `job`, `target`, `org` and `repo` variables. The panels have data only for targets with `collection.repo_metadata`.

#### Scenario: Row with the setting on

- **WHEN** a target sets `collection.repo_metadata` and the KPI dashboard is imported into Grafana
- **THEN** every panel of the Repository row shows data for the repos of the target

#### Scenario: Setting off

- **WHEN** no target sets `collection.repo_metadata`
- **THEN** every panel of the Repository row has no data, and the other rows are unchanged
