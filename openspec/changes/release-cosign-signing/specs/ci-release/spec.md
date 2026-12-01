# Spec Delta

## ADDED Requirements

### Requirement: Image signed with cosign

The image workflow SHALL sign the pushed image index with keyless cosign (GitHub OIDC) by digest, never by tag, after every push to GHCR. A signing failure SHALL fail the workflow run.

#### Scenario: Image signature verifies

- **WHEN** release `vX.Y.Z` is published and the image workflow succeeds
- **THEN** `cosign verify` of `ghcr.io/gjed/github-activity-exporter:X.Y.Z` with the OIDC issuer `https://token.actions.githubusercontent.com` and a certificate identity matching `image.yml` at `refs/tags/vX.Y.Z` succeeds

#### Scenario: Republish signs again

- **WHEN** the image workflow is run again with `workflow_dispatch` from tag `vX.Y.Z`
- **THEN** the digest it pushes is signed by that run

### Requirement: Chart signed with cosign

The chart publish job SHALL sign the pushed chart with keyless cosign (GitHub OIDC) by the digest reported by `helm push`, and SHALL fail when that digest cannot be extracted. `id-token: write` SHALL be granted to the publish job only.

#### Scenario: Chart signature verifies

- **WHEN** release `vX.Y.Z` is published and the chart publish job succeeds
- **THEN** `cosign verify ghcr.io/gjed/charts/github-activity-exporter:X.Y.Z` with the OIDC issuer `https://token.actions.githubusercontent.com` and a certificate identity matching `chart.yml` at `refs/tags/vX.Y.Z` succeeds

#### Scenario: Missing digest fails the job

- **WHEN** the `helm push` output has no `Digest: sha256:<64 hex>` line
- **THEN** the job fails with an error before signing and does not sign any tag reference

#### Scenario: Pull request check cannot sign

- **WHEN** the chart workflow runs for a pull request
- **THEN** the `check` job has no `id-token` permission
