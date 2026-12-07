## Context

otelhttp v0.73.0 reads `OTEL_GO_X_HTTP_METRICS_OPTIN` when `otelhttp.NewTransport` runs and records `http.client.request.body.size` only if it lists the metric. Dependency updates are grouped by Renovate, so while the exporter promises the metric no Go update reaches main.

## Decisions

- **Drop the metric, do not keep it behind the variable**: keeping it would have the exporter set an experimental, process-wide environment variable before building the transport, or document that every operator must set it, and the tests and the e2e stack would set it too. All of that holds up a metric that is nearly empty for this workload: GraphQL POST bodies are a few hundred bytes of a fixed set of queries, and REST GETs have no body.
- **Registry**: the import and the refinement of `http.client.request.body.size` are removed; `make generate` drops it from `internal/semconv/metrics.go`. No dashboard uses it.
- **`url.scheme`**: the semantic conventions declare it opt-in on `http.client.request.duration`, which the registry keeps by importing the metric unchanged; otelhttp v0.73.0 records it only with `OTEL_GO_X_HTTP_METRIC_ATTRIBUTES_OPTIN`. The docs stop listing it. The live-check only reports a missing opt-in attribute as an improvement.
- **Span names**: unchanged. The exporter passes its own `WithSpanNameFormatter`, which v0.73.0 still honours; the new default (the bare HTTP method) applies only without one.
- **`Transport` type**: the exporter calls `otelhttp.NewTransport` and holds an `http.RoundTripper`, so the removal of the exported type does not reach it.

## Risks

- Dashboards or alerts outside this repo that use `http.client.request.body.size` stop receiving data. The variable above brings it back, outside the contract.
