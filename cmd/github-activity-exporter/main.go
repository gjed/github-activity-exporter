// Command github-activity-exporter collects GitHub/Renovate metrics and exports them
// via OTLP (primary) with an optional Prometheus /metrics bridge (secondary).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	"github.com/gjed/github-activity-exporter/internal/exporter"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/health"
	"github.com/gjed/github-activity-exporter/internal/semconv"
	"github.com/gjed/github-activity-exporter/internal/telemetry"
)

// Set at build time via -ldflags (see Dockerfile).
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Printf("github-activity-exporter %s (commit %s, built %s)\n", version, commit, date)
		return
	}

	// Everything built before self-telemetry logs to stdout only, among
	// them the OTLP exporters, whose errors must not be exported over OTLP.
	const logLevel = slog.LevelInfo
	stdout := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: logLevel,
	})
	logger := slog.New(stdout)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	// ── Load config ───────────────────────────────────────────────────────────
	cfgPath := envOr("CONFIG_FILE", "config.yaml")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		logger.Error("failed to load config", "path", cfgPath, "err", err)
		os.Exit(1)
	}

	// ── Start health server ───────────────────────────────────────────────────
	// Started before the credential checks so /healthz answers during startup.
	tracker := health.NewTracker(cfg.Health.StallTimeout, cfg.Health.UnauthorizedCycles)
	for _, t := range cfg.Targets {
		tracker.Register(t.Name)
	}
	healthSrv, err := startHealthServer(cfg.Health.ListenAddress, tracker.Handler(), logger)
	if err != nil {
		logger.Error("failed to start health server", "addr", cfg.Health.ListenAddress, "err", err)
		os.Exit(1)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := healthSrv.Shutdown(shutCtx); err != nil {
			logger.Error("health server shutdown error", "err", err)
		}
	}()

	// ── Build OTLP provider ───────────────────────────────────────────────────
	// One resource for the product MeterProvider and every self-telemetry provider.
	res, err := telemetry.NewResource(ctx, version)
	if err != nil {
		logger.Error("failed to build resource", "err", err)
		os.Exit(1)
	}

	exporterCfg := exporter.Config{
		OTLPEndpoint:      cfg.Export.OTLP.Endpoint,
		Protocol:          exporter.Protocol(cfg.Export.OTLP.Protocol),
		Headers:           cfg.Export.OTLP.Headers,
		TLSInsecure:       cfg.Export.OTLP.TLS.Insecure,
		ExportInterval:    cfg.Export.Interval,
		CardinalityLimit:  cfg.Export.CardinalityLimit,
		PrometheusEnabled: cfg.Export.Prometheus.Enabled,
		PrometheusAddr:    cfg.Export.Prometheus.ListenAddress,
		Resource:          res,
		Version:           version,
	}

	provider, err := exporter.New(ctx, exporterCfg, logger)
	if err != nil {
		logger.Error("failed to initialise metrics provider", "err", err)
		os.Exit(1)
	}

	// ── Build self-telemetry providers ────────────────────────────────────────
	// Separate from the product MeterProvider: no telemetry setting or OTEL_*
	// toggle changes what the product metrics export.
	tel, err := telemetry.New(ctx, telemetry.Settings{
		Config:               cfg.Telemetry,
		OTLP:                 cfg.Export.OTLP,
		Resource:             res,
		Version:              version,
		PrometheusRegisterer: provider.PrometheusRegisterer(),
		Logger:               logger,
	})
	if err != nil {
		logger.Error("failed to initialise self-telemetry", "err", err)
		os.Exit(1)
	}
	// From here on, records also go over OTLP when the logs signal is active.
	// stdoutLogger stays stdout-only for shutdown errors: exporting those over
	// OTLP would attempt to use the backend we're shutting down (feedback loop).
	stdoutLogger := logger
	logger = tel.Logger(stdout, logLevel)
	// Self-telemetry metrics inheriting export.otlp ride in the product push:
	// one writer for the shared resource's target_info.
	if p := tel.Producer(); p != nil {
		provider.AttachProducer(p)
	}

	// Every product instrument, self-metrics included, comes from one meter
	// with the exporter's instrumentation scope. Each Runner records scrape
	// duration and API errors into the self-metrics every collection cycle.
	meter := provider.Meter()
	selfMetrics, err := exporter.NewSelfMetrics(meter)
	if err != nil {
		logger.Error("failed to register self-metrics", "err", err)
		os.Exit(1)
	}

	// ── Build per-target runners ──────────────────────────────────────────────
	// GitHub HTTP client metrics go on the self-telemetry MeterProvider; with
	// self-telemetry metrics inactive the GitHub transport is not instrumented.
	var httpMeterProvider metric.MeterProvider
	if tel.Active(telemetry.SignalMetrics) {
		httpMeterProvider = tel.MeterProvider()
	}
	// Collection cycles, GitHub requests and rate limit waits are traced on
	// the self-telemetry TracerProvider; with traces inactive nothing is.
	var tracing traces
	if tel.Active(telemetry.SignalTraces) {
		tracing = traces{provider: tel.TracerProvider(), tracer: tel.Tracer()}
	}
	runners, err := buildRunners(ctx, cfg, logger, meter, httpMeterProvider, tracing, selfMetrics, tracker,
		collector.WithInterval(cfg.CollectionInterval),
		collector.WithCycleTracer(tracing.tracer),
		collector.WithSelfMetrics(selfMetrics),
		collector.WithFlush(provider.ForceFlush),
		collector.WithCycleObserver(tracker),
	)
	if err != nil {
		logger.Error("failed to build runners", "err", err)
		os.Exit(1)
	}

	logger.Info("github-activity-exporter started",
		"version", version,
		"commit", commit,
		"targets", len(cfg.Targets),
		"otlp_endpoint", exporterCfg.OTLPEndpoint,
		"protocol", exporterCfg.Protocol,
		"collection_interval", cfg.CollectionInterval,
		"export_interval", cfg.Export.Interval,
		"prometheus_enabled", exporterCfg.PrometheusEnabled,
		"health_listen_address", cfg.Health.ListenAddress,
		"self_telemetry", activeSignals(tel),
	)

	// ── Start per-target goroutines ───────────────────────────────────────────
	// Each Runner owns its own collection interval. main.go just waits for
	// cancellation and coordinates shutdown.
	var wg sync.WaitGroup
	for i, r := range runners {
		name := cfg.Targets[i].Name
		tracker.LoopStarted(name)
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.Run(ctx)
			if ctx.Err() == nil {
				logger.Error("collection loop exited before shutdown", semconv.AttrExporterTarget, name)
				tracker.LoopExited(name)
			}
		}()
	}

	// Block until SIGTERM/SIGINT.
	<-ctx.Done()

	logger.Info("shutting down — waiting for in-flight collections")
	wg.Wait()

	logger.Info("flushing metrics")
	shutCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := provider.Shutdown(shutCtx); err != nil {
		stdoutLogger.Error("shutdown error", "err", err)
	}
	if err := tel.Shutdown(shutCtx); err != nil {
		stdoutLogger.Error("self-telemetry shutdown error", "err", err)
	}
}

// activeSignals lists the active self-telemetry signals for the startup log.
func activeSignals(tel *telemetry.Telemetry) []string {
	active := []string{}
	for _, s := range telemetry.Signals {
		if tel.Active(s) {
			active = append(active, string(s))
		}
	}
	return active
}

// traces is what the exporter traces with; both nil when traces are inactive.
type traces struct {
	// provider instruments the GitHub HTTP transport.
	provider trace.TracerProvider
	// tracer records cycles, collector units and rate limit waits.
	tracer trace.Tracer
}

// buildRunners creates one Runner per target with its own GitHub client and collectors.
func buildRunners(
	ctx context.Context,
	cfg *config.Config,
	logger *slog.Logger,
	meter metric.Meter,
	httpMeterProvider metric.MeterProvider,
	tracing traces,
	selfMetrics *exporter.SelfMetrics,
	tracker *health.Tracker,
	opts ...collector.RunnerOption,
) ([]*collector.Runner, error) {
	runners := make([]*collector.Runner, 0, len(cfg.Targets))
	for _, t := range cfg.Targets {
		r, err := buildTargetRunner(ctx, t, logger, meter, httpMeterProvider, tracing, selfMetrics, tracker, opts...)
		if err != nil {
			return nil, fmt.Errorf("target %q: %w", t.Name, err)
		}
		runners = append(runners, r)
	}
	return runners, nil
}

// buildTargetRunner builds a Runner for a single config.Target. A nil
// httpMeterProvider and a nil tracing.provider leave the GitHub HTTP
// transport uninstrumented.
func buildTargetRunner(
	ctx context.Context,
	t config.Target,
	logger *slog.Logger,
	otelMeter metric.Meter,
	httpMeterProvider metric.MeterProvider,
	tracing traces,
	selfMetrics *exporter.SelfMetrics,
	tracker *health.Tracker,
	opts ...collector.RunnerOption,
) (*collector.Runner, error) {
	transport, err := ghclient.NewTransport(t.BaseURL, httpMeterProvider, tracing.provider)
	if err != nil {
		return nil, fmt.Errorf("build github transport: %w", err)
	}

	auth, err := buildAuthenticator(t.Auth, t.BaseURL, &http.Client{Transport: transport})
	if err != nil {
		return nil, fmt.Errorf("build authenticator: %w", err)
	}

	ghc, err := ghclient.NewClient(auth,
		ghclient.WithLogger(logger),
		ghclient.WithBaseURL(t.BaseURL),
		ghclient.WithBaseTransport(transport),
		ghclient.WithTracer(tracing.tracer),
		// The hook runs in the client transport and has no context.
		ghclient.WithRateLimitHook(func(s ghclient.RateLimitState) {
			selfMetrics.RecordRateLimit(context.Background(), t.Name, s.Resource, s.Remaining, s.ResetAt)
		}),
		ghclient.WithAuthResultHook(func(unauthorized bool) {
			tracker.AuthResult(t.Name, unauthorized)
		}),
		ghclient.WithSecondaryRateLimitHook(func() {
			selfMetrics.RecordSecondaryRateLimit(context.Background(), t.Name)
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("build github client: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := auth.Ping(pingCtx); err != nil {
		return nil, fmt.Errorf("credential ping failed: %w", err)
	}
	// Before the first cycle and outside the collection limiter; probes wait
	// on the client's rate limit pauses.
	checkCtx, cancelCheck := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelCheck()
	if err := ghc.CheckPermissions(checkCtx, permissionCheck(t)); err != nil {
		return nil, err
	}
	tracker.CredentialChecked(t.Name)

	disc := discovery.New(t, ghc.REST(),
		discovery.WithLogger(logger),
		discovery.WithRefreshFailed(func() {
			selfMetrics.RecordAPIError(context.Background(), t.Name, semconv.AttrGitHubApiEndpointRestRepos)
		}),
	)

	selfMetrics.InitSecondaryRateLimits(ctx, t.Name)

	// One limiter per target, shared by its collectors.
	limiter := collector.NewLimiter(t.Concurrency())
	prCfg := collector.PRCollectorConfig{LookbackDays: 30, Limiter: limiter, Tracer: tracing.tracer, PRAuthor: t.PRAuthor(), PRMergedBy: t.PRMergedBy(), PRChecks: t.PRChecks(), PRItems: t.PRItems()}
	prColl, err := collector.NewPRCollector(ghc.GraphQL(), t.Filters.PRs, prCfg, otelMeter, logger)
	if err != nil {
		return nil, fmt.Errorf("build PR collector: %w", err)
	}

	issueOpts := []collector.Option{
		collector.WithGraphQLBatchSize(t.BatchSize()),
		collector.WithLimiter(limiter),
		collector.WithTracer(tracing.tracer),
	}
	if t.IssueItems() {
		issueOpts = append(issueOpts, collector.WithIssueItems())
	}
	issColl, err := collector.NewIssueCollector(ghc, t.Filters.Issues, otelMeter, logger, issueOpts...)
	if err != nil {
		return nil, fmt.Errorf("build issue collector: %w", err)
	}

	dashColl, err := newDashboardCollector(t, ghc, otelMeter, logger, limiter, tracing.tracer)
	if err != nil {
		return nil, fmt.Errorf("build dashboard collector: %w", err)
	}

	depColl, err := newDependabotCollector(t, ghc, otelMeter, logger, limiter, tracing.tracer)
	if err != nil {
		return nil, fmt.Errorf("build dependabot collector: %w", err)
	}

	repoColl, err := newRepoMetadataCollector(t, ghc, otelMeter, logger, limiter, tracing.tracer)
	if err != nil {
		return nil, fmt.Errorf("build repo metadata collector: %w", err)
	}

	mileColl, err := newMilestoneCollector(t, ghc, otelMeter, logger, limiter, tracing.tracer)
	if err != nil {
		return nil, fmt.Errorf("build milestone collector: %w", err)
	}

	r, err := collector.NewRunner(t, disc, collector.RunnerCollectors{
		PR:           prColl,
		Issue:        issColl,
		Dashboard:    dashColl,
		Dependabot:   depColl,
		RepoMetadata: repoColl,
		Milestones:   mileColl,
	}, otelMeter, logger, opts...)
	if err != nil {
		return nil, err
	}

	// main runs the Runner with this ctx, so the repo list is refreshed for
	// as long as the collection loop runs. An explicit repo list bypasses
	// org discovery and never changes, so it is not refreshed.
	if len(t.Repos) == 0 {
		go disc.Start(ctx)
	}
	return r, nil
}

// permissionCheck describes what target t reads: its orgs entries, or the
// owners of its explicit repos, whether the dashboard collector runs,
// whether the PR collector reads checks and whether the Dependabot alert
// collector runs.
func permissionCheck(t config.Target) ghclient.PermissionCheck {
	var owners []string
	for _, o := range t.Orgs {
		owners = append(owners, o.Org)
	}
	if len(t.Repos) > 0 {
		owners = nil
		for _, r := range t.Repos {
			owner, _, _ := strings.Cut(r, "/")
			if !slices.Contains(owners, owner) {
				owners = append(owners, owner)
			}
		}
	}
	return ghclient.PermissionCheck{Target: t.Name, Owners: owners, Dashboard: t.RenovateDashboard.Enabled, PRChecks: t.PRChecks(), DependabotAlerts: t.DependabotAlerts()}
}

// newDashboardCollector builds the Renovate Dependency Dashboard collector,
// or returns nil when the target does not enable it; the Runner skips a nil
// collector.
func newDashboardCollector(
	t config.Target,
	gql collector.BatchGraphQLClient,
	meter metric.Meter,
	logger *slog.Logger,
	limiter *collector.Limiter,
	tracer trace.Tracer,
) (*collector.DashboardCollector, error) {
	if !t.RenovateDashboard.Enabled {
		return nil, nil
	}
	return collector.NewDashboardCollector(
		gql,
		envOr("RENOVATE_BOT_LOGIN", "renovate[bot]"),
		meter,
		logger,
		collector.WithGraphQLBatchSize(t.BatchSize()),
		collector.WithLimiter(limiter),
		collector.WithTracer(tracer),
	)
}

// newDependabotCollector builds the Dependabot alert collector, or returns
// nil when the target does not set collection.dependabot_alerts; the Runner
// skips a nil collector.
func newDependabotCollector(
	t config.Target,
	gql collector.RawGraphQLClient,
	meter metric.Meter,
	logger *slog.Logger,
	limiter *collector.Limiter,
	tracer trace.Tracer,
) (*collector.DependabotCollector, error) {
	if !t.DependabotAlerts() {
		return nil, nil
	}
	return collector.NewDependabotCollector(
		gql,
		meter,
		logger,
		collector.WithGraphQLBatchSize(t.BatchSize()),
		collector.WithLimiter(limiter),
		collector.WithTracer(tracer),
	)
}

// newRepoMetadataCollector builds the repo metadata collector, or returns nil
// when the target does not set collection.repo_metadata; the Runner skips a
// nil collector.
func newRepoMetadataCollector(
	t config.Target,
	gql collector.RawGraphQLClient,
	meter metric.Meter,
	logger *slog.Logger,
	limiter *collector.Limiter,
	tracer trace.Tracer,
) (*collector.RepoMetadataCollector, error) {
	if !t.RepoMetadata() {
		return nil, nil
	}
	return collector.NewRepoMetadataCollector(
		gql,
		meter,
		logger,
		collector.WithGraphQLBatchSize(t.BatchSize()),
		collector.WithLimiter(limiter),
		collector.WithTracer(tracer),
	)
}

// newMilestoneCollector builds the milestone collector, or returns nil when
// the target does not set collection.milestones; the Runner skips a nil
// collector.
func newMilestoneCollector(
	t config.Target,
	gql collector.RawGraphQLClient,
	meter metric.Meter,
	logger *slog.Logger,
	limiter *collector.Limiter,
	tracer trace.Tracer,
) (*collector.MilestoneCollector, error) {
	if !t.Milestones() {
		return nil, nil
	}
	return collector.NewMilestoneCollector(
		gql,
		meter,
		logger,
		collector.WithGraphQLBatchSize(t.BatchSize()),
		collector.WithLimiter(limiter),
		collector.WithTracer(tracer),
	)
}

// buildAuthenticator creates an Authenticator from the target auth config,
// talking to the target's REST API root through client.
func buildAuthenticator(a config.Auth, baseURL string, client *http.Client) (ghclient.Authenticator, error) {
	if a.Token != "" {
		return ghclient.NewPATAuthenticatorWithBase(a.Token, baseURL, client), nil
	}
	opts := ghclient.AppAuthOptions{
		AppID:            a.App.AppID,
		InstallationID:   a.App.InstallationID,
		PrivateKeyPath:   a.App.PrivateKeyPath,
		PrivateKeyBase64: a.App.PrivateKeyValue,
		BaseURL:          baseURL,
		HTTPClient:       client,
	}
	return ghclient.NewAppAuthenticator(opts)
}

// startHealthServer binds addr synchronously, so a bad address fails startup,
// then serves h in the background.
func startHealthServer(addr string, h http.Handler, logger *slog.Logger) (*http.Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Handler:      h,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
	go func() {
		logger.Info("health server listening", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("health server error", "err", err)
		}
	}()
	return srv, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
