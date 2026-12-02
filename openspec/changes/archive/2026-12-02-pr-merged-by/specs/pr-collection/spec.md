## ADDED Requirements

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
