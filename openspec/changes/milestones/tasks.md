## 1. Config and registry

- [ ] 1.1 Add `collection.milestones` to the config, with tests and testdata
- [ ] 1.2 Add the `github.milestone.*` attributes and gauges and the `milestones` collector value to the registry; `make generate`

## 2. Collector

- [ ] 2.1 Add the milestone collector: open and recently closed reads, paging, failure isolation, with unit tests
- [ ] 2.2 Drive it from the Runner and wire it per target in `main.go`, with tests
- [ ] 2.3 Integration live-check with the collector on and off

## 3. Dashboard and e2e

- [ ] 3.1 Add the Milestones row to the KPI dashboard; `make generate`
- [ ] 3.2 Mock GitHub and harness config for e2e, so `TestDashboardQueries` has data for every panel

## 4. Docs

- [ ] 4.1 Update `docs/metrics.md`, `docs/configuration.md`, `docs/collection.md`, `docs/dashboards.md` and the chart README

## 5. Validate

- [ ] 5.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, `make test-integration`, `make test-e2e`
- [ ] 5.2 Run the exporter against the real API and compare with `gh api graphql`
- [ ] 5.3 Lint changed markdown, `openspec archive`
