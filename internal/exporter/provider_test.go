package exporter_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"

	"github.com/gjed/github-activity-exporter/internal/exporter"
)

func TestNew_MissingEndpoint(t *testing.T) {
	_, err := exporter.New(context.Background(), exporter.Config{}, nil)
	if err == nil {
		t.Fatal("expected error for missing OTLPEndpoint, got nil")
	}
}

func TestNew_DefaultsProtocol(t *testing.T) {
	// Use a non-existent endpoint; we only test the Provider is created, not
	// that export succeeds.
	cfg := exporter.Config{
		OTLPEndpoint:   "http://localhost:14318", // won't be dialled at startup
		ExportInterval: 10 * time.Minute,         // long so no push happens in test
	}
	p, err := exporter.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})

	if p.MeterProvider() == nil {
		t.Fatal("MeterProvider is nil")
	}
}

func TestNew_SetsGlobalMeterProvider(t *testing.T) {
	cfg := exporter.Config{
		OTLPEndpoint:   "http://localhost:14318",
		ExportInterval: 10 * time.Minute,
	}
	p, err := exporter.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})

	// Verify the global provider is exactly the one we constructed, not the
	// default noop provider (which is also non-nil).
	if otel.GetMeterProvider() != p.MeterProvider() {
		t.Fatal("global MeterProvider is not the provider returned by New()")
	}
}

func TestNew_PrometheusEnabled(t *testing.T) {
	const addr = "127.0.0.1:19091"
	cfg := exporter.Config{
		OTLPEndpoint:      "http://localhost:14318",
		ExportInterval:    10 * time.Minute,
		PrometheusEnabled: true,
		PrometheusAddr:    addr,
	}
	p, err := exporter.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})

	// Give the server goroutine a moment to bind.
	time.Sleep(50 * time.Millisecond)

	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestNew_GRPCProtocol(t *testing.T) {
	cfg := exporter.Config{
		OTLPEndpoint:   "localhost:14317",
		Protocol:       exporter.ProtocolGRPC,
		ExportInterval: 10 * time.Minute,
		TLSInsecure:    true,
	}
	p, err := exporter.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})

	if p.MeterProvider() == nil {
		t.Fatal("MeterProvider is nil for gRPC config")
	}
}

func TestSelfMetrics_RecordScrapeDuration(t *testing.T) {
	cfg := exporter.Config{
		OTLPEndpoint:   "http://localhost:14318",
		ExportInterval: 10 * time.Minute,
	}
	p, err := exporter.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})

	sm, err := exporter.NewSelfMetrics(p.Meter())
	if err != nil {
		t.Fatalf("NewSelfMetrics: %v", err)
	}

	// Should not panic
	sm.RecordScrapeDuration(context.Background(), "test-org/test-repo", time.Now().Add(-100*time.Millisecond))
	sm.RecordAPIError(context.Background(), "test-org/test-repo", "graphql")
	sm.RecordOTLPError(context.Background(), "test-org/test-repo")
}

// An instrument keeps CardinalityLimit attribute sets and folds the rest into
// one otel.metric.overflow series; a higher limit keeps them all.
func TestNew_CardinalityLimit(t *testing.T) {
	for _, tc := range []struct {
		name         string
		limit        int
		wantOverflow bool
	}{
		{"default limit holds 5 sets", 0, false},
		{"limit 3 overflows 5 sets", 3, true},
		{"limit 6 holds 5 sets", 6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := exporter.New(context.Background(), exporter.Config{
				OTLPEndpoint:      "http://localhost:14318",
				ExportInterval:    10 * time.Minute,
				PrometheusEnabled: true,
				PrometheusAddr:    "127.0.0.1:0",
				CardinalityLimit:  tc.limit,
			}, nil)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = p.Shutdown(ctx)
			})

			c, err := p.Meter().Int64Counter("test.items")
			if err != nil {
				t.Fatalf("Int64Counter: %v", err)
			}
			for i := range 5 {
				c.Add(context.Background(), 1, otelmetric.WithAttributes(attribute.Int("item", i)))
			}

			families, err := p.PrometheusRegisterer().(prometheus.Gatherer).Gather()
			if err != nil {
				t.Fatalf("Gather: %v", err)
			}
			var series, overflow int
			for _, f := range families {
				if f.GetName() != "test.items" {
					continue
				}
				for _, m := range f.GetMetric() {
					series++
					for _, l := range m.GetLabel() {
						if l.GetName() == "otel.metric.overflow" {
							overflow++
						}
					}
				}
			}
			if (overflow > 0) != tc.wantOverflow {
				t.Errorf("overflow series = %d, want present %v (series = %d)", overflow, tc.wantOverflow, series)
			}
			if tc.limit == 3 && series != 3 {
				t.Errorf("series = %d, want 3 (2 sets and the overflow series)", series)
			}
		})
	}
}
