# Proposal

## Why

The Helm chart is only findable by people who already know `oci://ghcr.io/gjed/charts/github-activity-exporter`. Listing it on [Artifact Hub](https://artifacthub.io) makes it searchable, with its README, values, images and version history ([#128](https://github.com/gjed/github-activity-exporter/issues/128)).

## What Changes

- New `charts/github-activity-exporter/artifacthub-repo.yml`: Artifact Hub repository metadata (owners; `repositoryID` left commented for the repo owner to fill after registration). `.helmignore` keeps it out of the packaged chart: Artifact Hub reads it only from the OCI `artifacthub.io` tag.
- `.github/workflows/chart.yml` publish job: on `release` events, push `artifacthub-repo.yml` as `oci://ghcr.io/gjed/charts/github-activity-exporter:artifacthub.io` with `oras` after the chart push. `oras-project/setup-oras` pinned by SHA; the ORAS CLI version is the action's default.
- `Chart.yaml`: keep `artifacthub.io/license: Apache-2.0`; add `artifacthub.io/links` (documentation, `support`) and `artifacthub.io/images` (`ghcr.io/gjed/github-activity-exporter:0.0.0`, `linux/amd64` + `linux/arm64`).
- Publish job, before `helm package`: replace `0.0.0` in `artifacthub.io/images` with the release version, and write `artifacthub.io/changes` from the GitHub release notes of the tag (Features → `added`, Bug Fixes → `fixed`, Performance Improvements and Reverts → `changed`; other sections dropped).
- Artifact Hub badge and link in `charts/github-activity-exporter/README.md` and the README "Kubernetes" install section; `CONTRIBUTING.md` CI table row for `chart publish` names the `artifacthub.io` tag.
- PR body: the manual one-time steps (first `oras push`, artifacthub.io registration, filling `repositoryID`) as exact commands.

Not in scope: `artifacthub.io/signKey` ([#129](https://github.com/gjed/github-activity-exporter/issues/129)), any other annotation, chart templates or values.

## Capabilities

### New Capabilities

### Modified Capabilities

- `helm-chart`: the published chart carries Artifact Hub metadata and the publish job pushes the Artifact Hub repository metadata.

## Impact

- `charts/github-activity-exporter/{Chart.yaml,.helmignore,artifacthub-repo.yml,README.md}`, `.github/workflows/chart.yml`, `README.md`, `CONTRIBUTING.md`.
- Rendered manifests are unchanged; the packaged chart gains annotations only.
- The `chart publish` job needs `gh` (preinstalled), `yq` (preinstalled on `ubuntu-latest`) and the ORAS CLI; `packages: write` is already granted.
