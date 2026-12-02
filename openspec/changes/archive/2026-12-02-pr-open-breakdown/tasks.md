## 1. Registry and config

- [x] 1.1 Add `github.pr.age_bucket`, `github.pr.checks_state`, `github.pr.mergeable` and gauges `github.pr.open.by_age` and `github.pr.checks` to the registry; `make generate`
- [x] 1.2 Add `collection.pr_checks` to the config, with tests and testdata

## 2. Collector

- [x] 2.1 Record `github.pr.open.by_age`, with a test at the bucket boundaries
- [x] 2.2 Record `github.pr.checks` with the open scan's own query shape and page size 25, with tests for on, off (queries and series identical to before) and the mappings
- [x] 2.3 Probe the checks permissions at startup when the setting is on
- [x] 2.4 Wire the setting in `main.go`; mock GitHub for e2e and integration; Weaver live-check on and off

## 3. Docs

- [x] 3.1 Update `docs/metrics.md`, `docs/configuration.md`, `docs/github-permissions.md`, `docs/collection.md` and the chart README

## 4. Validate

- [x] 4.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, integration live-check, `make test-e2e`
- [x] 4.2 Lint changed markdown, `openspec archive`
