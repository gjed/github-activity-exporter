# Design

## Context

`.github/workflows/chart.yml` packages the chart on `release: published` (and on `workflow_dispatch` from a `vX.Y.Z` tag ref, to republish) with `helm package --version X.Y.Z --app-version X.Y.Z` and pushes it to `oci://ghcr.io/gjed/charts`. `Chart.yaml` in git carries `0.0.0` placeholders and one annotation, `artifacthub.io/license`. Artifact Hub indexes an OCI Helm repository from its chart tags and reads the repository metadata (owners, `repositoryID` for the verified-publisher badge) only from a separate `artifacthub.io` tag in the same OCI repository. Release notes are written by semantic-release with the conventionalcommits preset: `### Features`, `### Bug Fixes`, `### Documentation`, … sections of `* **scope:** subject ([sha](url)), closes [#N](url)` bullets.

## Goals / Non-Goals

**Goals:**

- Searchable Artifact Hub listing with license, links, image and per-version changelog.
- `artifacthub-repo.yml` in git is the only source of the repository metadata.
- No change to rendered manifests.

**Non-Goals:**

- `artifacthub.io/signKey` and chart signing ([#129](https://github.com/gjed/github-activity-exporter/issues/129)).
- Registering the repository on artifacthub.io or pushing from a workstation: manual, by the repo owner.
- Other annotations (`category`, `maintainers`, `screenshots`, `prerelease`, `containsSecurityUpdates`, `helm.sh/images`).

## Decisions

### `artifacthub-repo.yml` in the chart directory, excluded by `.helmignore`

The file lives next to `Chart.yaml` so the chart directory holds everything Artifact Hub reads. Artifact Hub ignores it inside a chart archive for OCI repositories, so `.helmignore` lists it to keep it out of the `.tgz`.

Content: `owners` with `name: gjed` and the email of gjed's Artifact Hub account (the git author email, `marco.pernigo.07@gmail.com`, unless you give another one: it must match the Artifact Hub account to claim ownership). `repositoryID` stays a commented placeholder until registration returns the ID; an empty value is not a valid UUID.

### Publish job re-pushes the `artifacthub.io` tag on every release

After `helm push`, on `release` events only, the job installs ORAS with `oras-project/setup-oras` (pinned by SHA, `# v2.0.4`, updated by renovate like the other actions; no `version:` input, because setup-oras installs only the ORAS releases listed in its bundled `releases.json`, so a renovate-bumped ORAS version ahead of the action would fail; the action's default, ORAS 1.4.0, moves with the pin), logs in to `ghcr.io` with `GITHUB_TOKEN` and runs, from the chart directory so the layer title is the bare file name:

```bash
oras push ghcr.io/gjed/charts/github-activity-exporter:artifacthub.io \
  --config /dev/null:application/vnd.cncf.artifacthub.config.v1+yaml \
  artifacthub-repo.yml:application/vnd.cncf.artifacthub.repository-metadata.layer.v1.yaml
```

Why every release and not one time: the file in git stays the truth with no drift; filling `repositoryID` after registration, or changing owners, reaches Artifact Hub with the next release instead of another manual `oras push`; the push is idempotent and costs one step. The job's least-privilege permissions (`contents: read`, `packages: write`) already cover every new step, so none are added.

Why not on `workflow_dispatch`: a republish checks out an older tag, which may predate the file or carry stale owners; overwriting the current metadata from it would be wrong.

The one-time manual push stays in the PR body only to get the metadata in place before the next release.

Alternative: one-time manual push only. Rejected: every metadata change becomes another manual push from a workstation with a `write:packages` token, and the git copy drifts.

### `artifacthub.io/images` in git with `0.0.0`, substituted at package time

`Chart.yaml` declares the annotation with `ghcr.io/gjed/github-activity-exporter:0.0.0` and both platforms, so it is reviewable and visible in the repository like `version`/`appVersion`. `helm package --app-version` does not touch annotations, so a step before `helm package` runs:

```bash
yq -i '.annotations["artifacthub.io/images"] |= sub(":0\.0\.0", ":" + strenv(VERSION))' "$CHART_DIR/Chart.yaml"
```

and fails the job unless the annotation then contains `:$VERSION`. The image and the chart are both published from the same `release: published` event by separate workflows; Artifact Hub scans the image later, so publish order does not matter.

Alternative: write the whole annotation from the workflow. Rejected: the annotation would be invisible in `Chart.yaml`.

### `artifacthub.io/changes` filled from the release notes

The same step reads the tag's release body with `gh release view "v$VERSION" --json body -q .body` (works on both `release` and `workflow_dispatch`; `GITHUB_TOKEN` with the job's existing `contents: read`) and turns it into the structured form with an inline `awk` script:

- `### Features` → `added`, `### Bug Fixes` → `fixed`, `### Performance Improvements` and `### Reverts` → `changed`. Every other section (Documentation, Miscellaneous Chores, Code Refactoring, …) is dropped: it is not a user-visible change of the chart or image.
- Each `*` bullet becomes one entry; `**scope:**` becomes `scope:`, the `([sha](url))` commit links and the trailing `, closes [#N](url)` are removed, `\` and `"` are escaped and the description is double-quoted.
- `yq` parses the result first (invalid YAML fails the job), then sets it with `load_str`; with no entries the annotation is not set.

Prototyped on the v0.2.0, v0.9.0, v0.14.0 and v0.17.0 release bodies: valid YAML, 30/5/7/3 entries, quotes escaped.

Entries carry no `links`: the PR/issue/commit links would need more parsing for little value, and the release page is one click away through `artifacthub.io/links`.

Alternative: drop `changes`. Rejected: without it Artifact Hub shows no changelog, and the release notes already exist in the needed shape.

### `artifacthub.io/links`

- `Documentation` → `https://github.com/gjed/github-activity-exporter#documentation`
- `support` → `https://github.com/gjed/github-activity-exporter/issues` (Artifact Hub highlights a link named `support` as "report an issue")

`home` and `sources` already give the repository URL; no other link.

### Badge and repository name

The repository is registered as `github-activity-exporter`; the badge is `https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/github-activity-exporter`, linking to `https://artifacthub.io/packages/helm/github-activity-exporter/github-activity-exporter`. Chart README: badge under the title. README "Kubernetes": badge plus one sentence that the chart is listed on Artifact Hub. The badge shows "not found" until the registration is done; registering before merging avoids that.

## Risks / Trade-offs

- [Release-notes format changes, for example a semantic-release preset change] → bullets stop matching and `changes` is empty or loses a cleanup; the job does not fail on an empty list, the chart still publishes. The `yq` parse fails the job on invalid YAML instead of publishing a broken annotation.
- [Owners email does not match the Artifact Hub account] → ownership claim fails; fixable by editing the file, pushed on the next release.
- \[`artifacthub.io` tag in the GHCR package tag list\] → Helm ignores non-SemVer tags; `helm pull` without `--version` is unaffected.
- [New third-party action] → pinned by SHA, renovate-managed like the others.
