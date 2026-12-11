//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// promImage is the Prometheus 3.x image the e2e runs against, with UTF-8 names
// (the 3.x default) and the OTLP NoTranslation strategy set in its config. Its
// tag is PROMETHEUS_VERSION in the Makefile: Renovate ignores tests/ by default,
// so a pin here would go stale.
var promImage = "prom/prometheus:" + makefilePrometheusVersion()

func makefilePrometheusVersion() string {
	makefile, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		panic(fmt.Sprintf("read Makefile for PROMETHEUS_VERSION: %v", err))
	}
	m := regexp.MustCompile(`(?m)^PROMETHEUS_VERSION\s*\?=\s*(\S+)`).FindSubmatch(makefile)
	if m == nil {
		panic("PROMETHEUS_VERSION not found in Makefile")
	}
	return string(m[1])
}

// otlpMetricsPath is the Prometheus OTLP receiver path.
const otlpMetricsPath = "/api/v1/otlp/v1/metrics"

// requireDocker skips the test when Docker is unavailable, and fails in CI
// where Docker must be there.
func requireDocker(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "info").Run(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("docker is required in CI: %v", err)
		}
		t.Skipf("docker unavailable: %v", err)
	}
}

// startPrometheus runs the pinned Prometheus with the OTLP receiver and
// NoTranslation, otherwise stock (no out-of-order window), and returns its
// base URL once /-/ready answers.
func startPrometheus(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// The image runs as nobody and t.TempDir is 0700, so open the config dir for the container.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "otlp:\n  translation_strategy: NoTranslation\n"
	if err := os.WriteFile(filepath.Join(dir, "prometheus.yml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	port := freePort(t)
	name := fmt.Sprintf("github-activity-exporter-e2e-%d", port)
	out, err := exec.Command("docker", "run", "-d", "--name", name,
		"-p", fmt.Sprintf("127.0.0.1:%d:9090", port),
		"-v", dir+":/etc/prometheus:ro",
		promImage,
		"--config.file=/etc/prometheus/prometheus.yml",
		"--web.enable-otlp-receiver",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("docker run %s: %v\n%s", promImage, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	if !waitFor(60*time.Second, func() bool {
		resp, err := http.Get(base + "/-/ready")
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode == http.StatusOK
	}) {
		t.Fatalf("prometheus %s not ready after 60s", base)
	}
	return base
}

// startOTLPProxy fronts Prometheus' OTLP endpoint. It rejects the first push
// with HTTP 400, which the OTLP HTTP exporter does not retry, so the exporter
// returns an error and errorCountingExporter.Export (internal/exporter/error_counting.go)
// increments github_exporter.otlp.errors. The later pushes are forwarded.
func startOTLPProxy(t *testing.T, promURL string) string {
	t.Helper()
	target, err := url.Parse(promURL)
	if err != nil {
		t.Fatal(err)
	}
	rp := httputil.NewSingleHostReverseProxy(target)
	var pushes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pushes.Add(1) == 1 {
			http.Error(w, "e2e: first OTLP push rejected", http.StatusBadRequest)
			return
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + otlpMetricsPath
}

// startExporter builds the exporter binary and runs it with a temp config that
// uses apiURL (the mock REST root, .../api/v3), collects every
// collectionInterval and pushes OTLP to otlpURL every testExportInterval. Its
// output goes to the test log. selfTelemetry turns self-telemetry metrics on;
// they inherit export.otlp, so they travel in the same pushes. The returned
// channel closes once the process has exited.
func startExporter(t *testing.T, apiURL, otlpURL string, collectionInterval time.Duration, selfTelemetry bool) <-chan struct{} {
	t.Helper()
	cfg := fmt.Sprintf(`collection_interval: %s
export:
  interval: %s
  otlp:
    endpoint: %s
    protocol: http
  prometheus:
    enabled: false
health:
  listen_address: 127.0.0.1:%d
telemetry:
  enabled: %t
  traces:
    enabled: false
  logs:
    enabled: false
  profiles:
    enabled: false
targets:
  - name: acme
    base_url: %s
    auth:
      token: e2e-token
    orgs:
      - org: acme
    renovate_dashboard:
      enabled: true
    collection:
      pr_author: true
      pr_checks: true
      pr_items: true
      issue_items: true
      dependabot_alerts: true
      repo_metadata: true
      milestones: true
`, collectionInterval, testExportInterval, otlpURL, freePort(t), selfTelemetry, apiURL)
	return runExporter(t, cfg, "GOMEMLIMIT=512MiB").exited // go.memory.limit is reported only under a memory limit
}

// exporterRun is a running exporter process.
type exporterRun struct {
	cmd *exec.Cmd
	// exited closes once the process has exited and its output is read.
	exited <-chan struct{}
	out    *lockedBuffer
}

// output returns everything the process wrote to stdout and stderr so far.
func (r *exporterRun) output() string { return r.out.String() }

// lockedBuffer is a bytes.Buffer safe for concurrent use.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// runExporter builds the exporter binary and runs it with config cfg and
// the extra environment variables env, with no OTEL_EXPORTER_OTLP_*
// endpoint from the caller's environment, so self-telemetry inherits
// export.otlp. Its output goes to the test log and to the returned run.
func runExporter(t *testing.T, cfg string, env ...string) *exporterRun {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "github-activity-exporter")
	build := exec.Command("go", "build", "-o", bin, "./cmd/github-activity-exporter")
	build.Dir = repoRoot()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build exporter: %v\n%s", err, out)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		"CONFIG_FILE="+cfgPath,
		"OTEL_EXPORTER_OTLP_ENDPOINT=",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=",
	)
	cmd.Env = append(cmd.Env, env...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	out := &lockedBuffer{}
	logged := make(chan struct{})
	go func() {
		defer close(logged)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			t.Log("exporter: " + sc.Text())
			_, _ = out.Write(append(sc.Bytes(), '\n'))
		}
		_, _ = io.Copy(io.Discard, pr) // keep draining if a line is too long for the scanner
	}()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start exporter: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		_ = pw.Close()
		<-logged
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	return &exporterRun{cmd: cmd, exited: exited, out: out}
}

// repoRoot returns the repository root. go test runs the binary in its package
// directory, tests/e2e, so the root is two levels up. The build-time source
// path is no use here: -trimpath rewrites it to the module path.
func repoRoot() string {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		panic(fmt.Sprintf("resolve repository root: %v", err))
	}
	return root
}

// freePort returns a currently free TCP port on 127.0.0.1.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

// waitFor polls cond every 500ms until it returns true or the deadline passes.
func waitFor(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}
