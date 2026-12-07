package telemetry_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/otlptranslator"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	promexporter "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/telemetry"
)

// otlpEnv lists every variable these tests read; each test starts with all
// of them empty so the developer's environment cannot leak in.
var otlpEnv = []string{
	"OTEL_SDK_DISABLED", "OTEL_TRACES_EXPORTER", "OTEL_METRICS_EXPORTER", "OTEL_LOGS_EXPORTER",
	"OTEL_TRACES_SAMPLER", "OTEL_TRACES_SAMPLER_ARG",
	"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
	"OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL",
	"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_TRACES_HEADERS", "OTEL_EXPORTER_OTLP_METRICS_HEADERS", "OTEL_EXPORTER_OTLP_LOGS_HEADERS",
}

func clearEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, k := range otlpEnv {
		t.Setenv(k, "")
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
}

// restoreGlobals puts back the global providers New may replace.
func restoreGlobals(t *testing.T) {
	t.Helper()
	tp, lp := otel.GetTracerProvider(), otel.GetLoggerProvider()
	t.Cleanup(func() {
		// Setting a global to its current value makes the SDK log an error.
		if otel.GetTracerProvider() != tp {
			otel.SetTracerProvider(tp)
		}
		if otel.GetLoggerProvider() != lp {
			otel.SetLoggerProvider(lp)
		}
	})
}

// toggles sets the signal toggles. Profiles get a valid destination that
// nothing listens on: a profiler started here only logs push errors.
func toggles(global, metrics, traces, logs, profiles bool) config.Telemetry {
	return config.Telemetry{
		Enabled:  global,
		Metrics:  config.Signal{Enabled: metrics},
		Traces:   config.Signal{Enabled: traces},
		Logs:     config.Signal{Enabled: logs},
		Profiles: config.Profiles{Enabled: profiles, Endpoint: "http://127.0.0.1:1", Interval: time.Hour},
	}
}

// receiver is an OTLP/HTTP server that records each request.
type receiver struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.reqs = append(r.reqs, req)
		r.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(r.Close)
	return r
}

// request returns the request to path, or nil.
func (r *receiver) request(path string) *http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, req := range r.reqs {
		if req.URL.Path == path {
			return req
		}
	}
	return nil
}

func (r *receiver) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

func newTelemetry(t *testing.T, cfg config.Telemetry, otlp config.OTLP, reg prometheus.Registerer, logger *slog.Logger) *telemetry.Telemetry {
	t.Helper()
	restoreGlobals(t)
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	tel, err := telemetry.New(context.Background(), telemetry.Settings{
		Config:               cfg,
		OTLP:                 otlp,
		Resource:             resource.Empty(),
		Version:              "1.2.3",
		PrometheusRegisterer: reg,
		Logger:               logger,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Stops a running profiler, which holds the process-wide CPU profile.
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	return tel
}

// emitAll records one item of every OTLP signal and shuts down, which flushes.
func emitAll(t *testing.T, tel *telemetry.Telemetry) {
	t.Helper()
	ctx := context.Background()
	ctr, err := tel.Meter().Int64Counter("test.counter")
	if err != nil {
		t.Fatalf("counter: %v", err)
	}
	ctr.Add(ctx, 1)
	_, span := tel.Tracer().Start(ctx, "test")
	span.End()
	var rec log.Record
	rec.SetBody(attribute.StringValue("test"))
	tel.LoggerProvider().Logger(telemetry.ScopeName).Emit(ctx, rec)
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func TestActive_ToggleMatrix(t *testing.T) {
	all := []telemetry.Signal{telemetry.SignalMetrics, telemetry.SignalTraces, telemetry.SignalLogs, telemetry.SignalProfiles}
	tests := []struct {
		name string
		cfg  config.Telemetry
		env  map[string]string
		want []telemetry.Signal // active signals
	}{
		{name: "default config", cfg: toggles(false, true, true, true, true)},
		{name: "global off, signals on", cfg: toggles(false, true, true, true, true)},
		{name: "global on, all signals", cfg: toggles(true, true, true, true, true), want: all},
		{name: "global on, metrics off", cfg: toggles(true, false, true, true, true),
			want: []telemetry.Signal{telemetry.SignalTraces, telemetry.SignalLogs, telemetry.SignalProfiles}},
		{name: "global on, traces off", cfg: toggles(true, true, false, true, true),
			want: []telemetry.Signal{telemetry.SignalMetrics, telemetry.SignalLogs, telemetry.SignalProfiles}},
		{name: "global on, logs off", cfg: toggles(true, true, true, false, true),
			want: []telemetry.Signal{telemetry.SignalMetrics, telemetry.SignalTraces, telemetry.SignalProfiles}},
		{name: "global on, profiles off", cfg: toggles(true, true, true, true, false),
			want: []telemetry.Signal{telemetry.SignalMetrics, telemetry.SignalTraces, telemetry.SignalLogs}},
		{name: "global on, every signal off", cfg: toggles(true, false, false, false, false)},
		{name: "logs exporter none", cfg: toggles(true, true, true, true, true),
			env:  map[string]string{"OTEL_LOGS_EXPORTER": "none"},
			want: []telemetry.Signal{telemetry.SignalMetrics, telemetry.SignalTraces, telemetry.SignalProfiles}},
		{name: "every exporter none", cfg: toggles(true, true, true, true, true),
			env:  map[string]string{"OTEL_LOGS_EXPORTER": "none", "OTEL_TRACES_EXPORTER": "NONE", "OTEL_METRICS_EXPORTER": "none"},
			want: []telemetry.Signal{telemetry.SignalProfiles}},
		{name: "env cannot turn traces on", cfg: toggles(true, true, false, true, true),
			env:  map[string]string{"OTEL_TRACES_EXPORTER": "otlp"},
			want: []telemetry.Signal{telemetry.SignalMetrics, telemetry.SignalLogs, telemetry.SignalProfiles}},
		{name: "env cannot turn global on", cfg: toggles(false, true, true, true, true),
			env: map[string]string{"OTEL_TRACES_EXPORTER": "otlp", "OTEL_SDK_DISABLED": "false"}},
		{name: "unsupported exporter is otlp", cfg: toggles(true, true, true, true, true),
			env: map[string]string{"OTEL_METRICS_EXPORTER": "console"}, want: all},
		{name: "sdk disabled", cfg: toggles(true, true, true, true, true),
			env: map[string]string{"OTEL_SDK_DISABLED": "TRUE"}},
		{name: "sdk disabled false", cfg: toggles(true, true, true, true, true),
			env: map[string]string{"OTEL_SDK_DISABLED": "false"}, want: all},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnv(t, tt.env)
			tel := newTelemetry(t, tt.cfg, config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, nil, nil)
			t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
			want := map[telemetry.Signal]bool{}
			for _, s := range tt.want {
				want[s] = true
			}
			for _, s := range all {
				if got := tel.Active(s); got != want[s] {
					t.Errorf("Active(%s) = %v, want %v", s, got, want[s])
				}
			}
		})
	}
}

func TestNew_LogsEnvDecisions(t *testing.T) {
	clearEnv(t, map[string]string{"OTEL_SDK_DISABLED": "true"})
	var buf bytes.Buffer
	tel := newTelemetry(t, toggles(true, true, true, true, true), config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, nil, slog.New(slog.NewTextHandler(&buf, nil)))
	_ = tel.Shutdown(context.Background())
	if !strings.Contains(buf.String(), "OTEL_SDK_DISABLED=true") {
		t.Errorf("no OTEL_SDK_DISABLED info log: %q", buf.String())
	}

	clearEnv(t, map[string]string{"OTEL_METRICS_EXPORTER": "console"})
	buf.Reset()
	tel = newTelemetry(t, toggles(true, true, true, true, true), config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, nil, slog.New(slog.NewTextHandler(&buf, nil)))
	_ = tel.Shutdown(context.Background())
	if !strings.Contains(buf.String(), "OTEL_METRICS_EXPORTER") || !strings.Contains(buf.String(), "console") {
		t.Errorf("no unsupported exporter warning: %q", buf.String())
	}
}

func TestNew_InactiveCreatesNothing(t *testing.T) {
	clearEnv(t, nil)
	rcv := newReceiver(t)
	tracer, logger := otel.GetTracerProvider(), otel.GetLoggerProvider()
	for _, cfg := range []config.Telemetry{toggles(false, true, true, true, true), toggles(true, false, false, false, false)} {
		tel := newTelemetry(t, cfg, config.OTLP{Endpoint: rcv.URL, Protocol: "http"}, nil, nil)
		if otel.GetTracerProvider() != tracer || otel.GetLoggerProvider() != logger {
			t.Errorf("%+v: global providers replaced", cfg)
		}
		if _, ok := tel.MeterProvider().(*sdkmetric.MeterProvider); ok {
			t.Errorf("%+v: SDK MeterProvider built for inactive metrics", cfg)
		}
		if _, ok := tel.TracerProvider().(*sdktrace.TracerProvider); ok {
			t.Errorf("%+v: SDK TracerProvider built for inactive traces", cfg)
		}
		if _, ok := tel.LoggerProvider().(*sdklog.LoggerProvider); ok {
			t.Errorf("%+v: SDK LoggerProvider built for inactive logs", cfg)
		}
		emitAll(t, tel)
	}
	if n := rcv.count(); n != 0 {
		t.Errorf("inactive self-telemetry sent %d requests", n)
	}
}

func TestNew_ActiveSetsGlobals(t *testing.T) {
	clearEnv(t, nil)
	tel := newTelemetry(t, toggles(true, false, true, true, false), config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, nil, nil)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	if otel.GetTracerProvider() != tel.TracerProvider() {
		t.Error("global TracerProvider is not the self-telemetry one")
	}
	if otel.GetLoggerProvider() != tel.LoggerProvider() {
		t.Error("global LoggerProvider is not the self-telemetry one")
	}
}

// TestNew_InheritsExportOTLP: traces and logs go to export.otlp with its
// headers; metrics get no exporter of their own, whatever
// OTEL_METRIC_EXPORT_INTERVAL says, and come out of Producer for the product
// push instead.
func TestNew_InheritsExportOTLP(t *testing.T) {
	for _, path := range []string{"/otlp", "/otlp/", "/otlp/v1/metrics"} {
		t.Run(path, func(t *testing.T) {
			clearEnv(t, map[string]string{"OTEL_METRIC_EXPORT_INTERVAL": "1"})
			rcv := newReceiver(t)
			tel := newTelemetry(t, toggles(true, true, true, true, true), config.OTLP{
				Endpoint: rcv.URL + path,
				Protocol: "http",
				Headers:  map[string]string{"authorization": "Bearer file"},
			}, nil, nil)
			if tel.Producer() == nil {
				t.Fatal("Producer() = nil, want the self-telemetry metrics for the product push")
			}
			requireProduced(t, tel.Producer(), "go.schedule.duration", "go.goroutine.count")
			emitAll(t, tel)
			if rcv.request("/otlp/v1/metrics") != nil {
				t.Error("self-telemetry metrics pushed on their own")
			}
			for _, p := range []string{"/otlp/v1/traces", "/otlp/v1/logs"} {
				req := rcv.request(p)
				if req == nil {
					t.Errorf("no request to %s", p)
					continue
				}
				if got := req.Header.Get("Authorization"); got != "Bearer file" {
					t.Errorf("%s: authorization = %q, want export.otlp header", p, got)
				}
			}
		})
	}
}

// requireProduced fails unless producer returns every named metric.
func requireProduced(t *testing.T, producer sdkmetric.Producer, names ...string) {
	t.Helper()
	sms, err := producer.Produce(context.Background())
	if err != nil {
		t.Fatalf("Produce: %v", err)
	}
	seen := map[string]bool{}
	for _, sm := range sms {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, n := range names {
		if !seen[n] {
			t.Errorf("Produce lacks %s: %v", n, seen)
		}
	}
}

func TestNew_SignalEndpointWins(t *testing.T) {
	a, b := newReceiver(t), newReceiver(t)
	clearEnv(t, map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":        a.URL,
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": b.URL + "/v1/traces",
	})
	tel := newTelemetry(t, toggles(true, true, true, true, true), config.OTLP{
		Endpoint: "http://127.0.0.1:1",
		Protocol: "http",
		Headers:  map[string]string{"authorization": "Bearer file"},
	}, nil, nil)
	if tel.Producer() != nil {
		t.Error("Producer() != nil with an OTLP endpoint in the environment")
	}
	emitAll(t, tel)
	if b.request("/v1/traces") == nil {
		t.Error("spans did not go to the traces endpoint")
	}
	if a.request("/v1/traces") != nil {
		t.Error("spans went to the generic endpoint")
	}
	for _, p := range []string{"/v1/logs", "/v1/metrics"} {
		req := a.request(p)
		if req == nil {
			t.Errorf("no request to generic endpoint %s", p)
			continue
		}
		if got := req.Header.Get("Authorization"); got != "" {
			t.Errorf("%s carries export.otlp header %q", p, got)
		}
	}
}

func TestNew_HeaderEnvReplacesInherited(t *testing.T) {
	rcv := newReceiver(t)
	clearEnv(t, map[string]string{"OTEL_EXPORTER_OTLP_HEADERS": "x-env=1"})
	tel := newTelemetry(t, toggles(true, false, true, false, false), config.OTLP{
		Endpoint: rcv.URL,
		Protocol: "http",
		Headers:  map[string]string{"authorization": "Bearer file"},
	}, nil, nil)
	emitAll(t, tel)
	req := rcv.request("/v1/traces")
	if req == nil {
		t.Fatal("no span export")
	}
	if req.Header.Get("X-Env") != "1" || req.Header.Get("Authorization") != "" {
		t.Errorf("headers = %v, want x-env only", req.Header)
	}
}

func TestNew_SamplerFromEnv(t *testing.T) {
	for _, tt := range []struct {
		env     map[string]string
		sampled bool
	}{
		{env: nil, sampled: true},
		{env: map[string]string{"OTEL_TRACES_SAMPLER": "traceidratio", "OTEL_TRACES_SAMPLER_ARG": "0"}, sampled: false},
	} {
		clearEnv(t, tt.env)
		tel := newTelemetry(t, toggles(true, false, true, false, false), config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, nil, nil)
		_, span := tel.Tracer().Start(context.Background(), "x")
		if got := span.SpanContext().IsSampled(); got != tt.sampled {
			t.Errorf("env %v: sampled = %v, want %v", tt.env, got, tt.sampled)
		}
		span.End()
		_ = tel.Shutdown(context.Background())
	}
}

func TestNew_PrometheusBridge(t *testing.T) {
	clearEnv(t, nil)
	reg := prometheus.NewRegistry()
	// The product reader, as internal/exporter builds it, owns target_info.
	product, err := promexporter.New(promexporter.WithRegisterer(reg), promexporter.WithTranslationStrategy(otlptranslator.NoTranslation))
	if err != nil {
		t.Fatalf("product reader: %v", err)
	}
	productMP := sdkmetric.NewMeterProvider(sdkmetric.WithReader(product), sdkmetric.WithResource(resource.NewSchemaless(attribute.String("service.name", "test"))))
	pc, _ := productMP.Meter("p").Int64Counter("product.counter")
	pc.Add(context.Background(), 1)

	tel := newTelemetry(t, toggles(true, true, false, false, false), config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, reg, nil)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	sc, _ := tel.Meter().Int64Counter("self.counter")
	sc.Add(context.Background(), 1)

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	seen := map[string]int{}
	for _, f := range families {
		seen[f.GetName()]++
	}
	for _, name := range []string{"product.counter", "self.counter", "target_info"} {
		if seen[name] != 1 {
			t.Errorf("family %s seen %d times, want 1 (families: %v)", name, seen[name], seen)
		}
	}
}

// runtimeMetrics are the Go runtime metrics recorded when self-telemetry
// metrics are active (go.memory.limit only under a memory limit).
var runtimeMetrics = []string{
	"go.memory.used", "go.memory.allocated", "go.memory.allocations", "go.memory.gc.goal",
	"go.goroutine.count", "go.processor.limit", "go.config.gogc", "go.schedule.duration",
}

// gatherNames returns the family names on reg.
func gatherNames(t *testing.T, reg *prometheus.Registry) []string {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	names := make([]string, 0, len(families))
	for _, f := range families {
		names = append(names, f.GetName())
	}
	return names
}

func TestNew_RuntimeMetrics(t *testing.T) {
	clearEnv(t, nil)
	prev := debug.SetMemoryLimit(256 << 20)
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })

	reg := prometheus.NewRegistry()
	tel := newTelemetry(t, toggles(true, true, false, false, false), config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, reg, nil)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })

	names := gatherNames(t, reg)
	for _, want := range append(runtimeMetrics, "go.memory.limit") {
		if !slices.Contains(names, want) {
			t.Errorf("family %s missing (families: %v)", want, names)
		}
	}
}

func TestNew_RuntimeMemoryLimitOnlyWhenSet(t *testing.T) {
	clearEnv(t, nil)
	prev := debug.SetMemoryLimit(math.MaxInt64) // no limit
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })

	reg := prometheus.NewRegistry()
	tel := newTelemetry(t, toggles(true, true, false, false, false), config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, reg, nil)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })

	if names := gatherNames(t, reg); slices.Contains(names, "go.memory.limit") {
		t.Errorf("go.memory.limit reported without a memory limit (families: %v)", names)
	}
}

func TestNew_NoRuntimeMetricsWhenInactive(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg config.Telemetry
		env map[string]string
	}{
		"default":          {cfg: toggles(false, true, true, true, true)},
		"metrics disabled": {cfg: toggles(true, false, true, true, true)},
		"exporter none":    {cfg: toggles(true, true, false, false, false), env: map[string]string{"OTEL_METRICS_EXPORTER": "none"}},
	} {
		t.Run(name, func(t *testing.T) {
			clearEnv(t, tc.env)
			reg := prometheus.NewRegistry()
			tel := newTelemetry(t, tc.cfg, config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, reg, nil)
			t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
			for _, n := range gatherNames(t, reg) {
				if strings.HasPrefix(n, "go.") || strings.HasPrefix(n, "http.") {
					t.Errorf("family %s exposed with self-telemetry metrics inactive", n)
				}
			}
		})
	}
}

func TestNew_RoutesOTelErrorsToLogger(t *testing.T) {
	clearEnv(t, nil)
	prev := otel.GetErrorHandler()
	t.Cleanup(func() { otel.SetErrorHandler(prev) })

	var buf bytes.Buffer
	tel := newTelemetry(t, toggles(false, true, true, true, true), config.OTLP{}, nil, slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })

	otel.Handle(errors.New("export failed"))
	if !strings.Contains(buf.String(), `"msg":"opentelemetry error"`) || !strings.Contains(buf.String(), `"err":"export failed"`) {
		t.Errorf("OTel error not logged through slog: %q", buf.String())
	}
}

// TestProducer_RuntimeTimestampsAdvance: go.schedule.duration carries the time
// of each Produce, not of a read up to 15 s old, so a push never holds a data
// point older than the previous push.
func TestProducer_RuntimeTimestampsAdvance(t *testing.T) {
	clearEnv(t, nil)
	tel := newTelemetry(t, toggles(true, true, false, false, false), config.OTLP{Endpoint: "http://127.0.0.1:1", Protocol: "http"}, nil, nil)
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	schedTime := func() time.Time {
		sms, err := tel.Producer().Produce(context.Background())
		if err != nil {
			t.Fatalf("Produce: %v", err)
		}
		for _, sm := range sms {
			for _, m := range sm.Metrics {
				if h, ok := m.Data.(metricdata.Histogram[float64]); ok && m.Name == "go.schedule.duration" && len(h.DataPoints) > 0 {
					return h.DataPoints[0].Time
				}
			}
		}
		t.Fatal("Produce lacks go.schedule.duration")
		return time.Time{}
	}
	first := schedTime()
	time.Sleep(10 * time.Millisecond)
	if second := schedTime(); !second.After(first) {
		t.Errorf("go.schedule.duration time %v not after %v", second, first)
	}
}
