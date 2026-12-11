## ADDED Requirements

### Requirement: Per-item series in the registry

The registry SHALL declare `vcs.change.duration`, `vcs.change.time_to_approval` and `vcs.change.time_to_merge` as gauges in unit `s`, with the stability of the semantic conventions v1.45.0 (`release_candidate`, `development` and `development`), and `github.issue.open.duration` as a gauge in unit `s`, each with `annotations.prometheus` of its own name and type `gauge`. The attribute group of repository attributes SHALL ref `vcs.change.id`, `vcs.change.title` and `vcs.ref.head.name`. `make generate` SHALL produce a constant for each metric and attribute.

#### Scenario: Live-check with the switches on

- **WHEN** the exporter runs with `collection.pr_items` and `collection.issue_items` on and its OTLP and `/metrics` output is live-checked against the registry
- **THEN** no violation is reported

#### Scenario: Live-check with the switches off

- **WHEN** the exporter runs with both off
- **THEN** no violation is reported and none of the four metrics is exported

### Requirement: Oldest open PRs table

The PR dashboard SHALL have a table "Oldest open PRs" of `vcs.change.duration`, sorted by duration descending and limited to the 20 longest, with one row per PR and columns for the repository, `vcs.change.id`, `vcs.change.title` and the duration. Each row SHALL link to `vcs.repository.url.full` + `/pull/` + `vcs.change.id`. The table SHALL follow the dashboard's job, target, org and repo variables.

#### Scenario: Link to the PR

- **WHEN** PR 7 of `https://github.com/acme/app` is a row
- **THEN** its link is `https://github.com/acme/app/pull/7`

### Requirement: Oldest open issues table

The KPI dashboard SHALL have a table "Oldest open issues" of `github.issue.open.duration`, sorted by duration descending and limited to the 20 longest, with columns for the repository, `github.issue.number`, `github.issue.title` and the duration. Each row SHALL link to `vcs.repository.url.full` + `/issues/` + `github.issue.number`.

#### Scenario: Link to the issue

- **WHEN** issue 12 of `https://github.com/acme/app` is a row
- **THEN** its link is `https://github.com/acme/app/issues/12`
