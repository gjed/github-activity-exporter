# Spec Delta

## ADDED Requirements

### Requirement: Artifact Hub annotations

The published chart SHALL carry the `Chart.yaml` annotations `artifacthub.io/license` (`Apache-2.0`), `artifacthub.io/links` (documentation and `support`), `artifacthub.io/images` (the exporter image at the release version, `linux/amd64` and `linux/arm64`) and `artifacthub.io/changes` (from the GitHub release notes of that version, omitted when they hold no user-visible change).

#### Scenario: Image at the release version

- **WHEN** the publish job packages release `vX.Y.Z`
- **THEN** the packaged `Chart.yaml` lists the image `ghcr.io/gjed/github-activity-exporter:X.Y.Z` in `artifacthub.io/images`

#### Scenario: Changes from the release notes

- **WHEN** the GitHub release `vX.Y.Z` has a Features bullet `* **chart:** add a value ([abc1234](…)), closes [#1](…)` and a Documentation bullet
- **THEN** the packaged `Chart.yaml` `artifacthub.io/changes` holds `kind: added`, `description: "chart: add a value"` and no entry for the Documentation bullet

#### Scenario: Change kinds

- **WHEN** the release notes have Features, Bug Fixes, Performance Improvements and Reverts bullets
- **THEN** their `artifacthub.io/changes` kinds are `added`, `fixed`, `changed` and `changed`

### Requirement: Artifact Hub repository metadata

The packaged chart SHALL NOT contain `artifacthub-repo.yml`. On every `release` event the publish job SHALL push `charts/github-activity-exporter/artifacthub-repo.yml` to `ghcr.io/gjed/charts/github-activity-exporter:artifacthub.io` with the Artifact Hub config and layer media types; a manual republish of an existing tag SHALL NOT push it.

#### Scenario: Repository metadata not packaged

- **WHEN** the chart is packaged
- **THEN** the archive contains no `artifacthub-repo.yml`

#### Scenario: Repository metadata pushed on release

- **WHEN** a release is published
- **THEN** `ghcr.io/gjed/charts/github-activity-exporter:artifacthub.io` holds `artifacthub-repo.yml` as layer `application/vnd.cncf.artifacthub.repository-metadata.layer.v1.yaml` with config `application/vnd.cncf.artifacthub.config.v1+yaml`

#### Scenario: Manual republish

- **WHEN** the workflow is dispatched from tag `vX.Y.Z`
- **THEN** the chart `X.Y.Z` is pushed and the `artifacthub.io` tag is left unchanged
