//go:build integration

// Package integration contains live-check tests that validate the exporter's
// emitted OTLP stream against the Weaver registry schema.
//
// Prerequisites:
//   - Docker (preferred) or `weaver` binary on PATH
//   - If using the binary: run scripts/install-weaver.sh
//
// Run:
//
//	go test -tags integration -timeout 120s ./tests/integration/...
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/gjed/github-activity-exporter/internal/exporter"
	sc "github.com/gjed/github-activity-exporter/internal/semconv"
)

// weaverImage is the image every live-check test runs. Its version is
// WEAVER_VERSION in the Makefile, which Renovate tracks through a `# renovate:`
// comment (as it does PROMETHEUS_VERSION for the e2e image): Renovate ignores
// tests/ by default, so a pin here would go stale.
var weaverImage = "otel/weaver:v" + makefileWeaverVersion()

// repoRoot returns the repository root. go test runs the binary in its package
// directory, tests/integration, so the root is two levels up. The build-time
// source path is no use here: -trimpath rewrites it to the module path.
func repoRoot() string {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		panic(fmt.Sprintf("resolve repository root: %v", err))
	}
	return root
}

func makefileWeaverVersion() string {
	makefile, err := os.ReadFile(filepath.Join(repoRoot(), "Makefile"))
	if err != nil {
		panic(fmt.Sprintf("read Makefile for WEAVER_VERSION: %v", err))
	}
	m := regexp.MustCompile(`(?m)^WEAVER_VERSION\s*\?=\s*(\S+)`).FindSubmatch(makefile)
	if m == nil {
		panic("WEAVER_VERSION not found in Makefile")
	}
	return string(m[1])
}

// TestLiveCheck_ConformsToSchema emits conforming metrics and asserts that
// `weaver registry live-check` reports no schema violations.
func TestLiveCheck_ConformsToSchema(t *testing.T) {
	if _, err := runLiveCheck(t, emitConformingMetrics); err != nil {
		t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
	}
}

// TestLiveCheck_SchemaViolationDetected emits a metric with a wrong attribute
// type (integer instead of string for vcs.owner.name) and asserts live-check
// returns non-zero.
func TestLiveCheck_SchemaViolationDetected(t *testing.T) {
	out, err := runLiveCheck(t, emitViolatingMetrics)
	requireViolation(t, out, err, "Attribute 'vcs.owner.name' has type 'int'. Type should be 'string'.")
}

// TestLiveCheck_UndeclaredMetricDetected emits a metric the registry does not
// define and asserts live-check returns non-zero.
func TestLiveCheck_UndeclaredMetricDetected(t *testing.T) {
	out, err := runLiveCheck(t, emitUndeclaredMetric)
	requireViolation(t, out, err, "Metric does not exist in the registry.")
}

// TestLiveCheck_UndeclaredAttributeDetected emits vcs.change.count with an
// attribute that the registry declares only on github.issue.count and asserts
// live-check returns non-zero.
func TestLiveCheck_UndeclaredAttributeDetected(t *testing.T) {
	out, err := runLiveCheck(t, emitUndeclaredAttribute)
	requireViolation(t, out, err, "Attribute 'github.issue.state' does not exist in the registry.")
}

// TestLiveCheck_NamesEqualRegistry emits every registry metric over OTLP and
// asserts that the metric names live-check saw are exactly the registry names
// (annotations.prometheus.name in registry/signals.yaml). Metrics are emitted
// without attributes, so live-check reports missing required attributes and
// exits non-zero; any other violation fails the test. Attribute conformance is
// TestLiveCheck_ConformsToSchema's job.
func TestLiveCheck_NamesEqualRegistry(t *testing.T) {
	out, _ := runLiveCheck(t, emitAllRegistryMetrics)
	requireRegistryNames(t, out)
	requireOnlyMissingRequiredAttributes(t, out)
}

// requireRegistryNames asserts that the metric names in a live-check report
// are exactly the registry metric names.
func requireRegistryNames(t *testing.T, report string) {
	t.Helper()
	stats, err := liveCheckStatistics(report)
	if err != nil {
		t.Fatalf("live-check report: %v", err)
	}

	var unseen []string
	for _, m := range sc.Metrics {
		if stats.SeenRegistryMetrics[m.Name] == 0 {
			unseen = append(unseen, m.Name)
		}
	}
	var extra []string
	for name := range stats.SeenNonRegistryMetrics {
		extra = append(extra, name)
	}
	sort.Strings(extra)
	if len(unseen) > 0 || len(extra) > 0 {
		t.Fatalf("metric names != registry names\nregistry metrics not seen: %v\nnon-registry metrics seen: %v", unseen, extra)
	}
}

// requireOnlyMissingRequiredAttributes asserts that every violation in a
// live-check report is a missing required attribute.
func requireOnlyMissingRequiredAttributes(t *testing.T, report string) {
	t.Helper()
	findings, err := liveCheckFindings(report)
	if err != nil {
		t.Fatalf("live-check report: %v", err)
	}
	missing := 0
	for _, f := range findings {
		switch {
		case f.ID == "required_attribute_not_present":
			missing++
		case f.Level == "violation":
			t.Errorf("unexpected violation %s on %s: %s", f.ID, f.SignalName, f.Message)
		}
	}
	// Metrics are recorded without attributes: no missing-attribute finding
	// means the report shape changed and liveCheckFindings read nothing.
	if missing == 0 {
		t.Fatal("no required_attribute_not_present finding in the live-check report")
	}
}

// liveCheckFinding is the subset of a live-check finding this suite reads.
type liveCheckFinding struct {
	ID         string `json:"id"`
	Level      string `json:"level"`
	SignalName string `json:"signal_name"`
	Message    string `json:"message"`
}

// liveCheckFindings returns every finding in the stream of JSON documents
// live-check writes with --format json. Findings sit in the all_advice list of
// a live_check_result at any depth of a sample document.
func liveCheckFindings(report string) ([]liveCheckFinding, error) {
	var findings []liveCheckFinding
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if r, ok := v["live_check_result"].(map[string]any); ok {
				advice, _ := json.Marshal(r["all_advice"])
				var fs []liveCheckFinding
				_ = json.Unmarshal(advice, &fs)
				findings = append(findings, fs...)
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	dec := json.NewDecoder(strings.NewReader(report))
	for {
		var doc any
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				return findings, nil
			}
			return nil, fmt.Errorf("decode: %w", err)
		}
		walk(doc)
	}
}

// liveCheckStats is the subset of the live-check JSON statistics object
// this suite reads.
type liveCheckStats struct {
	SeenRegistryMetrics    map[string]int `json:"seen_registry_metrics"`
	SeenNonRegistryMetrics map[string]int `json:"seen_non_registry_metrics"`
}

// liveCheckStatistics decodes the stream of JSON documents live-check writes
// with --format json and returns the final statistics document.
func liveCheckStatistics(report string) (liveCheckStats, error) {
	dec := json.NewDecoder(strings.NewReader(report))
	for {
		var stats liveCheckStats
		if err := dec.Decode(&stats); err != nil {
			if errors.Is(err, io.EOF) {
				return liveCheckStats{}, errors.New("no statistics document (seen_registry_metrics) in the report")
			}
			return liveCheckStats{}, fmt.Errorf("decode: %w", err)
		}
		// Sample documents (resource, scope, metric) lack this key.
		if stats.SeenRegistryMetrics != nil {
			return stats, nil
		}
	}
}

// requireViolation asserts that weaver exited non-zero and that its report
// contains the expected violation message, so an unrelated weaver failure
// cannot make a negative test pass.
func requireViolation(t *testing.T, out string, err error, msg string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected weaver to return non-zero, but it exited 0")
	}
	if !strings.Contains(out, msg) {
		t.Fatalf("weaver exited with %v but its report lacks %q", err, msg)
	}
}

// runLiveCheck starts `weaver registry live-check` as an OTLP/gRPC receiver,
// waits for it to listen, pushes the metrics recorded by emit to it, and
// returns the live-check report (stdout) and exit error once it stops.
func runLiveCheck(t *testing.T, emit func(*testing.T, *exporter.Provider)) (string, error) {
	t.Helper()
	return runLiveCheckWithSelfTelemetry(t, emit, nil)
}

// runLiveCheckWithSelfTelemetry is runLiveCheck that also runs self before
// the product flush. self gets the receiver address (OTLP/gRPC, plaintext)
// and the product provider, whose push carries what self attaches to it.
func runLiveCheckWithSelfTelemetry(t *testing.T, emit func(*testing.T, *exporter.Provider), self func(t *testing.T, addr string, p *exporter.Provider)) (string, error) {
	t.Helper()
	runner := requireWeaverRunner(t)

	grpcPort := freePort(t)
	adminPort := freePort(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	cmd := runner.liveCheckCmd(ctx, grpcPort, adminPort)
	var report bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &report)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start weaver live-check: %v", err)
	}
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	// The receiver must be listening before metrics are pushed, otherwise the
	// export is lost and live-check sees no telemetry.
	addr := fmt.Sprintf("127.0.0.1:%d", grpcPort)
	if err := waitForListener(addr, waitErr, 60*time.Second); err != nil {
		t.Fatalf("weaver live-check receiver on %s: %v", addr, err)
	}

	cfg := exporter.Config{
		OTLPEndpoint:   addr,
		Protocol:       exporter.ProtocolGRPC,
		TLSInsecure:    true,      // plaintext gRPC to the local receiver
		ExportInterval: time.Hour, // export only via ForceFlush
	}
	p, err := exporter.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("exporter.New: %v", err)
	}

	emit(t, p)
	if self != nil {
		self(t, addr, p)
	}

	// ForceFlush pushes pending metric data immediately rather than waiting
	// for the next PeriodicReader cycle.
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer flushCancel()
	if err := p.ForceFlush(flushCtx); err != nil {
		t.Fatalf("ForceFlush to weaver live-check: %v", err)
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = p.Shutdown(shutdownCtx)

	// Ask live-check to stop and render its report now that all telemetry
	// has been delivered.
	stopURL := fmt.Sprintf("http://127.0.0.1:%d/stop", adminPort)
	resp, err := http.Post(stopURL, "text/plain", nil)
	if err != nil {
		t.Fatalf("POST %s: %v", stopURL, err)
	}
	_ = resp.Body.Close()

	select {
	case err := <-waitErr:
		return report.String(), err
	case <-ctx.Done():
		t.Fatalf("weaver live-check did not exit: %v", ctx.Err())
		return "", nil
	}
}

// waitForListener polls addr until it accepts TCP connections, the process
// exits, or the timeout elapses.
func waitForListener(addr string, exited <-chan error, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return fmt.Errorf("weaver exited before listening: %v", err)
		default:
		}
		if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			_ = c.Close()
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("not listening after %s", timeout)
}

// ── weaver runner ─────────────────────────────────────────────────────────────
// weaverRunner abstracts running weaver via Docker or a local binary.
type weaverRunner struct {
	useDocker   bool
	registryDir string // absolute path to registry/ on the host
}

// requireWeaverRunner returns a weaverRunner, preferring Docker when available.
// Skips the test if neither Docker nor the weaver binary is found.
func requireWeaverRunner(t *testing.T) weaverRunner {
	t.Helper()

	registryDir := filepath.Join(repoRoot(), "registry")

	// Prefer Docker.
	if dockerBin, err := exec.LookPath("docker"); err == nil {
		if out, err := exec.Command(dockerBin, "info").CombinedOutput(); err == nil && !strings.Contains(string(out), "ERROR") {
			t.Logf("using Docker to run weaver (%s)", weaverImage)
			return weaverRunner{useDocker: true, registryDir: registryDir}
		}
	}

	// Fall back to local binary.
	if _, err := exec.LookPath("weaver"); err == nil {
		t.Logf("using local weaver binary")
		return weaverRunner{useDocker: false, registryDir: registryDir}
	}

	t.Skip("neither Docker nor weaver binary found — run scripts/install-weaver.sh or ensure Docker is running")
	return weaverRunner{}
}

// liveCheckCmd builds the exec.Cmd for `weaver registry live-check`
// listening for OTLP/gRPC on grpcPort. When running via Docker, --network host
// is used so the test process can reach the receiver on localhost.
func (r weaverRunner) liveCheckCmd(ctx context.Context, grpcPort, adminPort int) *exec.Cmd {
	args := []string{
		"registry", "live-check",
		"--otlp-grpc-port", fmt.Sprint(grpcPort),
		"--admin-port", fmt.Sprint(adminPort),
		"--inactivity-timeout", "60", // stopped via the admin /stop endpoint
		// Match samples against the v2 registry: an attribute not declared on
		// the matched metric is reported as a violation.
		"--v2",
		// JSON report: the name check reads its statistics document.
		"--format", "json",
	}
	configFile := filepath.Join(filepath.Dir(r.registryDir), ".weaver.toml")
	if r.useDocker {
		docker := []string{
			"run", "--rm",
			"--network", "host",
			"--mount", fmt.Sprintf("type=bind,source=%s,target=/workspace/registry,readonly", r.registryDir),
			"--mount", fmt.Sprintf("type=bind,source=%s,target=/workspace/.weaver.toml,readonly", configFile),
			"--env", "HOME=/tmp/weaver",
			weaverImage,
		}
		args = append(append(docker, args...), "-r", "/workspace/registry/", "--config", "/workspace/.weaver.toml")
		return exec.CommandContext(ctx, "docker", args...)
	}
	return exec.CommandContext(ctx, "weaver", append(args, "-r", r.registryDir+"/", "--config", configFile)...)
}

// ── helpers ───────────────────────────────────────────────────────────────────

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

// emitConformingMetrics records metrics using the correct attribute types
// as defined in the Weaver registry.
func emitConformingMetrics(t *testing.T, p *exporter.Provider) {
	t.Helper()
	meter := p.MeterProvider().Meter("integration-test")

	prCount, err := meter.Int64UpDownCounter(sc.MetricVCSChangeCount, metric.WithUnit("{change}"))
	if err != nil {
		t.Fatalf("create vcs.change.count: %v", err)
	}
	prCount.Add(context.Background(), 5,
		metric.WithAttributes(
			attribute.String(sc.AttrExporterTarget, "test-org/test-repo"),
			attribute.String(sc.AttrVCSOwnerName, "test-org"),
			attribute.String(sc.AttrVCSRepositoryName, "test-repo"),
			attribute.String(sc.AttrVCSRepositoryURLFull, "https://github.com/test-org/test-repo"),
			attribute.String(sc.AttrVCSChangeState, sc.AttrVCSChangeStateOpen),
		),
	)

	for _, name := range []string{sc.MetricGitHubPrCreated, sc.MetricGitHubPrMerged, sc.MetricGitHubPrClosed} {
		c, err := meter.Int64Counter(name, metric.WithUnit("{pr}"))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		c.Add(context.Background(), 1,
			metric.WithAttributes(
				attribute.String(sc.AttrExporterTarget, "test-org/test-repo"),
				attribute.String(sc.AttrVCSOwnerName, "test-org"),
				attribute.String(sc.AttrVCSRepositoryName, "test-repo"),
			),
		)
	}

	scrapeDur, err := meter.Float64Histogram(sc.MetricGitHubExporterScrapeDuration, metric.WithUnit("s"))
	if err != nil {
		t.Fatalf("create scrape.duration: %v", err)
	}
	scrapeDur.Record(context.Background(), 1.23,
		metric.WithAttributes(
			attribute.String(sc.AttrExporterTarget, "test-org/test-repo"),
		),
	)

	// Self-metrics use the product meter.
	self, err := exporter.NewSelfMetrics(p.Meter())
	if err != nil {
		t.Fatalf("NewSelfMetrics: %v", err)
	}
	self.RecordAPIError(context.Background(), "test-org/test-repo", sc.AttrGitHubApiEndpointGraphQL)
	self.RecordOverrun(context.Background(), "test-org/test-repo")
	self.RecordRateLimit(context.Background(), "test-org/test-repo", sc.AttrGitHubApiRateLimitResourceCore, 4999, time.Now().Add(time.Hour))
	self.RecordRateLimit(context.Background(), "test-org/test-repo", sc.AttrGitHubApiRateLimitResourceGraphQL, 4500, time.Now().Add(time.Hour))
}

// emitViolatingMetrics records vcs.change.count with vcs.owner.name set to an
// integer, which violates the registry schema (type: string).
func emitViolatingMetrics(t *testing.T, p *exporter.Provider) {
	t.Helper()
	meter := p.MeterProvider().Meter("integration-test-bad")

	prCount, err := meter.Int64UpDownCounter(sc.MetricVCSChangeCount, metric.WithUnit("{change}"))
	if err != nil {
		t.Fatalf("create vcs.change.count: %v", err)
	}
	// VIOLATION: vcs.owner.name must be string, not int.
	prCount.Add(context.Background(), 3,
		metric.WithAttributes(
			attribute.String(sc.AttrExporterTarget, "test-org/test-repo"),
			attribute.Int(sc.AttrVCSOwnerName, 42), // wrong type: int instead of string
			attribute.String(sc.AttrVCSRepositoryName, "test-repo"),
			attribute.String(sc.AttrVCSRepositoryURLFull, "https://github.com/test-org/test-repo"),
			attribute.String(sc.AttrVCSChangeState, sc.AttrVCSChangeStateOpen),
		),
	)
}

// conformingPRCountAttrs are the attributes vcs.change.count requires.
func conformingPRCountAttrs() []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String(sc.AttrExporterTarget, "test-org/test-repo"),
		attribute.String(sc.AttrVCSOwnerName, "test-org"),
		attribute.String(sc.AttrVCSRepositoryName, "test-repo"),
		attribute.String(sc.AttrVCSRepositoryURLFull, "https://github.com/test-org/test-repo"),
		attribute.String(sc.AttrVCSChangeState, sc.AttrVCSChangeStateOpen),
	}
}

// emitUndeclaredMetric records a metric that is not in the registry.
func emitUndeclaredMetric(t *testing.T, p *exporter.Provider) {
	t.Helper()
	meter := p.MeterProvider().Meter("integration-test-undeclared-metric")

	// VIOLATION: github.pr.reopened is not defined in registry/signals.yaml.
	c, err := meter.Int64Counter("github.pr.reopened", metric.WithUnit("{pr}"))
	if err != nil {
		t.Fatalf("create github.pr.reopened: %v", err)
	}
	c.Add(context.Background(), 1, metric.WithAttributes(conformingPRCountAttrs()...))
}

// emitUndeclaredAttribute records vcs.change.count with every required
// attribute plus github.issue.state, which the registry declares only on
// github.issue.count.
func emitUndeclaredAttribute(t *testing.T, p *exporter.Provider) {
	t.Helper()
	meter := p.MeterProvider().Meter("integration-test-undeclared-attribute")

	prCount, err := meter.Int64UpDownCounter(sc.MetricVCSChangeCount, metric.WithUnit("{change}"))
	if err != nil {
		t.Fatalf("create vcs.change.count: %v", err)
	}
	// VIOLATION: github.issue.state is not in vcs.change.count's attributes.
	attrs := append(conformingPRCountAttrs(),
		attribute.String(sc.AttrGitHubIssueState, sc.AttrGitHubIssueStateOpen))
	prCount.Add(context.Background(), 3, metric.WithAttributes(attrs...))
}

// emitAllRegistryMetrics records one value on every registry metric, using
// the instrument type and unit the registry declares.
func emitAllRegistryMetrics(t *testing.T, p *exporter.Provider) {
	t.Helper()
	ctx := context.Background()
	meter := p.MeterProvider().Meter("integration-test-all-metrics")
	for _, m := range sc.Metrics {
		var err error
		unit := metric.WithUnit(m.Unit)
		switch m.Instrument {
		case "counter":
			var c metric.Int64Counter
			if c, err = meter.Int64Counter(m.Name, unit); err == nil {
				c.Add(ctx, 1)
			}
		case "updowncounter":
			var c metric.Int64UpDownCounter
			if c, err = meter.Int64UpDownCounter(m.Name, unit); err == nil {
				c.Add(ctx, 1)
			}
		case "gauge":
			var g metric.Float64Gauge
			if g, err = meter.Float64Gauge(m.Name, unit); err == nil {
				g.Record(ctx, 1)
			}
		case "histogram":
			var h metric.Float64Histogram
			if h, err = meter.Float64Histogram(m.Name, unit); err == nil {
				h.Record(ctx, 1)
			}
		default:
			t.Fatalf("metric %s: unknown instrument %q", m.Name, m.Instrument)
		}
		if err != nil {
			t.Fatalf("create %s: %v", m.Name, err)
		}
	}
}
