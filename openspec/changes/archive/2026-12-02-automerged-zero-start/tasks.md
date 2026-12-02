## 1. Collector

- [x] 1.1 Drop the `n.automerged > 0` guard in `recordEvents`; unit tests for the zero series with and without `collection.pr_author`

## 2. Dashboards and docs

- [x] 2.1 Remove the first-automerged clause from the totals note in the dashboard template and `docs/dashboards.md`; `make generate`
- [x] 2.2 Update `docs/metrics.md`

## 3. e2e

- [x] 3.1 Tighten the automerged bound in `checkSummaryTotals`

## 4. Validate

- [x] 4.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, integration live-check, `make test-e2e`
- [x] 4.2 Lint changed markdown, `openspec archive`
