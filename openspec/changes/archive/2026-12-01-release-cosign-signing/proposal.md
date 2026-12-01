# Proposal

## Why

Users outside gjed/zextras cannot tell whether a container image or Helm chart on GHCR is the one this repository released. Signing both with keyless [cosign](https://github.com/sigstore/cosign) (GitHub OIDC) lets them verify that an artifact was published by this repository's release workflows ([#129](https://github.com/gjed/github-activity-exporter/issues/129)).

## What Changes

- `.github/workflows/image.yml`: give `docker/build-push-action` an `id`; install cosign with `sigstore/cosign-installer` (pinned by SHA, updated by Renovate like the other actions) and run `cosign sign --yes ghcr.io/gjed/github-activity-exporter@<digest>` from the step's `digest` output. `id-token: write` and `packages: write` move from workflow level to the job; the workflow keeps `contents: read`.
- `.github/workflows/chart.yml` publish job: capture the digest from the `helm push` output (fail the step if it is missing) and run `cosign sign --yes ghcr.io/gjed/charts/github-activity-exporter@<digest>`. `id-token: write` is added to that job only.
- `README.md` and `charts/github-activity-exporter/README.md`: `cosign verify` examples for the image and the chart, with a note that only releases from this change onward are signed.
- `CONTRIBUTING.md`: the `image` and `chart publish` CI rows mention signing.

Not in scope: `artifacthub.io/signKey` (Artifact Hub detects cosign signatures on OCI charts by itself, see design), SBOM or extra provenance attestations, signing the `artifacthub.io` metadata tag, any Go code, chart templates or values.

## Capabilities

### New Capabilities

### Modified Capabilities

- `ci-release`: the published image and chart carry a keyless cosign signature by digest.

## Impact

- `.github/workflows/{image,chart}.yml`, `README.md`, `charts/github-activity-exporter/README.md`, `CONTRIBUTING.md`.
- Published image and chart contents are unchanged; each release adds one signature artifact per digest (a sibling tag or OCI referrer in the same GHCR repository) and one entry in the public Rekor transparency log.
- Releases before this change stay unsigned and cannot be verified.
