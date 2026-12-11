## ADDED Requirements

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
