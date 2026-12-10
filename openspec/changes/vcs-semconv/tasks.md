## 1. Registry and generated code

- [ ] 1.1 Remove `github.org` and `github.repo` from `registry/attributes.yaml`; add the `github_activity_exporter.repository` group; reference `vcs.owner.name` and `vcs.repository.name` in `signals.yaml` and `traces.yaml`; declare `vcs.change.count` in place of `github.pr.count`; `make check-schema` passes
- [ ] 1.2 Add the `Vcs` and `Url` casing rules to `templates/go`; `make generate` produces the `vcs` constants and a second run changes nothing
- [ ] 1.3 Move every Grafana template to the new names and values, and admit `vcs.change.count` in the dashboard scope checks; `make generate` regenerates `dashboards/*.json` with no old name left

## 2. Collector

- [ ] 2.1 Rename the repo attribute at every metric, span and log call site; read `repository.url` in the open scan and set `vcs.repository.url.full` and `vcs.change.state` on `vcs.change.count`; `go test -race ./...`
- [ ] 2.2 Unit test: a server that reports a GitHub Enterprise repository URL gets it on every `vcs.change.count` point, and no other metric carries it

## 3. Tests

- [ ] 3.1 Update `tests/integration` and `tests/e2e` (the mock serves the repository URL); `make test-integration` passes with the negative live-check tests failing for the right reason, and `/metrics` shows `vcs.change.count` with `open` and `wip`
- [ ] 3.2 `make test-e2e`: every query of every `dashboards/*.json` returns data

## 4. Docs

- [ ] 4.1 Update `docs/metrics.md` (semantic conventions section, old to new table), `docs/dashboards.md`, `docs/self-telemetry.md`, the README claim and the chart README; the markdown lint passes

## 5. Validate

- [ ] 5.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` leaves `git status --porcelain` empty
- [ ] 5.2 `git grep -nE '"github\.(org|repo)"|github\.pr\.count|AttrGitHubOrg|AttrGitHubRepo\b' -- ':!openspec/changes/archive'` returns only the old to new tables in docs
