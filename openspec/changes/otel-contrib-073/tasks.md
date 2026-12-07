## 1. Registry and code

- [x] 1.1 Remove `http.client.request.body.size` from `registry/telemetry.yaml`; `make generate`
- [x] 1.2 Use `runtime.WithMinimumRefreshInterval` for the runtime producer

## 2. Tests and docs

- [x] 2.1 Drop the metric from the expected self-telemetry metrics in the integration tests
- [x] 2.2 Update `docs/self-telemetry.md` and the comment in `internal/github/transport.go`

## 3. Validate

- [x] 3.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, integration live-check, `make test-e2e`
- [x] 3.2 Lint changed markdown, `openspec archive`
