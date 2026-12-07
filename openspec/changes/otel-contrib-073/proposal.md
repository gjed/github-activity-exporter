## Why

otelhttp v0.73.0 (OpenTelemetry Go contrib, [#10359](https://github.com/open-telemetry/opentelemetry-go-contrib/pull/10359)) records `http.client.request.body.size` only when the experimental `OTEL_GO_X_HTTP_METRICS_OPTIN` variable lists it. The exporter promises the metric, so with the dependency update of [#165](https://github.com/gjed/github-activity-exporter/pull/165) it silently stops being exported and the live-check and dashboard end-to-end jobs fail ([#171](https://github.com/gjed/github-activity-exporter/issues/171)).

## What Changes

- Stop promising `http.client.request.body.size`: remove it from the registry, the generated constants, the tests and the docs. The exporter sends small GraphQL POST bodies and REST GETs with none, so the metric carries little signal.
- GitHub HTTP client metrics are `http.client.request.duration` only.
- `url.scheme` is opt-in on `http.client.request.duration` in v0.73.0; the docs no longer list it among the attributes.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `self-telemetry`: GitHub HTTP client metrics are `http.client.request.duration` only.
- `weaver-schema`: the semantic-conventions imports no longer include `http.client.request.body.size`.

## Impact

- `registry/telemetry.yaml`, `internal/semconv` (generated), `tests/integration/self_telemetry_test.go`, `docs/self-telemetry.md`, `internal/github/transport.go`.
- An operator who scraped or queried `http.client.request.body.size` loses the series. It can be recorded again by setting `OTEL_GO_X_HTTP_METRICS_OPTIN=http.client.request.body.size` in the exporter's environment, but it is then outside the declared registry and the schema live-check reports it.
