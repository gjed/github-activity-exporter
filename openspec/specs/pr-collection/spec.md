# pr-collection Specification

## Purpose

Defines which pull requests a target selects and how the exporter turns them into open-state gauges and created/merged/closed event counters without truncation or double counting.

## Requirements

### Requirement: PR author filter

A target SHALL accept `filters.prs.authors`, a list of logins. When non-empty, only PRs whose author login matches one entry, case-insensitively, SHALL be selected. GitHub App bot authors SHALL be matched by their REST login with the `[bot]` suffix (for example `renovate[bot]`).

#### Scenario: Bot author selected

- **WHEN** `authors` is `[renovate[bot]]` and a PR is authored by the Renovate GitHub App
- **THEN** the PR is selected

#### Scenario: Other author dropped

- **WHEN** `authors` is `[renovate[bot]]` and a PR is authored by user `alice`
- **THEN** the PR is not selected

#### Scenario: Self-hosted user author selected

- **WHEN** `authors` is `[renovate-bot]` and a PR is authored by user `renovate-bot`
- **THEN** the PR is selected

### Requirement: PR head branch prefix filter

A target SHALL accept `filters.prs.head_branch_prefix`, a string. When non-empty, only PRs whose head branch name starts with it (case-sensitive) SHALL be selected.

#### Scenario: Matching branch selected

- **WHEN** `head_branch_prefix` is `renovate/` and a PR's head branch is `renovate/go-1.x`
- **THEN** the PR is selected

#### Scenario: Non-matching branch dropped

- **WHEN** `head_branch_prefix` is `renovate/` and a PR's head branch is `feature/login`
- **THEN** the PR is not selected

### Requirement: Combined PR filters

All configured PR filters (`authors`, `head_branch_prefix`, `include_labels`, `exclude_labels`, `states`) SHALL be applied together: a PR is selected only if it passes every non-empty filter. The selection SHALL apply to every PR metric, including event counters. `states` SHALL be evaluated against the PR's current state.

#### Scenario: Label filter selects

- **WHEN** `include_labels` is `[renovate]` and a PR carries label `Renovate`
- **THEN** the PR is selected

#### Scenario: Exclude label wins

- **WHEN** `include_labels` is `[renovate]`, `exclude_labels` is `[wip]` and a PR carries both labels
- **THEN** the PR is not selected

#### Scenario: Filter applies to event counters

- **WHEN** `authors` is `[renovate[bot]]` and a PR by `alice` is merged within the event window
- **THEN** `github.pr.merged` is not incremented for it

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

### Requirement: Event window

For a repo, a cycle's event window SHALL be `(max(lookback cutoff, start of the repo's previous successful cycle), start of the current cycle]`, with the lookback cutoff 30 days before the current cycle start. PRs SHALL be read by last update, newest first, back to the previous cycle's window start, and pagination SHALL stop there. A repo's first successful cycle SHALL record no events.

#### Scenario: Pagination stops at window start

- **WHEN** the previous cycle's window started at T and a page ends with a PR last updated before T
- **THEN** no further page is requested for that repo

#### Scenario: Lookback caps the window

- **WHEN** the repo's previous successful cycle was 40 days ago
- **THEN** only events within the last 30 days are recorded

#### Scenario: First cycle records no events

- **WHEN** a repo is collected for the first time
- **THEN** `github.pr.created`, `github.pr.merged`, `github.pr.closed`, `github.pr.close.duration` and `github.pr.automerged` record no events for it

### Requirement: No double counting across cycles

Each PR event SHALL be recorded at most once across consecutive cycles, including events the previous cycle's scan already saw. An event missed because its PR was updated while the previous scan paged SHALL be recorded by the next cycle. Events of a cycle whose repo collection fails SHALL NOT be recorded, and the repo's window SHALL NOT advance, so they are recorded on the next successful cycle.

#### Scenario: Consecutive cycles

- **WHEN** a PR merged at time M is visible in two consecutive successful cycles
- **THEN** `github.pr.merged`, `github.pr.close.duration` and `github.pr.automerged` record it exactly once

#### Scenario: PR updated mid-scan

- **WHEN** a PR merged inside a cycle's window is updated while that cycle's scan pages and the scan does not reach it
- **THEN** the next successful cycle records its merge once

#### Scenario: Failed cycle retried

- **WHEN** a repo's collection fails partway through a cycle
- **THEN** no event from that cycle is recorded and the next successful cycle records them

### Requirement: Optional Renovate dashboard collector

A target SHALL accept `renovate_dashboard.enabled`, default `false`. The Renovate Dependency Dashboard collector SHALL run for a target only when it is `true`. `renovate.*` attributes SHALL appear only on dashboard metrics.

#### Scenario: Disabled by default

- **WHEN** a target does not set `renovate_dashboard`
- **THEN** no dashboard issue is requested and no `renovate.dashboard.*` metric is emitted for it

#### Scenario: Enabled

- **WHEN** a target sets `renovate_dashboard.enabled: true`
- **THEN** `renovate.dashboard.queue` is emitted for its repos with a dashboard issue

### Requirement: Renovate dashboard parse error

`renovate.dashboard.parse_error` SHALL be 1 only when the dashboard issue body is not a Renovate Dependency Dashboard, and 0 otherwise. A body is a Renovate Dependency Dashboard when it contains Renovate's default header, the "no open or pending branches" notice, a `## Detected Dependencies` heading, or a branch checkbox.

#### Scenario: Dashboard with no open or pending branches

- **WHEN** the body contains "This repository currently has no open or pending branches." and no tracked section
- **THEN** `renovate.dashboard.parse_error` is 0 and `renovate.dashboard.queue` is 0 for every tracked section

#### Scenario: Dashboard with only untracked sections

- **WHEN** the body is a Renovate dashboard whose only sections are untracked, such as "PR Edited (Blocked)" or "Config Migration Needed"
- **THEN** `renovate.dashboard.parse_error` is 0 and `renovate.dashboard.queue` is 0 for every tracked section

#### Scenario: Body is not a Renovate dashboard

- **WHEN** the body contains none of the Renovate dashboard markers
- **THEN** `renovate.dashboard.parse_error` is 1 and no `renovate.dashboard.queue` value is emitted for the repo

### Requirement: Renovate dashboard queue counts branches

`renovate.dashboard.queue` SHALL count, per tracked section, only checkboxes that reference a branch (`<!-- <type>-branch=<name> -->`), checked or not. Bulk-action checkboxes and any other checkbox without a branch reference SHALL NOT be counted.

#### Scenario: Section with a bulk-action checkbox

- **WHEN** the Rate-Limited section lists 11 branch checkboxes and the `create-all-rate-limited-prs` checkbox
- **THEN** `renovate.dashboard.queue{renovate.dashboard.section="rate-limited"}` is 11

#### Scenario: Branches under category subheadings

- **WHEN** a tracked section groups its branch checkboxes under `###` category subheadings
- **THEN** all branch checkboxes under those subheadings count toward the enclosing section

### Requirement: Renovate dashboard lookup

The dashboard collector SHALL find a repo's Dependency Dashboard with a query for open issues created by the configured bot login, and SHALL NOT page through pull requests. The dashboard is the open issue titled "Dependency Dashboard" whose author is the configured login.

#### Scenario: Repo with many open PRs

- **WHEN** a repo has many open Renovate pull requests and one Dependency Dashboard issue
- **THEN** the dashboard is found within the repo's batch request, with no further request for the repo

#### Scenario: No dashboard issue

- **WHEN** the bot has no open issue titled "Dependency Dashboard" in the repo
- **THEN** no `renovate.dashboard.*` metric is emitted for the repo and no error is recorded

### Requirement: Renovate bot login format

The configured bot login SHALL use the REST form, where a GitHub App bot is `<app>[bot]`, and the default SHALL stay `renovate[bot]`. A bot author returned without the `[bot]` suffix SHALL match the configured `<app>[bot]` login. User accounts SHALL match by login, case-insensitively.

#### Scenario: GitHub App bot

- **WHEN** the configured login is `renovate[bot]` and the dashboard author is the bot account reported as `renovate`
- **THEN** the dashboard is found

#### Scenario: User account bot

- **WHEN** the configured login is `ZxBot` and the dashboard author is the user `ZxBot`
- **THEN** the dashboard is found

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

### Requirement: PR author setting

The system SHALL read the boolean `collection.pr_author` at the top level as the default for every target, and `collection.pr_author` on a target as its override. The default SHALL be `false`. A non-boolean value SHALL fail startup.

#### Scenario: Default off

- **WHEN** neither the top level nor the target sets `collection.pr_author`
- **THEN** the target records no `github.pr.author` attribute

#### Scenario: Target override

- **WHEN** the top level sets `collection.pr_author: true` and a target sets `collection.pr_author: false`
- **THEN** that target records no `github.pr.author` attribute and the other targets do

#### Scenario: Invalid value

- **WHEN** `collection.pr_author` is set to `maybe`
- **THEN** startup fails with an error naming `pr_author`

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

### Requirement: PR merged-by setting

The system SHALL read the boolean `collection.pr_merged_by` at the top level as the default for every target, and `collection.pr_merged_by` on a target as its override. The default SHALL be `false`. A non-boolean value SHALL fail startup.

#### Scenario: Merged-by default off

- **WHEN** neither the top level nor the target sets `collection.pr_merged_by`
- **THEN** the target records no `github.pr.merged_by` attribute

#### Scenario: Merged-by target override

- **WHEN** the top level sets `collection.pr_merged_by: true` and a target sets `collection.pr_merged_by: false`
- **THEN** that target records no `github.pr.merged_by` attribute and the other targets do

#### Scenario: Merged-by invalid value

- **WHEN** `collection.pr_merged_by` is set to `maybe`
- **THEN** startup fails with an error naming `pr_merged_by`

### Requirement: PR merged-by attribute

When `collection.pr_merged_by` is on for a target, `github.pr.merged` SHALL carry `github.pr.merged_by`, the login of the user who merged the PR as the GraphQL API returns it, next to `github.pr.author` when that is on. A PR whose merger account was deleted SHALL be recorded without it. No other metric SHALL carry it. When off, every metric SHALL export the same series and values as before.

#### Scenario: Merger recorded

- **WHEN** the setting is on and user `bob` merges a PR
- **THEN** `github.pr.merged` records it with `github.pr.merged_by="bob"`, and `github.pr.automerged` does not carry the attribute

#### Scenario: Merger and author

- **WHEN** both settings are on, `renovate` authors a PR and `bob` merges it
- **THEN** `github.pr.merged` records it with `github.pr.author="renovate"` and `github.pr.merged_by="bob"`

#### Scenario: Deleted merger

- **WHEN** the setting is on and a merged PR's merger account was deleted
- **THEN** `github.pr.merged` records it without `github.pr.merged_by`

#### Scenario: Merged-by setting off

- **WHEN** the setting is off
- **THEN** no metric carries `github.pr.merged_by` and `github.pr.merged` keeps its attributes and values

#### Scenario: No extra request for the merger

- **WHEN** a cycle records the merger
- **THEN** the number of GraphQL requests per repo is the same as without the setting

### Requirement: PR merged counter series

`github.pr.merged` SHALL keep being added to at every successful cycle of a repo, with zero when nothing happened, for the series it has with `collection.pr_merged_by` off. With the setting on, a series with `github.pr.merged_by` SHALL be created at zero in the cycle that reads the first merge by that user in the repo, and that merge SHALL be added to it in the next successful cycle of the repo.

#### Scenario: Series without merger exists at zero

- **WHEN** the setting is on and a repo's first cycle records no events
- **THEN** `github.pr.merged` has a series without `github.pr.merged_by` and value 0

#### Scenario: Merger series starts at zero

- **WHEN** the setting is on and `bob` merges his first PR in a repo
- **THEN** after that cycle `github.pr.merged` has a series with `github.pr.merged_by="bob"` at value 0, and at value 1 after the next successful cycle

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

### Requirement: Open PR count follows the OTel vcs conventions

The system SHALL export the open PR count as the OTel semantic convention metric `vcs.change.count` (updowncounter, unit `{change}`). Each data point SHALL carry `vcs.change.state` (`open`, or `wip` for a draft PR), `vcs.owner.name`, `vcs.repository.name` and `vcs.repository.url.full`, plus `exporter.target`, `github.pr.label` where it counts a label, and `github.pr.author` when `collection.pr_author` is on.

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
