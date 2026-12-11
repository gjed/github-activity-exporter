package exporter

import (
	"time"

	"go.opentelemetry.io/otel/sdk/resource"
)

// Protocol selects the OTLP transport.
type Protocol string

const (
	// ProtocolHTTP selects OTLP/HTTP transport.
	ProtocolHTTP Protocol = "http"
	// ProtocolGRPC selects OTLP/gRPC transport.
	ProtocolGRPC Protocol = "grpc"
)

// Config holds all configuration for the metric export pipeline.
type Config struct {
	// OTLP endpoint URL (required).
	// For HTTP: "https://host:4318"
	// For gRPC: "host:4317"
	OTLPEndpoint string

	// Protocol selects OTLP/HTTP (default) or OTLP/gRPC.
	Protocol Protocol

	// Headers are injected into every OTLP push request (e.g. Authorization).
	Headers map[string]string

	// TLSInsecure disables TLS certificate verification. Do not use in production.
	TLSInsecure bool

	// ExportInterval is how often metrics are pushed via OTLP, on top of the
	// per-cycle ForceFlush. Every push re-sends the latest values.
	// Defaults to 60 seconds.
	ExportInterval time.Duration

	// CardinalityLimit is the most attribute sets each instrument keeps in a
	// collection; the SDK folds the rest into one otel.metric.overflow series.
	// Defaults to 2000, the SDK default.
	CardinalityLimit int

	// PrometheusEnabled enables the optional /metrics Prometheus bridge.
	PrometheusEnabled bool

	// PrometheusAddr is the listen address for the /metrics HTTP server.
	// Defaults to ":9090".
	PrometheusAddr string

	// Resource is the resource shared with the self-telemetry providers.
	// When nil, New builds one with telemetry.NewResource(Version).
	Resource *resource.Resource

	// Version is the build version: service.version on the default resource
	// and the instrumentation scope version. Defaults to "dev".
	Version string

	// Target is the exporter.target attribute value used in self-metrics
	// (e.g. "my-org/my-repo"). Defaults to "default".
	Target string
}

// defaultCardinalityLimit is the SDK's default limit of attribute sets per
// instrument; it is stated here so the default is not an implicit SDK value.
const defaultCardinalityLimit = 2000

func (c *Config) defaults() {
	if c.Protocol == "" {
		c.Protocol = ProtocolHTTP
	}
	if c.ExportInterval == 0 {
		c.ExportInterval = time.Minute
	}
	if c.CardinalityLimit <= 0 {
		c.CardinalityLimit = defaultCardinalityLimit
	}
	if c.PrometheusAddr == "" {
		c.PrometheusAddr = ":9090"
	}
	if c.Version == "" {
		c.Version = "dev"
	}
	if c.Target == "" {
		c.Target = "default"
	}
}
