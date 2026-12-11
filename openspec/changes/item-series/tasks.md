## 1. Config and registry

- [ ] 1.1 Add `collection.pr_items`, `collection.issue_items` and `export.cardinality_limit` to the config, with tests and testdata
- [ ] 1.2 Add the `vcs.change.*` per-change gauges, `github.issue.open.duration` and their attributes to the registry; `make generate`

## 2. Collectors and exporter

- [ ] 2.1 PR collector: the item query shapes, the three per-change gauges, the 30-day `time_to_merge` retention, with unit tests
- [ ] 2.2 Issue collector: the open issue listing and `github.issue.open.duration`, with unit tests
- [ ] 2.3 Wire the switches per target in `main.go` and the cardinality limit in `provider.go`, with tests
- [ ] 2.4 Integration live-check with the switches on and off

## 3. Dashboards and e2e

- [ ] 3.1 Add the "Oldest open PRs" and "Oldest open issues" tables; `make generate`
- [ ] 3.2 Mock GitHub and harness config for e2e, so `TestDashboardQueries` has data for both tables

## 4. Docs

- [ ] 4.1 Update `docs/metrics.md`, `docs/configuration.md`, `docs/collection.md`, `docs/dashboards.md` and the chart README

## 5. Validate

- [ ] 5.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, `make test-integration`, `make test-e2e`
- [ ] 5.2 Run the exporter against the real API and compare with `gh api graphql`
- [ ] 5.3 Lint changed markdown, `openspec archive`
