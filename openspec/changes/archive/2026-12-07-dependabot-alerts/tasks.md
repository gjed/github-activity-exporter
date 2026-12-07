## 1. Registry and config

- [x] 1.1 Add `github.dependabot.alert.severity`, `.ecosystem` and `.scope`, gauges `github.dependabot.alert.count`, `github.dependabot.alert.age` and `github.dependabot.alerts.enabled`, and the `dependabot` collector value to the registry; `make generate`
- [x] 1.2 Add `collection.dependabot_alerts` to the config, with tests and testdata

## 2. Collector

- [x] 2.1 Probe `vulnerability_alerts` at startup when the setting is on, with tests
- [x] 2.2 Add the Dependabot alert collector: batched query, paging, value mappings, failure isolation, with unit tests
- [x] 2.3 Drive it from the Runner and wire it per target in `main.go`, with tests
- [x] 2.4 Mock GitHub for e2e; integration live-check with the collector on and off

## 3. Docs

- [x] 3.1 Update `docs/metrics.md`, `docs/configuration.md`, `docs/collection.md`, `docs/github-permissions.md` and the chart README

## 4. Validate

- [x] 4.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, integration live-check, `make test-e2e`
- [x] 4.2 Lint changed markdown, `openspec archive`
