# Spec Delta

## MODIFIED Requirements

### Requirement: Repo identity in a batch

Each repo of a batch SHALL be addressed by an alias generated from its position in the batch, with its owner and name passed as query variables. Repo names SHALL NOT appear in the query text.

#### Scenario: Name that is not a valid alias

- **WHEN** a repo is named `.github` or `my-repo.v2`
- **THEN** it is collected in a batch and its series carry `vcs.repository.name` set to that name
