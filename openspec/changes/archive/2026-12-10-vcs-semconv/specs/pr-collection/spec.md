# Spec Delta

## ADDED Requirements

### Requirement: Open PR count follows the OTel vcs conventions

The system SHALL export the open PR count as the OTel semantic convention metric `vcs.change.count` (updowncounter, unit `{change}`), not as `github.pr.count`. Each data point SHALL carry `vcs.change.state` (`open`, or `wip` for a draft PR), `vcs.owner.name`, `vcs.repository.name` and `vcs.repository.url.full`, plus `exporter.target`, `github.pr.label` where it counts a label, and `github.pr.author` when `collection.pr_author` is on.

#### Scenario: Draft PR is wip

- **WHEN** a repo has one open PR and one draft PR
- **THEN** `vcs.change.count` is 1 with `vcs.change.state="open"` and 1 with `vcs.change.state="wip"`, and no point carries `vcs.change.state="draft"`

#### Scenario: Other open gauges keep github.pr.state

- **WHEN** a repo has a draft PR
- **THEN** `github.pr.open.by_age` and `github.pr.checks` still carry `github.pr.state="draft"` and neither carries `vcs.change.state`

### Requirement: Repository URL on the PR count

`vcs.repository.url.full` SHALL be the repository's web URL as the GitHub server of the target reports it in the open scan's GraphQL response, without the `.git` extension, one value per repo. A GitHub Enterprise Server target SHALL report its own host, never `github.com`. The URL SHALL NOT cost a request: it is a field of the open scan's existing query, and it is available for a repo named in `repos:` as for a discovered one. Only `vcs.change.count` SHALL carry it.

#### Scenario: GitHub Enterprise host

- **WHEN** the server of a target answers the open scan with the repository URL `https://ghe.example.com/acme/api`
- **THEN** every `vcs.change.count` point of `acme/api` carries `vcs.repository.url.full="https://ghe.example.com/acme/api"`

#### Scenario: Explicit repo

- **WHEN** a target lists `acme/api` under `repos:` and runs no discovery
- **THEN** its `vcs.change.count` points carry `vcs.repository.url.full` from the open scan

#### Scenario: No extra request for the URL

- **WHEN** a cycle records `vcs.change.count`
- **THEN** the number of GraphQL requests per repo is the same as before the URL was added

## MODIFIED Requirements

### Requirement: Open PR state gauges without cap

Each cycle SHALL read every open PR of a repo (drafts included), with no per-repo limit, and export `vcs.change.count` for `vcs.change.state` `open` and `wip` (a draft PR) only, `github.pr.age` and `github.pr.review_status` from the selected PRs. `vcs.change.count` SHALL NOT report `closed` or `merged`.

#### Scenario: Repo with more than 500 open PRs

- **WHEN** a repo has 1200 open selected PRs
- **THEN** `vcs.change.count{vcs.change.state="open"}` is 1200

#### Scenario: No closed or merged totals

- **WHEN** a repo has closed and merged PRs
- **THEN** no `vcs.change.count` data point carries `vcs.change.state` `closed` or `merged`

### Requirement: PR event counters

The exporter SHALL increment counter `github.pr.created` once per selected PR created in the event window, `github.pr.merged` once per selected PR merged in it, and `github.pr.closed` once per selected PR closed without merge in it, each with attributes `exporter.target`, `vcs.owner.name` and `vcs.repository.name`. Counters SHALL reset only on restart.

#### Scenario: Merge counted

- **WHEN** a selected PR is merged inside the event window
- **THEN** `github.pr.merged` for its repo increases by 1 and `github.pr.closed` does not change

#### Scenario: Close without merge counted

- **WHEN** a selected PR is closed without merge inside the event window
- **THEN** `github.pr.closed` for its repo increases by 1

#### Scenario: Created counted

- **WHEN** a selected PR is created inside the event window
- **THEN** `github.pr.created` for its repo increases by 1

### Requirement: PR size histograms

The exporter SHALL record histograms `github.pr.lines.added` and `github.pr.lines.removed`, unit `{line}`, with the PR's additions and deletions, once per selected PR merged or closed in the event window, on the same events and with the same dedup as `github.pr.close.duration`, with attributes `exporter.target`, `vcs.owner.name` and `vcs.repository.name`. Recording SHALL NOT add a GraphQL request.

#### Scenario: Merge recorded

- **WHEN** a selected PR with 120 additions and 30 deletions is merged inside the event window
- **THEN** `github.pr.lines.added` records 120 and `github.pr.lines.removed` records 30 for its repo, once

#### Scenario: Size recorded once across cycles

- **WHEN** a PR merged at time M is visible in two consecutive successful cycles
- **THEN** each size histogram records it exactly once

#### Scenario: Concurrent repos

- **WHEN** a target collects its repos with concurrency greater than 1
- **THEN** each merged or closed PR is recorded once, as with concurrency 1

#### Scenario: First cycle records no sizes

- **WHEN** a repo is collected for the first time
- **THEN** neither size histogram records a value for it

#### Scenario: No extra request

- **WHEN** a cycle records PR sizes
- **THEN** the number of GraphQL requests per repo is the same as without the size histograms

### Requirement: PR author attribute

When `collection.pr_author` is on for a target, `vcs.change.count`, `github.pr.created`, `github.pr.merged`, `github.pr.closed`, `github.pr.automerged`, `github.pr.lines.added`, `github.pr.lines.removed` and `github.pr.close.duration` SHALL carry `github.pr.author`, the PR author's login exactly as the GraphQL API returns it. A PR without an author SHALL be recorded without the attribute. `github.pr.age` and `github.pr.review_status` SHALL NOT carry it. When off, no PR metric SHALL carry it, and every PR metric SHALL export the same series and values as before the attribute was added to the counters and the gauge.

The event counters (`github.pr.created`, `github.pr.merged`, `github.pr.closed` and `github.pr.automerged`) SHALL keep being added to at every successful cycle of a repo, with zero when nothing happened. With the setting on, that SHALL hold for the series without the attribute and for every author with an open PR in the repo or an event in the window.

#### Scenario: Author recorded

- **WHEN** the setting is on and user `alice` merges a PR
- **THEN** the three histograms and `github.pr.merged` record it with `github.pr.author="alice"`

#### Scenario: Bot login verbatim

- **WHEN** the setting is on and the Renovate GitHub App authors a merged PR
- **THEN** the histograms and the counters record `github.pr.author="renovate"`, while the `authors` filter still matches it as `renovate[bot]`

#### Scenario: Deleted author

- **WHEN** the setting is on and a merged PR's author account was deleted
- **THEN** the histograms and the counters record it without `github.pr.author`

#### Scenario: Open PR gauge by author

- **WHEN** the setting is on and a repo has open PRs by two authors
- **THEN** `vcs.change.count` reports a series per author for each state and label

#### Scenario: Counters exist before their first event

- **WHEN** the setting is on, a repo's first cycle records no events and `renovate` has an open PR in it
- **THEN** `github.pr.created`, `github.pr.merged`, `github.pr.closed` and `github.pr.automerged` have a series with `github.pr.author="renovate"` and value 0

#### Scenario: Setting off

- **WHEN** the setting is off
- **THEN** no metric carries `github.pr.author` and every pre-existing PR metric keeps its attributes and values

#### Scenario: Automerged series exists at zero

- **WHEN** a repo's first cycle records no events and the setting is off
- **THEN** `github.pr.automerged` has a series without `github.pr.author` and value 0

### Requirement: Open PR age buckets

The system SHALL export gauge `github.pr.open.by_age`, the number of open selected PRs of a repo per age bucket, from the open scan and with no extra request. The age is the time since the PR's `createdAt` when the open scan reads it. The buckets SHALL be fixed: `<1d`, `1-7d`, `7-30d`, `30-90d` and `90d+`, each including its lower bound and excluding its upper bound. Each data point SHALL carry `github.pr.age_bucket` and `github.pr.state` (`open` or `draft`), and a data point per label SHALL carry `github.pr.label` as `vcs.change.count` does. A bucket with no PR SHALL have no data point. The gauge SHALL NOT carry `github.pr.author`. Its presence SHALL NOT change the series or values of any other metric.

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
