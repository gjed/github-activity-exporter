## ADDED Requirements

### Requirement: PR items setting

The system SHALL read the boolean `collection.pr_items` at the top level as the default for every target, and `collection.pr_items` on a target as its override. The default SHALL be `false`. A non-boolean value SHALL fail startup. When it is false for a target, the target SHALL export no `vcs.change.duration`, `vcs.change.time_to_approval` or `vcs.change.time_to_merge` series, and its open and event scan queries SHALL be the same as without the setting. The setting SHALL be independent of `collection.issue_items`.

#### Scenario: Items default off

- **WHEN** neither the top level nor the target sets `collection.pr_items`
- **THEN** the target exports no `vcs.change.duration`, `vcs.change.time_to_approval` or `vcs.change.time_to_merge` series and its open scan and event scan queries read neither `title` nor the approving reviews

#### Scenario: Items target override

- **WHEN** the top level sets `collection.pr_items: true` and a target sets `collection.pr_items: false`
- **THEN** that target exports no per-PR series and the other targets do

#### Scenario: Items invalid value

- **WHEN** `collection.pr_items` is set to `maybe`
- **THEN** startup fails with an error naming `pr_items`

#### Scenario: Items on, issue items off

- **WHEN** `collection.pr_items` is on and `collection.issue_items` is off
- **THEN** the target exports the per-PR series and sends exactly the issue requests it sends without `collection.pr_items`

### Requirement: Open PR duration series

When `collection.pr_items` is on for a target, the system SHALL export gauge `vcs.change.duration` (unit `s`), one data point per open selected PR, with value the seconds from the PR's creation to the open scan, and with `exporter.target`, `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full`, `vcs.change.id` (the PR number), `vcs.change.title`, `vcs.ref.head.name` and `vcs.change.state` (`open`, or `wip` for a draft PR). With `collection.pr_author` on, the data point SHALL also carry `github.pr.author`, and SHALL NOT carry it otherwise. The open scan SHALL read the title with the PRs it already reads, so the setting SHALL NOT add a request.

#### Scenario: Open and draft PR

- **WHEN** the setting is on and a repo has open PR 7 titled "Fix it" on branch `fix-it` created two hours ago, and draft PR 8
- **THEN** `vcs.change.duration` has a data point of about 7200 with `vcs.change.id="7"`, `vcs.change.title="Fix it"`, `vcs.ref.head.name="fix-it"` and `vcs.change.state="open"`, and a data point for PR 8 with `vcs.change.state="wip"`

#### Scenario: Closed PR has no series

- **WHEN** PR 7 is merged before the next cycle
- **THEN** `vcs.change.duration` has no data point for PR 7 from that cycle on

#### Scenario: Title edit

- **WHEN** the title of an open PR changes between two cycles
- **THEN** the data point with the old `vcs.change.title` ends and one with the new title starts

#### Scenario: Author attribute

- **WHEN** the setting and `collection.pr_author` are on
- **THEN** each `vcs.change.duration` data point carries the PR's `github.pr.author`, and without `collection.pr_author` none does

#### Scenario: Deleted author with items

- **WHEN** the setting and `collection.pr_author` are on and a PR's author account was deleted
- **THEN** its data points have no `github.pr.author`

#### Scenario: No extra request with items

- **WHEN** the setting is turned on
- **THEN** the open scan and the event scan send the same number of requests per cycle as before

### Requirement: PR time to approval series

When `collection.pr_items` is on, the system SHALL export gauge `vcs.change.time_to_approval` (unit `s`), one data point per open selected PR that has an approving review, with value the seconds from the PR's creation to the submission of its first approving review, and with the attributes of `vcs.change.duration` except `vcs.change.state`, including `github.pr.author` as there. An open PR with no approving review SHALL have no data point.

#### Scenario: Approved PR

- **WHEN** an open PR was created at 10:00 and its first approving review was submitted at 12:30
- **THEN** its `vcs.change.time_to_approval` is 9000

#### Scenario: PR without approval

- **WHEN** an open PR has no approving review
- **THEN** it has a `vcs.change.duration` data point and no `vcs.change.time_to_approval` data point

### Requirement: PR time to merge series

When `collection.pr_items` is on, the system SHALL export gauge `vcs.change.time_to_merge` (unit `s`), one data point per selected PR merged in the last 30 days that the collector saw merge, with value the seconds from creation to merge, and with the attributes of `vcs.change.time_to_approval`. It SHALL take the PRs from the event scan, with no further scan, and keep each until 30 days after its merge, then drop it. The retention SHALL be in memory: a restart SHALL empty it, and the collector SHALL NOT read PRs merged before its previous cycle window. The data points of a repo that leaves discovery SHALL end.

#### Scenario: PR merged in the window

- **WHEN** the setting is on and an event scan sees PR 9, created at 10:00, merged at 13:00
- **THEN** `vcs.change.time_to_merge` has a data point of 10800 for PR 9 in that cycle and in every later cycle until 30 days after its merge

#### Scenario: Series expires

- **WHEN** 30 days have passed since PR 9 merged
- **THEN** `vcs.change.time_to_merge` has no data point for PR 9

#### Scenario: Restart

- **WHEN** the exporter restarts
- **THEN** `vcs.change.time_to_merge` is empty until PRs merge in a later cycle, and a PR merged before the restart never has a data point

#### Scenario: Filters apply

- **WHEN** a PR merged in the window does not pass the PR filters
- **THEN** it has no `vcs.change.time_to_merge` data point

### Requirement: Open scan query with items

When `collection.pr_items` is on, the open scan SHALL read, in addition to the fields it reads without it, each PR's `title` and `reviews(states: APPROVED, first: 1) { nodes { submittedAt } }` under the alias `approved`, and the event scan SHALL read each PR's `title`. The page size SHALL be unchanged: 100 PRs, or 25 with `collection.pr_checks`.

#### Scenario: Query without items

- **WHEN** `collection.pr_items` is off
- **THEN** the open scan and event scan queries are the same as before the setting
