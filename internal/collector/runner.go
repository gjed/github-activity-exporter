package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// RepoSource provides the current list of repositories for a target.
// Satisfied by *discovery.Discoverer.
type RepoSource interface {
	Repos(ctx context.Context) ([]discovery.Repo, error)
}

// RunnerCollectors bundles the collectors driven by the Runner.
type RunnerCollectors struct {
	PR        *PRCollector
	Issue     *IssueCollector
	Dashboard *DashboardCollector
	// Dependabot is nil unless the target sets collection.dependabot_alerts.
	Dependabot *DependabotCollector
	// RepoMetadata is nil unless the target sets collection.repo_metadata.
	RepoMetadata *RepoMetadataCollector
	// Milestones is nil unless the target sets collection.milestones.
	Milestones *MilestoneCollector
}

// Runner drives all collectors for one target on each collection cycle.
// It owns the collection period timer and per-target state. It is safe
// to run concurrently with other Runners (one per target).
type Runner struct {
	target     string
	source     RepoSource
	collectors RunnerCollectors
	interval   time.Duration
	logger     *slog.Logger

	// mu guards all mutable state below.
	mu sync.RWMutex

	// latest collections — updated on each cycle, read by the OTel callback.
	latestPR    *PRCollection
	latestIssue *IssueCollection
	latestDash  *DashboardCollection
	latestDep   *DependabotCollection
	latestRepo  *RepoMetadataCollection
	latestMiles *MilestoneCollection

	// lastCollectedAt maps repo FullName to the start of the last cycle in
	// which that repo's PRs were collected successfully. It is the start of
	// the repo's next event window, which ends at the current cycle start, so
	// each event-based instrument (created, merged, closed, close.duration,
	// automerged) records an event once. A repo whose collection fails keeps
	// its previous value, so its events are picked up on the next successful
	// cycle. In-memory only: events that happen while the exporter is down are
	// not recorded.
	lastCollectedAt map[string]time.Time

	// registration handle so we can unregister on shutdown.
	registration metric.Registration

	// self records exporter self-metrics; nil disables them.
	self SelfMetricsRecorder

	// flush pushes the collected metrics at the end of each cycle; nil
	// disables it.
	flush func(context.Context) error

	// observer is told when each collection cycle starts and finishes; nil
	// disables it.
	observer CycleObserver

	// tracer records each cycle as a trace.
	tracer trace.Tracer
}

// CycleObserver is told when each collection cycle of a target starts and
// finishes. Satisfied by *health.Tracker.
type CycleObserver interface {
	CycleStarted(target string)
	// CycleFinished reports whether repo discovery succeeded in the cycle.
	CycleFinished(target string, discoveryOK bool)
}

// SelfMetricsRecorder records exporter self-metrics for a collection cycle.
// Satisfied by *exporter.SelfMetrics.
type SelfMetricsRecorder interface {
	RecordScrapeDuration(ctx context.Context, target string, start time.Time)
	InitOverruns(ctx context.Context, target string)
	InitAPIErrors(ctx context.Context, target string)
	RecordOverrun(ctx context.Context, target string)
	RecordAPIError(ctx context.Context, target, endpoint string)
	RecordOTLPError(ctx context.Context, target string)
}

// RunnerOption configures a Runner.
type RunnerOption func(*Runner)

// WithInterval sets the collection interval, the period between the starts of
// consecutive cycles. Non-positive values keep the default (5 minutes).
func WithInterval(d time.Duration) RunnerOption {
	return func(r *Runner) {
		if d > 0 {
			r.interval = d
		}
	}
}

// WithSelfMetrics records github_exporter.scrape.duration once per cycle and
// github_exporter.api.errors once per failed GitHub API collection (repo
// discovery, or one collector on one repo).
func WithSelfMetrics(sm SelfMetricsRecorder) RunnerOption {
	return func(r *Runner) { r.self = sm }
}

// WithFlush calls flush once at the end of every collection cycle so the
// cycle's metrics are pushed immediately (e.g. Provider.ForceFlush). A flush
// error is logged and counted in github_exporter.otlp.errors; it never stops
// the loop.
func WithFlush(flush func(context.Context) error) RunnerOption {
	return func(r *Runner) { r.flush = flush }
}

// WithCycleObserver reports the start and end of every collection cycle.
func WithCycleObserver(o CycleObserver) RunnerOption {
	return func(r *Runner) { r.observer = o }
}

// WithCycleTracer records each collection cycle as a trace: a
// github_exporter.cycle root span with a github_exporter.collect span per
// collector and a github_exporter.flush span. Pass the same tracer to the
// collectors (WithTracer, PRCollectorConfig.Tracer) for their unit spans.
// Default: no spans.
func WithCycleTracer(t trace.Tracer) RunnerOption {
	return func(r *Runner) { r.tracer = t }
}

// NewRunner creates a Runner for the given target. The collection interval
// defaults to 5 minutes; override it with WithInterval.
func NewRunner(
	target config.Target,
	source RepoSource,
	colls RunnerCollectors,
	meter metric.Meter,
	logger *slog.Logger,
	opts ...RunnerOption,
) (*Runner, error) {
	if logger == nil {
		logger = slog.Default()
	}

	r := &Runner{
		target:     target.Name,
		source:     source,
		collectors: colls,
		interval:   5 * time.Minute,
		logger:     logger,

		lastCollectedAt: make(map[string]time.Time),
	}
	for _, opt := range opts {
		opt(r)
	}
	r.tracer = tracerOrNoop(r.tracer)

	// Register one batch callback that serves all observable instruments using
	// the latest collected snapshots. The OTel SDK calls this on every metric
	// collection (per-cycle flush, PeriodicReader tick, Prometheus scrape); we
	// just return whatever the most recent cycle gave us.
	instruments := make([]metric.Observable, 0)
	if colls.PR != nil {
		instruments = append(instruments, colls.PR.ObservableInstruments()...)
	}
	if colls.Issue != nil {
		instruments = append(instruments, colls.Issue.ObservableInstruments()...)
	}
	if colls.Dashboard != nil {
		instruments = append(instruments, colls.Dashboard.ObservableInstruments()...)
	}
	if colls.Dependabot != nil {
		instruments = append(instruments, colls.Dependabot.ObservableInstruments()...)
	}
	if colls.RepoMetadata != nil {
		instruments = append(instruments, colls.RepoMetadata.ObservableInstruments()...)
	}
	if colls.Milestones != nil {
		instruments = append(instruments, colls.Milestones.ObservableInstruments()...)
	}

	reg, err := meter.RegisterCallback(r.observableCallback, instruments...)
	if err != nil {
		return nil, err
	}
	r.registration = reg

	return r, nil
}

// observableCallback is called by the OTel SDK on each metric collection cycle.
func (r *Runner) observableCallback(ctx context.Context, obs metric.Observer) error {
	r.mu.RLock()
	pr := r.latestPR
	issue := r.latestIssue
	dash := r.latestDash
	dep := r.latestDep
	repoMeta := r.latestRepo
	miles := r.latestMiles
	r.mu.RUnlock()

	if r.collectors.PR != nil && pr != nil {
		if err := r.collectors.PR.ObservableRegistration(pr)(ctx, obs); err != nil {
			return err
		}
	}
	if r.collectors.Issue != nil && issue != nil {
		if err := r.collectors.Issue.ObservableRegistration(issue)(ctx, obs); err != nil {
			return err
		}
	}
	if r.collectors.Dashboard != nil && dash != nil {
		if err := r.collectors.Dashboard.ObservableRegistration(dash)(ctx, obs); err != nil {
			return err
		}
	}
	if r.collectors.Dependabot != nil && dep != nil {
		if err := r.collectors.Dependabot.ObservableRegistration(dep)(ctx, obs); err != nil {
			return err
		}
	}
	if r.collectors.RepoMetadata != nil && repoMeta != nil {
		if err := r.collectors.RepoMetadata.ObservableRegistration(repoMeta)(ctx, obs); err != nil {
			return err
		}
	}
	if r.collectors.Milestones != nil && miles != nil {
		if err := r.collectors.Milestones.ObservableRegistration(miles)(ctx, obs); err != nil {
			return err
		}
	}
	return nil
}

// Run executes the collection loop, starting a cycle every interval measured
// from the start of the previous one. A cycle that runs longer than the
// interval is an overrun: it is logged and counted, and the next cycle starts
// as soon as it finishes. Cycles never overlap and missed periods are not
// caught up. Run blocks until ctx is cancelled, then unregisters callbacks and
// returns — allowing the caller to wait for graceful shutdown via WaitGroup.
func (r *Runner) Run(ctx context.Context) {
	r.logger.Info("runner started", semconv.AttrExporterTarget, r.target, "interval", r.interval)
	defer func() {
		if r.registration != nil {
			if err := r.registration.Unregister(); err != nil {
				r.logger.Error("unregister callback", semconv.AttrExporterTarget, r.target, "err", err)
			}
		}
		r.logger.Info("runner stopped", semconv.AttrExporterTarget, r.target)
	}()

	if r.self != nil {
		r.self.InitOverruns(ctx, r.target)
		r.self.InitAPIErrors(ctx, r.target)
	}
	for {
		start := time.Now()
		r.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}

		elapsed := time.Since(start)
		if elapsed > r.interval {
			r.logger.Warn("collection cycle overran collection_interval, starting the next one now",
				semconv.AttrExporterTarget, r.target, "duration", elapsed, "interval", r.interval)
			if r.self != nil {
				r.self.RecordOverrun(ctx, r.target)
			}
			continue
		}

		wait := time.NewTimer(r.interval - elapsed)
		select {
		case <-ctx.Done():
			wait.Stop()
			return
		case <-wait.C:
		}
	}
}

// RunOnce performs a single collection cycle. Exposed for testing.
func (r *Runner) RunOnce(ctx context.Context) {
	r.runOnce(ctx)
}

// runOnce performs one collection cycle, then flushes its metrics, as one
// trace.
func (r *Runner) runOnce(ctx context.Context) {
	if r.observer != nil {
		r.observer.CycleStarted(r.target)
	}
	ctx, span := startSpan(ctx, r.tracer, semconv.SpanGitHubExporterCycle, func() []trace.SpanStartOption {
		return []trace.SpanStartOption{trace.WithNewRoot(),
			trace.WithAttributes(attribute.String(semconv.AttrExporterTarget, r.target))}
	})
	discoveryOK := r.collect(ctx, span)
	r.flushMetrics(ctx)
	span.End()
	if r.observer != nil {
		r.observer.CycleFinished(r.target, discoveryOK)
	}
}

// flushMetrics pushes the collected metrics. Skipped once ctx is cancelled:
// shutdown performs its own final flush.
func (r *Runner) flushMetrics(ctx context.Context) {
	if r.flush == nil || ctx.Err() != nil {
		return
	}
	fctx, span := startSpan(ctx, r.tracer, semconv.SpanGitHubExporterFlush, func() []trace.SpanStartOption { return nil })
	err := r.flush(fctx)
	if err != nil && ctx.Err() == nil && span.IsRecording() {
		setFailed(span, "_OTHER", err.Error())
	}
	span.End()
	switch {
	case err == nil || ctx.Err() != nil:
		// Shutdown landed mid-flush; it performs its own final flush.
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		// Timed out, e.g. queued behind another target's slow export. Export
		// failures are already counted in otlp.errors by the OTLP exporter.
		r.logger.WarnContext(fctx, "metrics flush timed out", semconv.AttrExporterTarget, r.target, "err", err)
	default:
		r.logger.WarnContext(fctx, "metrics flush failed", semconv.AttrExporterTarget, r.target, "err", err)
		if r.self != nil {
			r.self.RecordOTLPError(ctx, r.target)
		}
	}
}

// collect discovers repos, runs all collectors, updates snapshots and
// advances lastCollectedAt. It records the outcome on cycle, the cycle span.
// It reports whether repo discovery succeeded.
func (r *Runner) collect(ctx context.Context, cycle trace.Span) bool {
	start := time.Now()
	r.logger.DebugContext(ctx, "collection cycle started", semconv.AttrExporterTarget, r.target)

	r.mu.RLock()
	lastCollectedAt := make(map[string]time.Time, len(r.lastCollectedAt))
	for k, v := range r.lastCollectedAt {
		lastCollectedAt[k] = v
	}
	r.mu.RUnlock()

	repos, err := r.source.Repos(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "repo discovery failed", semconv.AttrExporterTarget, r.target, "err", err)
		r.recordAPIErrors(ctx, 1, semconv.AttrGitHubApiEndpointRestRepos)
		if cycle.IsRecording() {
			cycle.SetAttributes(attribute.String(semconv.AttrGitHubExporterCycleOutcome, semconv.AttrGitHubExporterCycleOutcomeFailure))
			setFailed(cycle, ghclient.ErrorType(err), err.Error())
		}
		return false
	}
	if cycle.IsRecording() {
		cycle.SetAttributes(attribute.Int(semconv.AttrGitHubExporterCycleRepos, len(repos)))
	}

	var (
		prColl   *PRCollection
		issColl  *IssueCollection
		dashColl *DashboardCollection
		depColl  *DependabotCollection
		repoColl *RepoMetadataCollection
		mileColl *MilestoneCollection
	)

	// The collectors run at the same time; their requests share the target's
	// Limiter. Each goroutine writes only its own collection.
	var wg sync.WaitGroup
	if r.collectors.PR != nil {
		wg.Go(func() {
			cctx, span := r.startCollect(ctx, semconv.AttrGitHubExporterCollectorPr)
			var err error
			prColl, err = r.collectors.PR.Collect(cctx, r.target, repos, lastCollectedAt, start)
			if err != nil {
				r.logger.ErrorContext(cctx, "PR collection failed", semconv.AttrExporterTarget, r.target, "err", err)
			}
			if prColl != nil {
				endCollect(span, len(prColl.failed), prColl.errType, err)
			} else {
				endCollect(span, 0, "", err)
			}
		})
	}

	if r.collectors.Issue != nil {
		wg.Go(func() {
			cctx, span := r.startCollect(ctx, semconv.AttrGitHubExporterCollectorIssue)
			var err error
			issColl, err = r.collectors.Issue.Collect(cctx, r.target, repos)
			if err != nil {
				r.logger.ErrorContext(cctx, "issue collection failed", semconv.AttrExporterTarget, r.target, "err", err)
			}
			if issColl != nil {
				endCollect(span, len(issColl.failed), issColl.errType, err)
			} else {
				endCollect(span, 0, "", err)
			}
		})
	}

	if r.collectors.Dashboard != nil {
		wg.Go(func() {
			cctx, span := r.startCollect(ctx, semconv.AttrGitHubExporterCollectorDashboard)
			var err error
			dashColl, err = r.collectors.Dashboard.Collect(cctx, r.target, repos)
			if err != nil {
				r.logger.ErrorContext(cctx, "dashboard collection failed", semconv.AttrExporterTarget, r.target, "err", err)
			}
			if dashColl != nil {
				endCollect(span, len(dashColl.failed), dashColl.errType, err)
			} else {
				endCollect(span, 0, "", err)
			}
		})
	}

	if r.collectors.Dependabot != nil {
		wg.Go(func() {
			cctx, span := r.startCollect(ctx, semconv.AttrGitHubExporterCollectorDependabot)
			var err error
			depColl, err = r.collectors.Dependabot.Collect(cctx, r.target, repos)
			if err != nil {
				r.logger.ErrorContext(cctx, "dependabot alert collection failed", semconv.AttrExporterTarget, r.target, "err", err)
			}
			if depColl != nil {
				endCollect(span, len(depColl.failed), depColl.errType, err)
			} else {
				endCollect(span, 0, "", err)
			}
		})
	}
	if r.collectors.RepoMetadata != nil {
		wg.Go(func() {
			cctx, span := r.startCollect(ctx, semconv.AttrGitHubExporterCollectorRepoMetadata)
			var err error
			repoColl, err = r.collectors.RepoMetadata.Collect(cctx, r.target, repos)
			if err != nil {
				r.logger.ErrorContext(cctx, "repo metadata collection failed", semconv.AttrExporterTarget, r.target, "err", err)
			}
			if repoColl != nil {
				endCollect(span, len(repoColl.failed), repoColl.errType, err)
			} else {
				endCollect(span, 0, "", err)
			}
		})
	}
	if r.collectors.Milestones != nil {
		wg.Go(func() {
			cctx, span := r.startCollect(ctx, semconv.AttrGitHubExporterCollectorMilestones)
			var err error
			mileColl, err = r.collectors.Milestones.Collect(cctx, r.target, repos)
			if err != nil {
				r.logger.ErrorContext(cctx, "milestone collection failed", semconv.AttrExporterTarget, r.target, "err", err)
			}
			if mileColl != nil {
				endCollect(span, len(mileColl.failed), mileColl.errType, err)
			} else {
				endCollect(span, 0, "", err)
			}
		})
	}
	wg.Wait()

	if cycle.IsRecording() {
		outcome := semconv.AttrGitHubExporterCycleOutcomeSuccess
		if (prColl != nil && len(prColl.failed) > 0) ||
			(issColl != nil && len(issColl.failed) > 0) ||
			(dashColl != nil && len(dashColl.failed) > 0) ||
			(depColl != nil && len(depColl.failed) > 0) ||
			(repoColl != nil && len(repoColl.failed) > 0) ||
			(mileColl != nil && len(mileColl.failed) > 0) {
			outcome = semconv.AttrGitHubExporterCycleOutcomePartial
		}
		cycle.SetAttributes(attribute.String(semconv.AttrGitHubExporterCycleOutcome, outcome))
	}

	// Advance lastCollectedAt only for repos whose PR collection succeeded;
	// failed repos keep their previous timestamp. Repos no longer discovered
	// are dropped.
	next := make(map[string]time.Time, len(repos))
	if prColl != nil {
		failed := make(map[string]bool, len(prColl.FailedRepos()))
		for _, name := range prColl.FailedRepos() {
			failed[name] = true
		}
		for _, repo := range repos {
			if failed[repo.FullName] {
				if t, ok := lastCollectedAt[repo.FullName]; ok {
					next[repo.FullName] = t
				}
				continue
			}
			next[repo.FullName] = start
		}
	}

	r.mu.Lock()
	r.latestPR = prColl
	r.latestIssue = issColl
	r.latestDash = dashColl
	r.latestDep = depColl
	r.latestRepo = repoColl
	r.latestMiles = mileColl
	r.lastCollectedAt = next
	r.mu.Unlock()

	if prColl != nil {
		r.recordAPIErrors(ctx, len(prColl.FailedRepos()), semconv.AttrGitHubApiEndpointGraphQL)
	}
	if issColl != nil {
		r.recordAPIErrors(ctx, len(issColl.FailedRepos()), semconv.AttrGitHubApiEndpointGraphQL)
	}
	if dashColl != nil {
		r.recordAPIErrors(ctx, len(dashColl.FailedRepos()), semconv.AttrGitHubApiEndpointGraphQL)
	}
	if depColl != nil {
		r.recordAPIErrors(ctx, len(depColl.FailedRepos()), semconv.AttrGitHubApiEndpointGraphQL)
	}
	if repoColl != nil {
		r.recordAPIErrors(ctx, len(repoColl.FailedRepos()), semconv.AttrGitHubApiEndpointGraphQL)
	}
	if mileColl != nil {
		r.recordAPIErrors(ctx, len(mileColl.FailedRepos()), semconv.AttrGitHubApiEndpointGraphQL)
	}
	if r.self != nil {
		r.self.RecordScrapeDuration(ctx, r.target, start)
	}

	r.logger.DebugContext(ctx, "collection cycle complete",
		semconv.AttrExporterTarget, r.target,
		"repos", len(repos),
		"duration", time.Since(start),
	)
	return true
}

// startCollect starts the github_exporter.collect span of one collector.
func (r *Runner) startCollect(ctx context.Context, collector string) (context.Context, trace.Span) {
	return startSpan(ctx, r.tracer, semconv.SpanGitHubExporterCollect, func() []trace.SpanStartOption {
		return []trace.SpanStartOption{trace.WithAttributes(attribute.String(semconv.AttrGitHubExporterCollector, collector))}
	})
}

// endCollect ends a github_exporter.collect span with the collector's number
// of failed repos, failed when a repo failed (error.type errType, the first
// failure's) or the collector returned err.
func endCollect(span trace.Span, failed int, errType string, err error) {
	if !span.IsRecording() {
		return
	}
	defer span.End()
	span.SetAttributes(attribute.Int(semconv.AttrGitHubExporterFailedRepos, failed))
	switch {
	case err != nil:
		setFailed(span, ghclient.ErrorType(err), err.Error())
	case failed > 0:
		setFailed(span, errType, fmt.Sprintf("%d repos failed", failed))
	}
}

// recordAPIErrors adds n to github_exporter.api.errors for this target and
// GitHub API endpoint.
func (r *Runner) recordAPIErrors(ctx context.Context, n int, endpoint string) {
	if r.self == nil {
		return
	}
	for i := 0; i < n; i++ {
		r.self.RecordAPIError(ctx, r.target, endpoint)
	}
}
