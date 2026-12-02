## MODIFIED Requirements

### Requirement: PR author attribute

When `collection.pr_author` is on for a target, `github.pr.count`, `github.pr.created`, `github.pr.merged`, `github.pr.closed`, `github.pr.automerged`, `github.pr.lines.added`, `github.pr.lines.removed` and `github.pr.close.duration` SHALL carry `github.pr.author`, the PR author's login exactly as the GraphQL API returns it. A PR without an author SHALL be recorded without the attribute. `github.pr.age` and `github.pr.review_status` SHALL NOT carry it. When off, no PR metric SHALL carry it, and every PR metric SHALL export the same series and values as before the attribute was added to the counters and the gauge.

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
- **THEN** `github.pr.count` reports a series per author for each state and label

#### Scenario: Counters exist before their first event

- **WHEN** the setting is on, a repo's first cycle records no events and `renovate` has an open PR in it
- **THEN** `github.pr.created`, `github.pr.merged`, `github.pr.closed` and `github.pr.automerged` have a series with `github.pr.author="renovate"` and value 0

#### Scenario: Setting off

- **WHEN** the setting is off
- **THEN** no metric carries `github.pr.author` and every pre-existing PR metric keeps its attributes and values

#### Scenario: Automerged series exists at zero

- **WHEN** a repo's first cycle records no events and the setting is off
- **THEN** `github.pr.automerged` has a series without `github.pr.author` and value 0
