# Design

## Context

`image.yml` builds a multi-arch index (`linux/amd64`, `linux/arm64`, plus the BuildKit provenance attestation manifests that build-push-action adds by default) on `release: published` and on `workflow_dispatch`, and pushes `X.Y.Z`, `X.Y`, `X` and `latest`. `chart.yml` publish packages the chart and pushes it with `helm push` to `oci://ghcr.io/gjed/charts`, on `release: published` and on `workflow_dispatch` from a `vX.Y.Z` tag ref.

## Goals / Non-Goals

**Goals:**

- A keyless cosign signature on each released image index and each released chart, bound to this repository's workflow identity.
- Documented `cosign verify` commands for both.

**Non-Goals:**

- SBOM or SLSA attestations beyond what the build already produces.
- Signing the `artifacthub.io` metadata artifact, or any Artifact Hub annotation.
- Signing releases that already exist.

## Decisions

### Sign the digest, never a tag

`cosign sign` takes `ghcr.io/gjed/github-activity-exporter@<digest>`. Tags (`latest`, `X`, `X.Y`) move; a signature on a tag reference would sign whatever the tag resolves to at signing time and cosign warns about it. The digest is the `digest` output of build-push-action (the digest of the pushed index, i.e. the same value `docker buildx imagetools inspect` prints as `Digest:`). Signing the index covers the per-platform manifests and the attestation manifests it references, so users verify once, with any tag, and the check is on the content they pull.

### `sigstore/cosign-installer` without a `cosign-release` input

The installer is pinned by full SHA with a `# vX.Y.Z` comment and updated by Renovate, like every other action. No `cosign-release` input, for the same reason as `setup-oras` in the chart workflow: the installer only accepts cosign releases it knows, so a separately bumped cosign version could run ahead of the pin; the action's default moves with the pinned action. The docs examples are checked against that default.

### Permissions: `id-token: write` at job level

`image.yml` has one job. The workflow-level block becomes `contents: read`, and the job declares `contents: read`, `packages: write`, `id-token: write`, matching the layout `chart.yml` already uses (least privilege per [#138](https://github.com/gjed/github-activity-exporter/pull/138)). In `chart.yml` only the `publish` job gains `id-token: write`; the PR `check` job does not get it.

### Chart digest from the `helm push` output

`helm push` prints `Pushed: <ref>` and `Digest: sha256:...`. The push step captures the output, extracts the `Digest:` line, fails with an error when it is absent or not a `sha256:` + 64 hex value, writes `digest` to the step output, and a following step signs `ghcr.io/gjed/charts/github-activity-exporter@<digest>`. Resolving the digest with `oras resolve` would work too but ORAS is installed on `release` events only, and the signature must also happen on `workflow_dispatch`, so `helm push` output is the only source available on every path. Signing runs right after the chart push and before the optional Artifact Hub metadata push, so a failure of that step cannot leave a published chart unsigned. Helm keeps its registry login in its own config, which cosign does not read, so the signing step runs `cosign login ghcr.io` with the job token. The cosign installer step sits right before signing.

### Signing on `workflow_dispatch`

Both workflows sign on every non-PR run, including republishing from a tag. The signing identity is then `.github/workflows/<file>@refs/tags/vX.Y.Z` for both release events and tag-ref dispatches (a dispatch from a branch is rejected by the chart workflow's version check, and the image workflow publishes from the ref it runs on, so the docs identity regexp requires `refs/tags/v`). A republish adds a second signature to the same digest if the content is identical and a signature for the new digest otherwise; both verify.

### Provenance and SBOM inputs left at their defaults

build-push-action already attaches a BuildKit provenance attestation (`mode=min`) to the index by default, visible as the `unknown/unknown` manifests in the published image. The signature covers it. Setting `provenance: mode=max` would embed build arguments and more of the build context, and `sbom: true` adds more attestation manifests to the index; both change the published manifest and are separate decisions with no ask in the issue, so neither input is set.

### Artifact Hub needs nothing

Artifact Hub's Helm tracker checks every OCI chart version for a cosign signature on its own (`HasCosignSignature` in `internal/oci/oci.go`, called from `internal/tracker/source/helm/helm.go`): it resolves the chart reference and looks for signatures by cosign's tag convention and through the OCI referrers API, and then lists the chart as signed with a `cosign` badge. `artifacthub.io/signKey` is only for Helm provenance (PGP) keys and displays a fingerprint and key URL; keyless signing has neither, so no annotation is added. Artifact Hub does not verify the identity; it only reports that a signature exists. Users verify with `cosign verify`.

## Risks / Trade-offs

- A signed digest is public in the Rekor log together with the workflow identity (repository, workflow, tag ref). Accepted: the repository is public.
- Verification needs cosign 3 or newer: cosign 3 signs in the new bundle format and stores the signature only as an OCI referring artifact, with no `sha256-<digest>.sig` tag, and cosign 2.x `verify` looks for that tag unless given `--new-bundle-format`. The documented `--certificate-identity-regexp` and `--certificate-oidc-issuer` flags are the same on both.
- Cosign signs after the push, so a failed signature step leaves an unsigned artifact published. Re-running the workflow republishes and signs; the existing "re-run only the workflow" recovery path covers it.
