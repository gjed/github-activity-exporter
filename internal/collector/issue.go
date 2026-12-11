package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/shurcooL/githubv4"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	"github.com/gjed/github-activity-exporter/internal/filter"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// issueCountRepo is a repo's issue counts without listing issues: the
// per-state totals, the oldest open issue and one page of labels, each with
// the number of issues carrying it. $states is nullable: nil means every state.
type issueCountRepo struct {
	Open   struct{ TotalCount int64 } `graphql:"open: issues(states: OPEN)"`
	Closed struct{ TotalCount int64 } `graphql:"closed: issues(states: CLOSED)"`
	Oldest struct {
		Nodes []struct{ CreatedAt time.Time }
	} `graphql:"oldest: issues(first: 1, states: OPEN, orderBy: {field: CREATED_AT, direction: ASC})"`
	Labels struct {
		Nodes []struct {
			Name   string
			Issues struct{ TotalCount int64 } `graphql:"issues(states: $states)"`
		}
		PageInfo pageInfo
	} `graphql:"labels(first: 100, after: $cursor)"`
}

// issueCountQuery reads one repo's issueCountRepo.
type issueCountQuery struct {
	Repository issueCountRepo `graphql:"repository(owner: $owner, name: $name)"`
}

// issueCountBatch reads issueCountRepo for each repo of a batch, with the
// variables of issueCountQuery except owner and name.
var issueCountBatch = repoBatchQuery{
	name:      "IssueCountBatch",
	selection: selectionOf(reflect.TypeFor[issueCountRepo]()),
	varDecls:  "$states: [IssueState!], $cursor: String",
}

// issueListQuery pages a repo's issues for the title filter. GitHub caps an
// issue at 100 labels, so labels(first: 100) reads all of them.
type issueListQuery struct {
	Repository struct {
		Issues struct {
			Nodes []struct {
				State     string // "OPEN" or "CLOSED"
				Title     string
				CreatedAt time.Time
				Labels    struct {
					Nodes []struct{ Name string }
				} `graphql:"labels(first: 100)"`
			}
			PageInfo pageInfo
		} `graphql:"issues(first: 100, states: $states, after: $cursor)"`
	} `graphql:"repository(owner: $owner, name: $name)"`
}

// issueItemsQuery pages a repo's open issues for github.issue.open.duration.
// URL is the repository's web URL on its own host, for
// vcs.repository.url.full. It names no variable but owner, name and cursor:
// githubv4 declares every variable it is given.
type issueItemsQuery struct {
	Repository struct {
		URL    string
		Issues struct {
			Nodes []struct {
				Number    int
				Title     string
				CreatedAt time.Time
			}
			PageInfo pageInfo
		} `graphql:"issues(first: 100, states: OPEN, after: $cursor)"`
	} `graphql:"repository(owner: $owner, name: $name)"`
}

// pageInfo is the GraphQL connection paging state.
type pageInfo struct {
	HasNextPage bool
	EndCursor   githubv4.String
}

// IssueCollector reads GitHub issues via GraphQL, which unlike the REST
// issues list never returns pull requests, and records OTel metrics.
type IssueCollector struct {
	gql       BatchGraphQLClient
	filter    *filter.IssueFilter
	logger    *slog.Logger
	batchSize int
	limiter   *Limiter
	tracer    trace.Tracer

	// states is the GraphQL $states variable for filters.issues.states:
	// nil when unset (every state), empty when no valid state is listed.
	states *[]githubv4.IssueState
	// listIssues is set when title patterns are configured: counts then
	// depend on titles, so the issues are paged instead of counted.
	listIssues bool
	// issueItems is WithIssueItems: every open issue is paged for
	// github.issue.open.duration.
	issueItems bool

	// OTel instruments.
	// issueCount matches the registry instrument (updowncounter) via its
	// observable variant so we can report a full snapshot each cycle.
	issueCount metric.Int64ObservableUpDownCounter
	issueAge   metric.Float64ObservableGauge
	// openDuration is nil unless issueItems.
	openDuration metric.Float64ObservableGauge
}

// issueStats aggregates per-repo issue data for observable gauge callbacks.
type issueStats struct {
	// countByState: state → count ("open", "closed")
	countByState map[string]int64
	// countByLabel: label → count
	countByLabel map[string]int64
	// oldestOpenAge is the age in seconds of the oldest open issue, or 0 if none.
	oldestOpenAge float64
	// repoURL is the repository's web URL, read with the items; empty
	// unless issueItems.
	repoURL string
	// items holds the open issues that pass the filters; empty unless
	// issueItems.
	items []issueItem
}

// issueItem is an open issue for github.issue.open.duration.
type issueItem struct {
	number int
	title  string
	// open is the seconds from creation to the read.
	open float64
}

// IssueCollectResult holds the per-repo stats after a Collect call.
type IssueCollectResult struct {
	target string
	org    string
	repo   string
	stats  issueStats
}

// IssueCollection holds results from one collection cycle.
type IssueCollection struct {
	results []IssueCollectResult

	// failed lists the FullName of repos whose collection failed this cycle.
	failed []string
	// errType is the error.type of the first failure, in repo order.
	errType string
}

// FailedRepos returns the FullName of every repo whose collection failed.
func (c *IssueCollection) FailedRepos() []string { return c.failed }

// NewIssueCollector creates an IssueCollector that records metrics on the given meter.
func NewIssueCollector(
	gql BatchGraphQLClient,
	filterCfg config.IssueFilters,
	meter metric.Meter,
	logger *slog.Logger,
	opts ...Option,
) (*IssueCollector, error) {
	if logger == nil {
		logger = slog.Default()
	}
	o := applyOptions(opts)

	c := &IssueCollector{
		gql:        gql,
		filter:     filter.NewIssueFilter(filterCfg),
		logger:     logger,
		batchSize:  o.batchSize,
		limiter:    o.limiter,
		tracer:     o.tracer,
		states:     issueStates(filterCfg.States),
		listIssues: len(filterCfg.ExcludeTitleRegexps) > 0,
		issueItems: o.issueItems,
	}

	var err error

	c.issueCount, err = meter.Int64ObservableUpDownCounter(semconv.MetricGitHubIssueCount,
		metric.WithDescription("Number of GitHub issues grouped by state and label."),
		metric.WithUnit("{issue}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubIssueCount, err)
	}

	c.issueAge, err = meter.Float64ObservableGauge(semconv.MetricGitHubIssueAge,
		metric.WithDescription("Age of the oldest open issue in seconds."),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubIssueAge, err)
	}

	if c.issueItems {
		c.openDuration, err = meter.Float64ObservableGauge(semconv.MetricGitHubIssueOpenDuration,
			metric.WithDescription("Time an issue has been open, one series per open issue."),
			metric.WithUnit("s"),
		)
		if err != nil {
			return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubIssueOpenDuration, err)
		}
	}

	return c, nil
}

// Collect fetches issues for all repos and returns an IssueCollection.
// Issue counts are read graphql_batch_size repos per request; the title
// filter listing pages each repo on its own. With WithIssueItems each repo's
// open issues are then paged too, 100 per request.
func (c *IssueCollector) Collect(ctx context.Context, target string, repos []discovery.Repo) (*IssueCollection, error) {
	// unit is one repo's outcome; ctx is the context of the span of the unit
	// the repo was collected in.
	type unit struct {
		repo  discovery.Repo
		stats issueStats
		err   error
		ctx   context.Context
	}
	var units []unit

	if c.listIssues || (c.states != nil && len(*c.states) == 0) {
		// One repo per unit; results are merged in repo order.
		stats := make([]issueStats, len(repos))
		errs := make([]error, len(repos))
		ctxs := make([]context.Context, len(repos))
		for i := range errs {
			errs[i] = errNotStarted
			ctxs[i] = ctx
		}
		c.limiter.each(ctx, len(repos), func(i int) {
			rctx, span := startRepo(ctx, c.tracer, repos[i])
			ctxs[i] = rctx
			stats[i], errs[i] = c.collectRepo(rctx, target, repos[i])
			endRepo(span, errs[i])
		})
		for i, repo := range repos {
			units = append(units, unit{repo, stats[i], errs[i], ctxs[i]})
		}
	} else {
		bs, stats, errs, ctxs := eachBatch(ctx, c.limiter, c.tracer, repos, c.batchSize, c.countBatch)
		for i, batch := range bs {
			for j, repo := range batch {
				units = append(units, unit{repo, stats[i][j], errs[i][j], ctxs[i]})
			}
		}
	}

	if c.issueItems {
		// A listing that never starts, because ctx is done, leaves the repo
		// failed with errNotStarted, as in the count phase.
		pending := make([]bool, len(units))
		for i := range units {
			if units[i].err == nil {
				pending[i] = true
				units[i].err = errNotStarted
			}
		}
		c.limiter.each(ctx, len(units), func(i int) {
			if !pending[i] {
				return
			}
			u := &units[i]
			rctx, span := startRepo(ctx, c.tracer, u.repo)
			u.err = c.listItems(rctx, u.repo, &u.stats)
			endRepo(span, u.err)
			if u.err != nil {
				u.ctx = rctx
			}
		})
	}

	coll := &IssueCollection{}
	for _, u := range units {
		if u.err != nil {
			c.logger.ErrorContext(u.ctx, "issue collection failed for repo",
				semconv.AttrExporterTarget, target,
				semconv.AttrVCSOwnerName, u.repo.Owner,
				semconv.AttrVCSRepositoryName, u.repo.Name,
				"err", u.err,
			)
			coll.failed = append(coll.failed, u.repo.FullName)
			if coll.errType == "" {
				coll.errType = ghclient.ErrorType(u.err)
			}
			continue
		}
		coll.results = append(coll.results, IssueCollectResult{
			target: target,
			org:    u.repo.Owner,
			repo:   u.repo.Name,
			stats:  u.stats,
		})
	}
	return coll, nil
}

// listItems pages the repo's open issues and records those passing the issue
// filters in stats.items, none when filters.issues.states leaves out open.
// It reads only fields set at construction, so repos can run concurrently.
func (c *IssueCollector) listItems(ctx context.Context, repo discovery.Repo, stats *issueStats) error {
	if !c.stateAllowed(githubv4.IssueStateOpen) {
		return nil
	}
	scanTime := time.Now()
	var cursor *githubv4.String
	for {
		var q issueItemsQuery
		vars := map[string]interface{}{
			"owner":  githubv4.String(repo.Owner),
			"name":   githubv4.String(repo.Name),
			"cursor": cursor,
		}
		if err := c.gql.Query(ctx, &q, vars); err != nil {
			return fmt.Errorf("graphql issue items query for %s: %w", repo.FullName, err)
		}
		if stats.repoURL == "" {
			stats.repoURL = q.Repository.URL
		}
		for _, iss := range q.Repository.Issues.Nodes {
			if !c.filter.Match(filter.Issue{State: "open", Title: iss.Title}) {
				continue
			}
			stats.items = append(stats.items, issueItem{
				number: iss.Number,
				title:  iss.Title,
				open:   scanTime.Sub(iss.CreatedAt).Seconds(),
			})
		}
		if !q.Repository.Issues.PageInfo.HasNextPage {
			return nil
		}
		end := q.Repository.Issues.PageInfo.EndCursor
		cursor = &end
	}
}

// countBatch reads the issue counts of repos with one batched query. A repo
// GitHub answered with an error fails; a repo with more label pages continues
// with per-repo queries; a repo without a usable batched result is counted
// with per-repo queries from the start. It reads only fields set at
// construction, so batches can run concurrently.
func (c *IssueCollector) countBatch(ctx context.Context, repos []discovery.Repo) ([]issueStats, []error) {
	stats := make([]issueStats, len(repos))
	errs := make([]error, len(repos))
	q := issueCountBatch
	q.vars = map[string]any{"states": c.states, "cursor": nil}
	out := runRepoBatch(ctx, c.gql, q, repos)

	for i, repo := range repos {
		stats[i] = newIssueStats()
		switch {
		case out.failed[i] != nil:
			errs[i] = fmt.Errorf("graphql issue count query for %s: %w", repo.FullName, out.failed[i])
		case out.retry[i]:
			errs[i] = c.countRepo(ctx, repo, &stats[i], nil)
		default:
			var r issueCountRepo
			if err := json.Unmarshal(out.data[i], &r); err != nil {
				errs[i] = fmt.Errorf("decoding issue counts of %s: %w", repo.FullName, err)
				continue
			}
			if cursor := c.applyCount(&stats[i], &r, true); cursor != nil {
				errs[i] = c.countRepo(ctx, repo, &stats[i], cursor)
			}
		}
	}
	return stats, errs
}

func newIssueStats() issueStats {
	return issueStats{
		countByState: make(map[string]int64),
		countByLabel: make(map[string]int64),
	}
}

// issueStates maps filters.issues.states to the GraphQL $states variable.
func issueStates(states []string) *[]githubv4.IssueState {
	if len(states) == 0 {
		return nil
	}
	out := []githubv4.IssueState{}
	for _, st := range []githubv4.IssueState{githubv4.IssueStateOpen, githubv4.IssueStateClosed} {
		if slices.ContainsFunc(states, func(s string) bool { return strings.EqualFold(s, string(st)) }) {
			out = append(out, st)
		}
	}
	return &out
}

// stateAllowed reports whether filters.issues.states lets issues in st through.
func (c *IssueCollector) stateAllowed(st githubv4.IssueState) bool {
	return c.states == nil || slices.Contains(*c.states, st)
}

// collectRepo computes the issue stats of a single repo.
func (c *IssueCollector) collectRepo(ctx context.Context, _ string, repo discovery.Repo) (issueStats, error) {
	stats := newIssueStats()
	if c.states != nil && len(*c.states) == 0 {
		// No configured state is a valid issue state: nothing passes.
		return stats, nil
	}
	if c.listIssues {
		return stats, c.listRepo(ctx, repo, &stats)
	}
	return stats, c.countRepo(ctx, repo, &stats, nil)
}

// countRepo fills stats from GraphQL totalCounts, starting at the label page
// after cursor, or at the first page with the state totals when cursor is nil.
// Only valid without title patterns, which totalCount cannot apply.
func (c *IssueCollector) countRepo(ctx context.Context, repo discovery.Repo, stats *issueStats, cursor *githubv4.String) error {
	for {
		var q issueCountQuery
		if err := c.gql.Query(ctx, &q, c.vars(repo, cursor)); err != nil {
			return fmt.Errorf("graphql issue count query for %s: %w", repo.FullName, err)
		}
		if cursor = c.applyCount(stats, &q.Repository, cursor == nil); cursor == nil {
			return nil
		}
	}
}

// applyCount adds one page of r to stats, with the state totals and oldest
// issue when first, and returns the cursor of the next label page, nil on the
// last. A state or label with no issue is left out, as when issues are listed.
func (c *IssueCollector) applyCount(stats *issueStats, r *issueCountRepo, first bool) *githubv4.String {
	if first {
		if n := r.Open.TotalCount; n > 0 && c.stateAllowed(githubv4.IssueStateOpen) {
			stats.countByState["open"] = n
			if len(r.Oldest.Nodes) > 0 {
				stats.oldestOpenAge = time.Since(r.Oldest.Nodes[0].CreatedAt).Seconds()
			}
		}
		if n := r.Closed.TotalCount; n > 0 && c.stateAllowed(githubv4.IssueStateClosed) {
			stats.countByState["closed"] = n
		}
	}

	for _, l := range r.Labels.Nodes {
		if l.Issues.TotalCount > 0 {
			stats.countByLabel[l.Name] = l.Issues.TotalCount
		}
	}

	if !r.Labels.PageInfo.HasNextPage {
		return nil
	}
	end := r.Labels.PageInfo.EndCursor
	return &end
}

// listRepo pages the repo's issues and fills stats from those passing the
// issue filters.
func (c *IssueCollector) listRepo(ctx context.Context, repo discovery.Repo, stats *issueStats) error {
	var oldestOpenCreatedAt time.Time
	var cursor *githubv4.String
	for {
		var q issueListQuery
		if err := c.gql.Query(ctx, &q, c.vars(repo, cursor)); err != nil {
			return fmt.Errorf("graphql issue list query for %s: %w", repo.FullName, err)
		}

		for _, iss := range q.Repository.Issues.Nodes {
			state := strings.ToLower(iss.State) // "open" or "closed"

			labels := make([]string, 0, len(iss.Labels.Nodes))
			for _, l := range iss.Labels.Nodes {
				labels = append(labels, l.Name)
			}

			if !c.filter.Match(filter.Issue{State: state, Title: iss.Title, Labels: labels}) {
				continue
			}

			stats.countByState[state]++
			for _, l := range labels {
				stats.countByLabel[l]++
			}
			if state == "open" && (oldestOpenCreatedAt.IsZero() || iss.CreatedAt.Before(oldestOpenCreatedAt)) {
				oldestOpenCreatedAt = iss.CreatedAt
			}
		}

		if !q.Repository.Issues.PageInfo.HasNextPage {
			break
		}
		end := q.Repository.Issues.PageInfo.EndCursor
		cursor = &end
	}

	if !oldestOpenCreatedAt.IsZero() {
		stats.oldestOpenAge = time.Since(oldestOpenCreatedAt).Seconds()
	}
	return nil
}

// vars returns the variables of the issue queries.
func (c *IssueCollector) vars(repo discovery.Repo, cursor *githubv4.String) map[string]interface{} {
	return map[string]interface{}{
		"owner":  githubv4.String(repo.Owner),
		"name":   githubv4.String(repo.Name),
		"states": c.states,
		"cursor": cursor,
	}
}

// ObservableRegistration returns a metric.Callback for the issue gauge instruments.
func (c *IssueCollector) ObservableRegistration(coll *IssueCollection) metric.Callback {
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

			// issue.count by state
			for state, cnt := range r.stats.countByState {
				attrs := append(base, attribute.String(semconv.AttrGitHubIssueState, state)) //nolint:gocritic
				obs.ObserveInt64(c.issueCount, cnt, metric.WithAttributes(attrs...))
			}

			// issue.count by label
			for label, cnt := range r.stats.countByLabel {
				attrs := append(base, attribute.String(semconv.AttrGitHubIssueLabel, label)) //nolint:gocritic
				obs.ObserveInt64(c.issueCount, cnt, metric.WithAttributes(attrs...))
			}

			// issue.age (oldest open)
			if r.stats.oldestOpenAge > 0 {
				obs.ObserveFloat64(c.issueAge, r.stats.oldestOpenAge,
					metric.WithAttributes(base...))
			}

			// issue.open.duration: one point per open issue.
			if c.openDuration != nil {
				for _, it := range r.stats.items {
					attrs := make([]attribute.KeyValue, 0, len(base)+3)
					attrs = append(attrs, base...)
					if r.stats.repoURL != "" {
						attrs = append(attrs, attribute.String(semconv.AttrVCSRepositoryURLFull, r.stats.repoURL))
					}
					attrs = append(attrs,
						attribute.Int(semconv.AttrGitHubIssueNumber, it.number),
						attribute.String(semconv.AttrGitHubIssueTitle, it.title))
					obs.ObserveFloat64(c.openDuration, it.open, metric.WithAttributes(attrs...))
				}
			}
		}
		return nil
	}
}

// ObservableInstruments returns the observable instruments for batch RegisterCallback.
func (c *IssueCollector) ObservableInstruments() []metric.Observable {
	obs := []metric.Observable{c.issueCount, c.issueAge}
	if c.openDuration != nil {
		obs = append(obs, c.openDuration)
	}
	return obs
}
