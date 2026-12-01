# Tasks

## 1. Chart metadata

- [x] 1.1 Add `charts/github-activity-exporter/artifacthub-repo.yml` (owners, commented `repositoryID`) and list it in `.helmignore`; verify `helm package` output has no `artifacthub-repo.yml` (`tar tzf`)
- [x] 1.2 Add `artifacthub.io/links` and `artifacthub.io/images` (`:0.0.0`, `linux/amd64` + `linux/arm64`) to `Chart.yaml`, keep `artifacthub.io/license`; verify `yq '.annotations' Chart.yaml`, `helm lint --strict` and `helm template | kubeconform -strict` over defaults and every example as `chart.yml` runs it

## 2. Publish job

- [x] 2.1 In `.github/workflows/chart.yml` publish job, before `helm package`: substitute the release version into `artifacthub.io/images` (fail if missing) and set `artifacthub.io/changes` from `gh release view` with the awk mapping; verify the step script locally against the v0.17.0 and v0.2.0 release bodies on a copy of the chart, then `helm package` + `helm show chart` of the archive
- [x] 2.2 After `helm push`, on `release` events only: `oras-project/setup-oras` pinned by SHA (ORAS version from the action default), `oras login`, `oras push` of `artifacthub-repo.yml` as the `artifacthub.io` tag from the chart directory; verify the push command against a local `registry:2` and `actionlint .github/workflows/chart.yml`
- [x] 2.3 Run `ah lint` on the chart directory (the `ah` release binary installs without sudo; `go install` does not, its go.mod has `replace` directives)

## 3. Docs

- [x] 3.1 Artifact Hub badge in `charts/github-activity-exporter/README.md` and the README "Kubernetes" section; `chart publish` row in `CONTRIBUTING.md` names the `artifacthub.io` tag; verify the markdown lint on the changed files

## Workflow follow-up

- `openspec archive chart-artifact-hub` before the final commit
- Push and open the PR (assignee gjed, body "Closes #128" plus the manual steps: first `oras push`, artifacthub.io registration, `repositoryID`)
