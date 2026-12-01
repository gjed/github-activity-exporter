## 1. Registry and collector

- [x] 1.1 Add `github.pr.author` (opt_in) to the five PR metrics in `registry/signals.yaml`; run `make generate`
- [x] 1.2 Record the attribute on the counters and the gauge in `internal/collector/pr.go`, with tests for on, off and the zero guarantee

## 2. Dashboards

- [x] 2.1 Add the `author` variable and matchers to the GitHub Activity template; drop the `renovate.*` row
- [x] 2.2 Add the Renovate dashboard template with the `bot` variable
- [x] 2.3 Add the PR dashboard template
- [x] 2.4 Add cross-links to every template; extend the scope checks
- [x] 2.5 `make generate`, no hand edits to generated files

## 3. Chart, docs, e2e

- [x] 3.1 Chart values and templates for the new dashboards, `dashboard.renovate.bot`
- [x] 3.2 Update `docs/dashboards.md`, `docs/metrics.md`, `docs/configuration.md`
- [x] 3.3 e2e: cover the new dashboards with `collection.pr_author` set, check the links

## 4. Validate

- [x] 4.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, integration live-check, `make test-e2e`, `helm lint` and `kubeconform` on every values file
- [x] 4.2 Lint changed markdown, `openspec archive`
