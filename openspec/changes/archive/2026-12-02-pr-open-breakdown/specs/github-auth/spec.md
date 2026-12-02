## ADDED Requirements

### Requirement: Checks permissions

When `collection.pr_checks` is on for a target, the permission check SHALL also require read access to commit statuses and checks, for a GitHub App installation (`statuses` and `checks`) and for a fine-grained PAT (probed on the status check rollup of a private repo's default branch head commit, under its own alias). Fine-grained PATs have no Checks permission, so a forbidden probe SHALL name Commit statuses only and say that a target whose rollup stays forbidden needs a GitHub App or a classic PAT. A classic PAT needs no more than the `repo` scope. When the setting is off, the check SHALL be the one without it.

#### Scenario: GitHub App without checks permissions

- **WHEN** `collection.pr_checks` is on and the installation grants Metadata, Pull requests and Issues read only
- **THEN** the exporter exits at startup with an error naming the target, `statuses: read` and `checks: read`

#### Scenario: Fine-grained PAT without checks permissions

- **WHEN** `collection.pr_checks` is on and reading `statusCheckRollup` on a private repo the token can see is forbidden
- **THEN** the exporter exits at startup with an error naming the target, `statuses: read` and the advice to use a GitHub App or a classic PAT, and not `checks: read`

#### Scenario: Missing checks and pull request permissions

- **WHEN** `collection.pr_checks` is on and the credential lacks Pull requests read and the checks permissions
- **THEN** one error names all of them

#### Scenario: Setting off needs no checks permission

- **WHEN** `collection.pr_checks` is off and the credential grants Metadata, Pull requests and Issues read only
- **THEN** the permission check passes
