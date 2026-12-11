# issue-collection Specification

## Purpose

Defines how the exporter reads a repository's issues and turns them into `github.issue.count` and `github.issue.age`, honouring the issue filters, without fetching pull requests.

## Requirements

### Requirement: Issues only

Issue collection SHALL request issues only. It SHALL NOT fetch pull requests, so its cost per repo SHALL NOT grow with the repo's pull request history.

#### Scenario: Repo with many PRs and few issues

- **WHEN** a repo has thousands of pull requests and a handful of issues, and no title pattern is configured
- **THEN** the repo is read within its batch's request, plus one request per further 100 repo labels, and no pull request is returned by any request

### Requirement: Issue counts and age

`github.issue.count` SHALL report, per repo, the number of issues per state and per label, counted over issues that pass the issue filters. `github.issue.age` SHALL report the age of the oldest open issue that passes the filters. A state or label with no matching issue SHALL NOT be emitted.

#### Scenario: Same values as the REST listing

- **WHEN** the collector runs against a repo
- **THEN** every `github.issue.count` and `github.issue.age` value equals the value computed from listing all the repo's issues and counting them

### Requirement: Issue state filter

When `filters.issues.states` is set, only issues in those states SHALL be counted, for both state and label counts, and `github.issue.age` SHALL be emitted only when `open` is among them.

#### Scenario: Closed only

- **WHEN** a target sets `filters.issues.states: [closed]`
- **THEN** no `github.issue.count{github.issue.state="open"}` and no `github.issue.age` is emitted, and label counts include closed issues only

### Requirement: Issue title exclusion

When `filters.issues.exclude_title_patterns` is set, issues whose title matches any pattern SHALL be excluded from every issue count and from `github.issue.age`.

#### Scenario: Excluded oldest issue

- **WHEN** the oldest open issue's title matches an exclusion pattern
- **THEN** it is not counted and `github.issue.age` reports the oldest open issue that does not match

### Requirement: Issue items setting

The system SHALL read the boolean `collection.issue_items` at the top level as the default for every target, and `collection.issue_items` on a target as its override. The default SHALL be `false`. A non-boolean value SHALL fail startup. When it is false for a target, the target SHALL export no `github.issue.open.duration` series and the issue collector SHALL send exactly the requests it sends without the setting. The setting SHALL be independent of `collection.pr_items`.

#### Scenario: Items default off

- **WHEN** neither the top level nor the target sets `collection.issue_items`
- **THEN** the target exports no `github.issue.open.duration` series and pages no issue

#### Scenario: Items target override

- **WHEN** the top level sets `collection.issue_items: true` and a target sets `collection.issue_items: false`
- **THEN** that target exports no `github.issue.open.duration` series and the other targets do

#### Scenario: Items invalid value

- **WHEN** `collection.issue_items` is set to `maybe`
- **THEN** startup fails with an error naming `issue_items`

#### Scenario: PR items on, issue items off

- **WHEN** `collection.pr_items` is on and `collection.issue_items` is off
- **THEN** the issue collector sends exactly the requests it sends without `collection.pr_items`

### Requirement: Open issue duration series

When `collection.issue_items` is on, the system SHALL export gauge `github.issue.open.duration` (unit `s`), one data point per open issue of each repo that passes the issue filters, with value the seconds from the issue's creation to the read, and with `exporter.target`, `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full`, `github.issue.number` and `github.issue.title`. It SHALL carry no label. The collector SHALL page every open issue of each repo, 100 per request, in addition to the requests of the counts, so the setting SHALL add one request per 100 open issues per repo per cycle, and at least one per repo. An issue that is closed SHALL have no data point from the next cycle. A repo whose listing fails SHALL be reported failed and SHALL export neither issue counts nor item series that cycle.

#### Scenario: Open issues listed

- **WHEN** the setting is on and a repo has open issue 12 titled "Crash" created three hours ago
- **THEN** `github.issue.open.duration` has a data point of about 10800 with `github.issue.number="12"` and `github.issue.title="Crash"`

#### Scenario: Request count

- **WHEN** the setting is on and a repo has 250 open issues
- **THEN** the item listing sends 3 requests for that repo

#### Scenario: Closed issue has no series

- **WHEN** open issue 12 is closed before the next cycle
- **THEN** `github.issue.open.duration` has no data point for issue 12 from that cycle on

#### Scenario: Filters apply

- **WHEN** an open issue's title matches `filters.issues.exclude_title_patterns`, or `filters.issues.states` does not include `open`
- **THEN** it has no `github.issue.open.duration` data point

#### Scenario: Title edit

- **WHEN** the title of an open issue changes between two cycles
- **THEN** the data point with the old `github.issue.title` ends and one with the new title starts
