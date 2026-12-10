package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gjed/github-activity-exporter/internal/discovery"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// dependabotPageSize is the page size of dependabotRepo.VulnerabilityAlerts,
// which a struct tag cannot take from a constant; the fixture client serves
// pages of this size.
const dependabotPageSize = 100

// errTypeForbidden is the GraphQL error type GitHub returns for a field the
// credential may not read.
const errTypeForbidden = "FORBIDDEN"

// dependabotAlert is one open alert. The nested objects are pointers: GitHub
// may answer null for a withdrawn advisory.
type dependabotAlert struct {
	CreatedAt             time.Time
	DependencyScope       string // RUNTIME or DEVELOPMENT; empty when GitHub does not know it
	SecurityVulnerability *struct {
		Severity string
		Package  *struct{ Ecosystem string }
	}
}

// dependabotRepo is one page of a repo's open Dependabot alerts.
// VulnerabilityAlerts is null when GitHub refuses the field without an error.
// $cursor is nullable: nil means the first page.
type dependabotRepo struct {
	HasVulnerabilityAlertsEnabled bool
	VulnerabilityAlerts           *struct {
		Nodes    []dependabotAlert
		PageInfo pageInfo
	} `graphql:"vulnerabilityAlerts(first: 100, states: OPEN, after: $cursor)"`
}

// dependabotBatch reads dependabotRepo for each repo of a batch, with the
// $cursor variable. A repo continues past its first page with a batch of one.
var dependabotBatch = repoBatchQuery{
	name:      "DependabotBatch",
	selection: selectionOf(reflect.TypeFor[dependabotRepo]()),
	varDecls:  "$cursor: String",
}

// Why a repo exports github.dependabot.alerts.enabled 0 and no counts.
const (
	refusedDisabled  = "alerts disabled"
	refusedForbidden = "alerts not readable by the credential"
)

// alertKey is a github.dependabot.alert.count series of a repo.
type alertKey struct{ severity, ecosystem, scope string }

// dependabotStats is the open alerts of one repo.
type dependabotStats struct {
	// enabled is github.dependabot.alerts.enabled.
	enabled bool
	// count is the open alerts of each combination with at least one.
	count map[alertKey]int64
	// age is the age in seconds of the oldest open alert of each severity
	// with at least one.
	age map[string]float64
}

// DependabotCollectResult holds the per-repo alerts after a Collect call.
type DependabotCollectResult struct {
	target string
	org    string
	repo   string
	stats  dependabotStats
}

// DependabotCollection holds results from one collection cycle.
type DependabotCollection struct {
	results []DependabotCollectResult

	// failed lists the FullName of repos whose collection failed this cycle.
	failed []string
	// errType is the error.type of the first failure, in repo order.
	errType string
}

// FailedRepos returns the FullName of every repo whose collection failed.
func (c *DependabotCollection) FailedRepos() []string { return c.failed }

// DependabotCollector reads the open Dependabot alerts of repos via GraphQL
// and records them as the github.dependabot.* gauges.
type DependabotCollector struct {
	gql       RawGraphQLClient
	logger    *slog.Logger
	batchSize int
	limiter   *Limiter
	tracer    trace.Tracer

	alertCount metric.Int64ObservableGauge
	alertAge   metric.Float64ObservableGauge
	enabled    metric.Int64ObservableGauge
}

// NewDependabotCollector creates a DependabotCollector that records metrics
// on the given meter.
func NewDependabotCollector(
	gql RawGraphQLClient,
	meter metric.Meter,
	logger *slog.Logger,
	opts ...Option,
) (*DependabotCollector, error) {
	if logger == nil {
		logger = slog.Default()
	}
	o := applyOptions(opts)

	c := &DependabotCollector{
		gql:       gql,
		logger:    logger,
		batchSize: o.batchSize,
		limiter:   o.limiter,
		tracer:    o.tracer,
	}

	var err error

	c.alertCount, err = meter.Int64ObservableGauge(semconv.MetricGitHubDependabotAlertCount,
		metric.WithDescription("Number of open Dependabot alerts grouped by severity, ecosystem and scope."),
		metric.WithUnit("{alert}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubDependabotAlertCount, err)
	}

	c.alertAge, err = meter.Float64ObservableGauge(semconv.MetricGitHubDependabotAlertAge,
		metric.WithDescription("Age of the oldest open Dependabot alert in seconds."),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubDependabotAlertAge, err)
	}

	c.enabled, err = meter.Int64ObservableGauge(semconv.MetricGitHubDependabotAlertsEnabled,
		metric.WithDescription("1 when the repo has Dependabot alerts enabled and the credential can read them, 0 otherwise."),
		metric.WithUnit("1"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubDependabotAlertsEnabled, err)
	}

	return c, nil
}

// alertRead is the outcome of reading one repo.
type alertRead struct {
	stats dependabotStats
	// refused is why the repo has no counts (refusedDisabled,
	// refusedForbidden), or empty when its alerts were read.
	refused string
	// refusedErr is the error behind refusedForbidden, if any.
	refusedErr error
}

// Collect reads the open alerts of every repo, graphql_batch_size repos per
// request. A repo with alerts disabled, or that GitHub refuses to the
// credential, is not a failure: it has enabled 0 and no counts.
func (c *DependabotCollector) Collect(ctx context.Context, target string, repos []discovery.Repo) (*DependabotCollection, error) {
	coll := &DependabotCollection{}

	bs, reads, errs, ctxs := eachBatch(ctx, c.limiter, c.tracer, repos, c.batchSize, c.readBatch)
	for b, batch := range bs {
		for i, repo := range batch {
			attrs := []any{
				semconv.AttrExporterTarget, target,
				semconv.AttrVCSOwnerName, repo.Owner,
				semconv.AttrVCSRepositoryName, repo.Name,
			}
			if err := errs[b][i]; err != nil {
				c.logger.ErrorContext(ctxs[b], "dependabot alert collection failed for repo", append(attrs, "err", err)...)
				coll.failed = append(coll.failed, repo.FullName)
				if coll.errType == "" {
					coll.errType = ghclient.ErrorType(err)
				}
				continue
			}
			read := reads[b][i]
			switch {
			case read.refused == refusedForbidden:
				c.logger.WarnContext(ctxs[b], "dependabot alerts not readable for repo, recording "+semconv.MetricGitHubDependabotAlertsEnabled+" 0",
					append(attrs, "err", read.refusedErr)...)
			case read.refused != "":
				c.logger.DebugContext(ctxs[b], "dependabot alerts disabled for repo, recording "+semconv.MetricGitHubDependabotAlertsEnabled+" 0", attrs...)
			}
			coll.results = append(coll.results, DependabotCollectResult{
				target: target,
				org:    repo.Owner,
				repo:   repo.Name,
				stats:  read.stats,
			})
		}
	}
	return coll, nil
}

// readBatch reads the open alerts of repos with one batched query. A repo
// GitHub answered with FORBIDDEN is refused; one with another error fails; a
// repo without a usable batched result, or with more alert pages, continues
// with queries of its own. It reads only fields set at construction, so
// batches can run concurrently.
func (c *DependabotCollector) readBatch(ctx context.Context, repos []discovery.Repo) ([]alertRead, []error) {
	reads := make([]alertRead, len(repos))
	errs := make([]error, len(repos))
	q := dependabotBatch
	q.vars = map[string]any{"cursor": nil}
	out := runRepoBatch(ctx, c.gql, q, repos)

	for i, repo := range repos {
		switch {
		case out.failed[i] != nil:
			reads[i], errs[i] = c.refusedOrFailed(repo, out.failed[i])
		case out.retry[i]:
			reads[i], errs[i] = c.readRepo(ctx, repo)
		default:
			var r dependabotRepo
			if err := json.Unmarshal(out.data[i], &r); err != nil {
				errs[i] = fmt.Errorf("decoding dependabot alert query of %s: %w", repo.FullName, err)
				continue
			}
			reads[i], errs[i] = c.consume(ctx, repo, &r)
		}
	}
	return reads, errs
}

// refusedOrFailed turns the error of a repo's first page into a refused read
// when GitHub answered FORBIDDEN, and into a repo failure otherwise.
func (c *DependabotCollector) refusedOrFailed(repo discovery.Repo, err error) (alertRead, error) {
	if isForbidden(err) {
		return alertRead{refused: refusedForbidden, refusedErr: err}, nil
	}
	return alertRead{}, fmt.Errorf("graphql dependabot alert query for %s: %w", repo.FullName, err)
}

// isForbidden reports whether err is GitHub's FORBIDDEN GraphQL error.
func isForbidden(err error) bool {
	var gqlErr ghclient.GraphQLError
	return errors.As(err, &gqlErr) && gqlErr.Type == errTypeForbidden
}

// readRepo reads a repo's first page with a query of its own, then the rest.
func (c *DependabotCollector) readRepo(ctx context.Context, repo discovery.Repo) (alertRead, error) {
	r, err := c.fetchPage(ctx, repo, "")
	if err != nil {
		return c.refusedOrFailed(repo, err)
	}
	return c.consume(ctx, repo, &r)
}

// consume counts the alerts of a repo's first page r and of the pages after
// it, which it reads with queries of their own.
func (c *DependabotCollector) consume(ctx context.Context, repo discovery.Repo, r *dependabotRepo) (alertRead, error) {
	if !r.HasVulnerabilityAlertsEnabled {
		return alertRead{refused: refusedDisabled}, nil
	}
	if r.VulnerabilityAlerts == nil {
		// Alerts are enabled and GitHub returned no connection or error:
		// the credential cannot read them.
		return alertRead{refused: refusedForbidden, refusedErr: errors.New("vulnerabilityAlerts is null")}, nil
	}

	stats := dependabotStats{enabled: true, count: map[alertKey]int64{}}
	oldest := map[string]time.Time{}
	var last string
	for {
		page := r.VulnerabilityAlerts
		if page == nil {
			return alertRead{}, fmt.Errorf("graphql dependabot alert query for %s: page without alerts", repo.FullName)
		}
		for i := range page.Nodes {
			addAlert(&stats, oldest, &page.Nodes[i])
		}
		if !page.PageInfo.HasNextPage {
			break
		}
		cursor := string(page.PageInfo.EndCursor)
		if cursor == "" || cursor == last {
			return alertRead{}, fmt.Errorf("graphql dependabot alert query for %s: no next cursor", repo.FullName)
		}
		last = cursor
		next, err := c.fetchPage(ctx, repo, cursor)
		if err != nil {
			return alertRead{}, fmt.Errorf("graphql dependabot alert query for %s: %w", repo.FullName, err)
		}
		r = &next
	}

	now := time.Now()
	stats.age = make(map[string]float64, len(oldest))
	for sev, created := range oldest {
		stats.age[sev] = max(now.Sub(created).Seconds(), 0)
	}
	return alertRead{stats: stats}, nil
}

// fetchPage reads one page of a repo with a query of its own, the first page
// when cursor is empty.
func (c *DependabotCollector) fetchPage(ctx context.Context, repo discovery.Repo, cursor string) (dependabotRepo, error) {
	var r dependabotRepo
	q := dependabotBatch
	q.vars = map[string]any{"cursor": nil}
	if cursor != "" {
		q.vars["cursor"] = cursor
	}
	out := runRepoBatch(ctx, c.gql, q, []discovery.Repo{repo})
	switch {
	case out.failed[0] != nil:
		return r, out.failed[0]
	case out.reqErr != nil:
		return r, out.reqErr
	case out.retry[0]:
		return r, ghclient.GraphQLError{Type: errResourceLimits, Message: "no usable result for the repo"}
	}
	if err := json.Unmarshal(out.data[0], &r); err != nil {
		return r, fmt.Errorf("decoding dependabot alert query: %w", err)
	}
	return r, nil
}

// addAlert counts one open alert and tracks the oldest of its severity.
func addAlert(stats *dependabotStats, oldest map[string]time.Time, a *dependabotAlert) {
	var severity, ecosystem string
	if v := a.SecurityVulnerability; v != nil {
		severity = v.Severity
		if v.Package != nil {
			ecosystem = v.Package.Ecosystem
		}
	}
	sev := alertSeverity(severity)
	stats.count[alertKey{sev, alertEcosystem(ecosystem), alertScope(a.DependencyScope)}]++
	if t, ok := oldest[sev]; !a.CreatedAt.IsZero() && (!ok || a.CreatedAt.Before(t)) {
		oldest[sev] = a.CreatedAt
	}
}

// alertSeverity maps GitHub's severity to github.dependabot.alert.severity:
// MODERATE is medium; UNKNOWN, a missing severity and any value GitHub adds
// later are low, so they never raise the critical or high counts and stay
// counted.
func alertSeverity(s string) string {
	switch strings.ToUpper(s) {
	case "CRITICAL":
		return semconv.AttrGitHubDependabotAlertSeverityCritical
	case "HIGH":
		return semconv.AttrGitHubDependabotAlertSeverityHigh
	case "MODERATE", "MEDIUM":
		return semconv.AttrGitHubDependabotAlertSeverityMedium
	default:
		return semconv.AttrGitHubDependabotAlertSeverityLow
	}
}

// alertEcosystem maps GitHub's ecosystem to github.dependabot.alert.ecosystem:
// the lower-case name when the registry lists it, other for any other value
// or none.
func alertEcosystem(e string) string {
	e = strings.ToLower(e)
	if slices.Contains(semconv.AttrGitHubDependabotAlertEcosystemValues(), e) {
		return e
	}
	return semconv.AttrGitHubDependabotAlertEcosystemOther
}

// alertScope maps GitHub's dependency scope to github.dependabot.alert.scope:
// development for DEVELOPMENT, runtime for RUNTIME and for no scope, so an
// alert is never hidden as a development-only one.
func alertScope(s string) string {
	if strings.EqualFold(s, "DEVELOPMENT") {
		return semconv.AttrGitHubDependabotAlertScopeDevelopment
	}
	return semconv.AttrGitHubDependabotAlertScopeRuntime
}

// ObservableRegistration returns a metric.Callback for the Dependabot gauges.
func (c *DependabotCollector) ObservableRegistration(coll *DependabotCollection) metric.Callback {
	return func(_ context.Context, obs metric.Observer) error {
		if coll == nil {
			return nil
		}
		for _, r := range coll.results {
			base := []attribute.KeyValue{
				attribute.String(semconv.AttrExporterTarget, r.target),
				attribute.String(semconv.AttrVCSOwnerName, r.org),
				attribute.String(semconv.AttrVCSRepositoryName, r.repo),
			}

			var enabled int64
			if r.stats.enabled {
				enabled = 1
			}
			obs.ObserveInt64(c.enabled, enabled, metric.WithAttributes(base...))

			for k, n := range r.stats.count {
				attrs := make([]attribute.KeyValue, 0, len(base)+3)
				attrs = append(attrs, base...)
				attrs = append(attrs,
					attribute.String(semconv.AttrGitHubDependabotAlertSeverity, k.severity),
					attribute.String(semconv.AttrGitHubDependabotAlertEcosystem, k.ecosystem),
					attribute.String(semconv.AttrGitHubDependabotAlertScope, k.scope))
				obs.ObserveInt64(c.alertCount, n, metric.WithAttributes(attrs...))
			}

			for sev, age := range r.stats.age {
				attrs := make([]attribute.KeyValue, 0, len(base)+1)
				attrs = append(attrs, base...)
				attrs = append(attrs, attribute.String(semconv.AttrGitHubDependabotAlertSeverity, sev))
				obs.ObserveFloat64(c.alertAge, age, metric.WithAttributes(attrs...))
			}
		}
		return nil
	}
}

// ObservableInstruments returns the observable instruments for batch RegisterCallback.
func (c *DependabotCollector) ObservableInstruments() []metric.Observable {
	return []metric.Observable{c.alertCount, c.alertAge, c.enabled}
}
