## 1. Registry and config

- [x] 1.1 Add `github.pr.merged_by` (opt_in on `github.pr.merged`) to the registry; `make generate`
- [x] 1.2 Add `collection.pr_merged_by` to the config, with tests and testdata

## 2. Collector

- [x] 2.1 Fetch `mergedBy { login }` and record `github.pr.merged_by` on `github.pr.merged`, with tests for on, off, combined with the author and a null merger
- [x] 2.2 Wire the setting in `main.go`; cover on and off in the Weaver live-check

## 3. Docs

- [x] 3.1 Update `docs/metrics.md`, `docs/configuration.md` and the chart README

## 4. Validate

- [x] 4.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, integration live-check, `make test-e2e`
- [x] 4.2 Lint changed markdown, `openspec archive`
