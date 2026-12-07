## ADDED Requirements

### Requirement: Dependabot alerts permission

When `collection.dependabot_alerts` is on for a target, the permission check SHALL also require read access to Dependabot alerts: the `vulnerability_alerts` permission for a GitHub App installation, and for a fine-grained PAT a read of `vulnerabilityAlerts(first: 1) { totalCount }` on a private repo, under its own alias in the probe query. A classic PAT needs no more than the `repo` scope. When the setting is off, the check SHALL be the one without it.

#### Scenario: GitHub App without alerts permission

- **WHEN** `collection.dependabot_alerts` is on and the installation grants Metadata, Pull requests and Issues read only
- **THEN** the exporter exits at startup with an error naming the target and `vulnerability_alerts: read`

#### Scenario: Fine-grained PAT without alerts permission

- **WHEN** `collection.dependabot_alerts` is on and reading `vulnerabilityAlerts` on a private repo the token can see is forbidden
- **THEN** the exporter exits at startup with an error naming the target and `vulnerability_alerts: read`

#### Scenario: Missing alerts and checks permissions

- **WHEN** `collection.dependabot_alerts` and `collection.pr_checks` are on and the token can read neither
- **THEN** one error names both permissions

#### Scenario: Setting off needs no alerts permission

- **WHEN** `collection.dependabot_alerts` is off and the credential grants Metadata, Pull requests and Issues read only
- **THEN** the permission check passes
