# milestone-collection Specification

## Purpose

Defines how the exporter reads the open milestones of each repo, and those closed in the last 30 days, behind `collection.milestones`, and records their item counts and due dates as the `github.milestone.*` gauges, refreshed every cycle, with a Milestones row on the KPI dashboard.

## Requirements

### Requirement: Milestones setting

The system SHALL read the boolean `collection.milestones` at the top level as the default for every target, and `collection.milestones` on a target as its override. The default SHALL be `false`. A non-boolean value SHALL fail startup. When it is false for a target, the target SHALL read no milestone and export no `github.milestone.*` series.

#### Scenario: Setting default off

- **WHEN** neither the top level nor the target sets `collection.milestones`
- **THEN** the target exports no `github.milestone.*` series and sends no query that reads a milestone

#### Scenario: Setting target override

- **WHEN** the top level sets `collection.milestones: true` and a target sets `collection.milestones: false`
- **THEN** that target exports no `github.milestone.*` series and the other targets do

#### Scenario: Setting invalid value

- **WHEN** `collection.milestones` is set to `maybe`
- **THEN** startup fails with an error naming `milestones`

### Requirement: Milestone item counts

When the setting is on, the system SHALL export, for each open milestone of each repo collected in the cycle and for each milestone closed within the last 30 days, the gauge `github.milestone.items` (unit `{item}`) with `exporter.target`, `vcs.owner.name`, `vcs.repository.name`, `github.milestone.number`, `github.milestone.title`, `github.milestone.item.kind` (`issue` or `pull_request`) and `github.milestone.item.state` (`open`, `closed` or `merged`). It SHALL export five data points per milestone: issues `open` and `closed`, and pull requests `open`, `closed` and `merged`. A state with no item SHALL be exported as 0. `merged` SHALL be exported for pull requests only.

#### Scenario: Counts of a milestone

- **WHEN** milestone 3, titled "v2.0", has 4 open issues, 10 closed issues, 2 open pull requests, 7 merged pull requests and 1 closed pull request
- **THEN** its five `github.milestone.items` points are 4, 10, 2, 7 and 1 with the kind and state of each

#### Scenario: Empty milestone

- **WHEN** an open milestone has no issue and no pull request
- **THEN** it exports its five `github.milestone.items` points, each 0

#### Scenario: Merged only for pull requests

- **WHEN** a milestone is exported
- **THEN** no `github.milestone.items` point has `github.milestone.item.kind` `issue` with `github.milestone.item.state` `merged`

### Requirement: Milestone due date

When the setting is on, the system SHALL export the gauge `github.milestone.due` (unit `s`) with `exporter.target`, `vcs.owner.name`, `vcs.repository.name`, `github.milestone.number` and `github.milestone.title`, whose value is the milestone's `dueOn` in Unix seconds, for each exported milestone that has a due date. A milestone without a due date SHALL have no `github.milestone.due` data point.

#### Scenario: Milestone with a due date

- **WHEN** an open milestone is due on 2026-12-31T00:00:00Z
- **THEN** its `github.milestone.due` is 1798675200

#### Scenario: Milestone without a due date

- **WHEN** an open milestone has no due date
- **THEN** it has no `github.milestone.due` data point and its `github.milestone.items` points are exported

### Requirement: Recently closed milestones

The collector SHALL export a milestone closed within the last 30 days as it exports an open one, and SHALL NOT export a milestone closed earlier. It SHALL read closed milestones newest first by update time and stop at the first one whose update time is older than 30 days. It SHALL read the closed milestones of a repo only when the repo's most recently updated closed milestone was updated within the last 30 days.

#### Scenario: Milestone closed recently

- **WHEN** a milestone was closed 5 days ago
- **THEN** its `github.milestone.items` points are exported with its final counts

#### Scenario: Milestone closed long ago

- **WHEN** a milestone was closed 40 days ago
- **THEN** it has no `github.milestone.*` series

#### Scenario: Closed milestones read newest first

- **WHEN** a repo has closed milestones updated 2, 10, 45 and 60 days ago
- **THEN** the first two are exported, the others are not, and no page is read after the one that holds the 45-day-old milestone

#### Scenario: Nothing closed recently

- **WHEN** the most recently updated closed milestone of a repo was updated 90 days ago
- **THEN** the collector sends no closed-milestone query for that repo

### Requirement: Open milestone paging

A repo with more open milestones than a page of 25 SHALL have all of them exported: the collector SHALL continue past the first page with queries of its own, one repo each.

#### Scenario: More than one page of open milestones

- **WHEN** a repo has 130 open milestones
- **THEN** all 130 export their `github.milestone.items` points

### Requirement: Series lifecycle

The collector SHALL export the milestones of the latest cycle only. A milestone that is no longer open and was not closed in the last 30 days, a deleted milestone, and every milestone of a repo that leaves discovery SHALL have no `github.milestone.*` series from the next cycle. A milestone whose title changes SHALL export new series with the new title, and the series with the old title SHALL end. A repo whose read fails SHALL export no `github.milestone.*` series that cycle, SHALL be counted in the failed repos of the collector's `github_exporter.collect` span, and SHALL NOT fail the other repos of its batch or the other collectors.

#### Scenario: Milestone ages out

- **WHEN** a milestone closed 29 days ago is read, and 2 days later is read again
- **THEN** the first cycle exports its series and the second does not

#### Scenario: Milestone renamed

- **WHEN** milestone 3 is renamed from "v2" to "v2.0"
- **THEN** the next cycle exports series with `github.milestone.title` "v2.0" and none with "v2"

#### Scenario: One repo fails

- **WHEN** one repo of a batch answers a GraphQL error and the others succeed
- **THEN** that repo is reported failed and exports no `github.milestone.*` series that cycle, and the others export theirs

### Requirement: Milestone reads share the target's budget

The collector SHALL run its batches through the target's shared limiter, read `graphql_batch_size` repos per query, and record each batch as a `github_exporter.batch` span under a `github_exporter.collect` span with `github_exporter.collector` `milestones`. A repo without a usable batched result SHALL be read again with a query of its own. It SHALL need no permission beyond the Issues read and Pull requests read every target requires.

#### Scenario: Batches use the limiter

- **WHEN** a target with `concurrency: 2` collects 100 repos with the setting on
- **THEN** no more than 2 of its milestone batches run at the same time, within the limit of its other collectors

#### Scenario: Permission check unchanged

- **WHEN** the setting is on and the credential has Issues read and Pull requests read
- **THEN** the startup permission check passes with no requirement added

### Requirement: Milestones dashboard row

The KPI dashboard (`dashboards/github-activity.json`) SHALL have a "Milestones" row with a panel of the progress of each milestone, the items closed or merged against all its items, and a panel of the overdue milestones, those whose due date is before the current time and that still have open items, so a milestone that was closed on time is not overdue, each filtered by the `job`, `target`, `org` and `repo` variables. The panels have data only for targets with `collection.milestones`.

#### Scenario: Row with the setting on

- **WHEN** a target sets `collection.milestones` and the KPI dashboard is imported into Grafana
- **THEN** every panel of the Milestones row shows data for the milestones of the target

#### Scenario: Setting off

- **WHEN** no target sets `collection.milestones`
- **THEN** every panel of the Milestones row has no data, and the other rows are unchanged
