## 1. Dashboard

- [x] 1.1 Add the table panel and the table-format target to `templates/grafana/_macros.j2`, with the existing dashboards' output unchanged
- [x] 1.2 Add `templates/grafana/dependabot.json.j2` and register it in `templates/grafana/weaver.yaml`; `make generate`
- [x] 1.3 e2e: a low alert in the mock fixture, a check of the Summary row against `fixtureAlerts`, and the continuity test tolerating a dashboard without a `rate()` panel

## 2. Chart

- [x] 2.1 Symlink the dashboard into the chart, add `dashboard.dependabot` (with `githubHost`) to `values.yaml` and `templates/dashboard.yaml`, enable it in an example

## 3. Docs

- [x] 3.1 Update `docs/dashboards.md` and the chart README

## 4. Validate

- [x] 4.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, `make test-e2e`
- [x] 4.2 `helm lint --strict` and `helm template | kubeconform -strict` with the defaults and every example; lint changed markdown, `openspec archive`
