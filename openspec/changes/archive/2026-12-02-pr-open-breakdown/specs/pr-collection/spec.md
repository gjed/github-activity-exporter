## ADDED Requirements

### Requirement: Open PR age buckets

The system SHALL export gauge `github.pr.open.by_age`, the number of open selected PRs of a repo per age bucket, from the open scan and with no extra request. The age is the time since the PR's `createdAt` when the open scan reads it. The buckets SHALL be fixed: `<1d`, `1-7d`, `7-30d`, `30-90d` and `90d+`, each including its lower bound and excluding its upper bound. Each data point SHALL carry `github.pr.age_bucket` and `github.pr.state` (`open` or `draft`), and a data point per label SHALL carry `github.pr.label` as `github.pr.count` does. A bucket with no PR SHALL have no data point. The gauge SHALL NOT carry `github.pr.author`. Its presence SHALL NOT change the series or values of any other metric.

#### Scenario: PRs in several buckets

- **WHEN** a repo has open PRs of 2 hours, 3 days and 100 days
- **THEN** `github.pr.open.by_age` is 1 for each of `<1d`, `1-7d` and `90d+`, with `github.pr.state="open"`

#### Scenario: Bucket boundaries

- **WHEN** open PRs are 1 day, 7 days, 30 days and 90 days old, and each one second younger
- **THEN** the older ones are in `1-7d`, `7-30d`, `30-90d` and `90d+`, and the younger ones in `<1d`, `1-7d`, `7-30d` and `30-90d`

#### Scenario: State and label dimensions

- **WHEN** a repo has a draft PR of 2 days with the label `renovate`
- **THEN** `github.pr.open.by_age` has a point with `1-7d`, `github.pr.state="draft"` and no label, and one with the same and `github.pr.label="renovate"`

#### Scenario: Author setting does not split it

- **WHEN** `collection.pr_author` is on
- **THEN** `github.pr.open.by_age` carries no `github.pr.author`

#### Scenario: No request for the age

- **WHEN** a cycle records the age buckets
- **THEN** the open scan's queries are the same as before the gauge

### Requirement: PR checks setting

The system SHALL read the boolean `collection.pr_checks` at the top level as the default for every target, and `collection.pr_checks` on a target as its override. The default SHALL be `false`. A non-boolean value SHALL fail startup.

#### Scenario: Checks default off

- **WHEN** neither the top level nor the target sets `collection.pr_checks`
- **THEN** the target exports no `github.pr.checks` series and reads no checks field

#### Scenario: Checks target override

- **WHEN** the top level sets `collection.pr_checks: true` and a target sets `collection.pr_checks: false`
- **THEN** that target exports no `github.pr.checks` series and the other targets do

#### Scenario: Checks invalid value

- **WHEN** `collection.pr_checks` is set to `maybe`
- **THEN** startup fails with an error naming `pr_checks`

### Requirement: PR checks and mergeability gauge

When `collection.pr_checks` is on for a target, the open scan SHALL read each open PR's `mergeable` and the `state` of its head commit's `statusCheckRollup`, and the system SHALL export gauge `github.pr.checks`, the number of open selected PRs per `github.pr.checks_state`, `github.pr.mergeable`, `github.pr.state` and, per label, `github.pr.label`, as `github.pr.open.by_age` does. `github.pr.checks_state` SHALL be `success`, `failure`, `pending` or `error` for the rollup states `SUCCESS`, `FAILURE`, `PENDING` and `ERROR`, `pending` for `EXPECTED`, and `none` for a PR whose head commit has no rollup. `github.pr.mergeable` SHALL be `mergeable`, `conflicting` or `unknown` for `MERGEABLE`, `CONFLICTING` and `UNKNOWN`. A combination with no PR SHALL have no data point. The gauge SHALL NOT carry `github.pr.author`. When off, no metric SHALL carry `github.pr.checks_state` or `github.pr.mergeable`, and every other metric SHALL export the same series and values as before.

#### Scenario: Checks and mergeability recorded

- **WHEN** the setting is on and an open PR has a failing rollup and a merge conflict
- **THEN** `github.pr.checks` is 1 with `github.pr.checks_state="failure"` and `github.pr.mergeable="conflicting"`

#### Scenario: PR without checks

- **WHEN** the setting is on and an open PR's head commit has no status check rollup
- **THEN** it is recorded with `github.pr.checks_state="none"`

#### Scenario: Expected check

- **WHEN** the setting is on and the rollup state is `EXPECTED`
- **THEN** the PR is recorded with `github.pr.checks_state="pending"`

#### Scenario: Mergeability not computed yet

- **WHEN** the setting is on and GitHub reports `UNKNOWN`
- **THEN** the PR is recorded with `github.pr.mergeable="unknown"`

#### Scenario: Checks setting off

- **WHEN** the setting is off
- **THEN** no `github.pr.checks` data point is exported, and the open scan and the event scan send the same queries as before

### Requirement: Open scan query with checks

With `collection.pr_checks` on, the open scan SHALL page 25 PRs per request and read `mergeable` and `commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }` in addition to its fields. The event scan SHALL keep its query and its page size of 100 in every case. With the setting off, the open scan SHALL keep its query and page size of 100.

#### Scenario: Open scan pages

- **WHEN** the setting is on and a repo has 60 open PRs
- **THEN** the open scan reads them in 3 requests of at most 25 and counts all 60

#### Scenario: Event scan unchanged

- **WHEN** the setting is on
- **THEN** the event scan's query does not contain `statusCheckRollup` or `mergeable` and requests 100 PRs per page
