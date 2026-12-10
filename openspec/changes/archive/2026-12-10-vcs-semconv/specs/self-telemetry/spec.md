# Spec Delta

## MODIFIED Requirements

### Requirement: Worker pool unit spans

With traces active, the system SHALL record one span per started unit of the target's worker pool, as a child of its collector span whatever goroutine runs it: `github_exporter.repo` (`vcs.owner.name`, `vcs.repository.name`) per PR or issue title-filter repo, `github_exporter.batch` (`github_exporter.batch.size`, `github_exporter.failed_repos`) per GraphQL batch. A failed unit SHALL have status `Error` and `error.type`; a unit that never starts, no span.

#### Scenario: Concurrent units stay in the cycle trace

- **WHEN** a cycle runs with `collection.concurrency` 4
- **THEN** every repo and batch span has the cycle's trace ID and its collector span as parent, and no unit span is a root

#### Scenario: Failed repo in a batch

- **WHEN** GitHub answers a repo of a batched issue count query with a GraphQL `NOT_FOUND` error
- **THEN** that batch's `github_exporter.batch` span has status `Error`, `github_exporter.failed_repos` 1 and `error.type` `NOT_FOUND`

### Requirement: Log attribute keys

A log attribute naming something the registry has an attribute for SHALL use the registry name: `exporter.target`, `vcs.owner.name`, `vcs.repository.name`, `github.api.rate_limit.resource`. The keys are the same on stdout and OTLP in every mode.

#### Scenario: Failed repo keys

- **WHEN** the issue collector fails for repo `acme/api` of target `prod`
- **THEN** the record has `exporter.target=prod`, `vcs.owner.name=acme` and `vcs.repository.name=api`, and no `target` or `repo` key
