// Package collector implements the GitHub data collectors that fetch PR and
// issue state and record OTel metrics.
package collector

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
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

const defaultLookbackDays = 30

// Page sizes of prRepo100 and prRepo25, which struct tags cannot take from
// constants; the fixture client serves pages of these sizes.
const (
	prPageSize       = 100
	prChecksPageSize = 25
)

// GraphQLClient is the minimal interface used by PRCollector (satisfied by
// *githubv4.Client).
type GraphQLClient interface {
	Query(ctx context.Context, q interface{}, variables map[string]interface{}) error
}

// prNode is the GraphQL response shape for a single PR node.
type prNode struct {
	Number      int
	State       string // "OPEN", "CLOSED", "MERGED"
	IsDraft     bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
	MergedAt    *time.Time
	ClosedAt    *time.Time
	HeadRefName string
	Additions   int
	Deletions   int
	// Author is nil when the author account was deleted.
	Author *struct {
		Typename string `graphql:"__typename"`
		Login    string
	}
	// MergedBy is nil for a PR that is not merged and when the merger
	// account was deleted.
	MergedBy *struct{ Login string }
	Labels   struct {
		Nodes []struct{ Name string }
	} `graphql:"labels(first: 20)"`
	Reviews struct {
		Nodes []struct{ State string }
	} `graphql:"reviews(first: 50)"`
	ReviewDecision *string
}

// prChecksFields are the fields behind github.pr.checks, read only by the
// open scan with PRChecks.
type prChecksFields struct {
	// Mergeable is the GraphQL MergeableState: MERGEABLE, CONFLICTING or
	// UNKNOWN.
	Mergeable string
	// Commits holds the head commit; its rollup is nil when it has no checks.
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct{ State string }
			}
		}
	} `graphql:"commits(last: 1)"`
}

// prTitleField is the title of a PR, read with PRItems by both scans.
type prTitleField struct{ Title string }

// prApprovalField is the first approving review of a PR, read with PRItems by
// the open scan only. Reviews come oldest first.
type prApprovalField struct {
	Approved struct {
		Nodes []struct{ SubmittedAt time.Time }
	} `graphql:"approved: reviews(states: APPROVED, first: 1)"`
}

// The node types of the PR queries, one per combination of optional fields:
// githubv4 builds the query text from struct tags, so a field that is not
// asked for must not be in the type. prScanNode is the union the scans read.
type (
	// prChecksNode is the open scan node with PRChecks.
	prChecksNode struct {
		prNode
		prChecksFields
	}
	// prItemsNode is the open scan node with PRItems.
	prItemsNode struct {
		prNode
		prTitleField
		prApprovalField
	}
	// prTitleNode is the event scan node with PRItems.
	prTitleNode struct {
		prNode
		prTitleField
	}
	// prScanNode is what the scans read from a page of any shape; the fields
	// the shape does not ask for are zero. It is also the open scan node with
	// PRChecks and PRItems, which asks for every field.
	prScanNode struct {
		prNode
		prChecksFields
		prTitleField
		prApprovalField
	}
)

// prConn is a page of PRs of node type N.
type prConn[N any] struct {
	Nodes    []N
	PageInfo pageInfo
}

// prRepo100 and prRepo25 are the repository of the PR queries: the page size
// is a struct tag, so it is a type. The checks make a page heavy enough that
// GitHub answers 100 PRs with HTTP 502, so the open scan with PRChecks pages
// 25 at a time; see openspec/changes/archive/*-pr-open-breakdown/design.md.
// URL is the repository's web URL on its own host, for
// vcs.repository.url.full.
type prRepo100[N any] struct {
	URL          string
	PullRequests prConn[N] `graphql:"pullRequests(first: 100, states: $states, labels: $labels, orderBy: $orderBy, after: $cursor)"`
}

type prRepo25[N any] struct {
	URL          string
	PullRequests prConn[N] `graphql:"pullRequests(first: 25, states: $states, labels: $labels, orderBy: $orderBy, after: $cursor)"`
}

// prQuery is the paginated GraphQL v4 query for pull requests, 100 per page,
// with nodes of type N: prNode for the plain query, prItemsNode for the open
// scan with PRItems and prTitleNode for the event scan with PRItems.
// prHeavyQuery is it at 25 per page, for the open scan with PRChecks, with
// prChecksNode, or prScanNode with PRItems too. $states and $labels are
// nullable: nil means no server-side filter.
type (
	prQuery[N any] struct {
		Repository prRepo100[N] `graphql:"repository(owner: $owner, name: $name)"`
	}
	prHeavyQuery[N any] struct {
		Repository prRepo25[N] `graphql:"repository(owner: $owner, name: $name)"`
	}
)

// prShape is which optional fields a scan's query reads.
type prShape uint8

const (
	// shapePlain reads prNode only: 100 PRs per page.
	shapePlain prShape = iota
	// shapeChecks adds the checks fields: 25 PRs per page.
	shapeChecks
	// shapeItems adds the title and the first approving review.
	shapeItems
	// shapeChecksItems adds both: 25 PRs per page.
	shapeChecksItems
	// shapeTitle adds the title, for the event scan with PRItems.
	shapeTitle
)

// openShape returns the shape of the open scan.
func (c *PRCollector) openShape() prShape {
	switch {
	case c.cfg.PRChecks && c.cfg.PRItems:
		return shapeChecksItems
	case c.cfg.PRChecks:
		return shapeChecks
	case c.cfg.PRItems:
		return shapeItems
	}
	return shapePlain
}

// eventShape returns the shape of the event scan.
func (c *PRCollector) eventShape() prShape {
	if c.cfg.PRItems {
		return shapeTitle
	}
	return shapePlain
}

// PRCollectorConfig holds configurable limits for the PR collector.
type PRCollectorConfig struct {
	// LookbackDays caps how far back the event window reaches. Defaults to 30.
	LookbackDays int
	// Limiter runs the repos of a cycle concurrently; nil runs them one at
	// a time. Share one Limiter between the collectors of a target.
	Limiter *Limiter
	// Tracer records each repo as a github_exporter.repo span under the
	// context passed to Collect; nil records nothing.
	Tracer trace.Tracer
	// PRAuthor adds github.pr.author to vcs.change.count, the created, merged,
	// closed and automerged counters and the close duration and size
	// histograms.
	PRAuthor bool
	// PRMergedBy adds github.pr.merged_by to github.pr.merged.
	PRMergedBy bool
	// PRChecks makes the open scan read each PR's checks state and
	// mergeability, for github.pr.checks.
	PRChecks bool
	// PRItems records one series per open PR (vcs.change.duration and
	// vcs.change.time_to_approval) and per PR merged in the last 30 days
	// (vcs.change.time_to_merge). The open scan then also reads each PR's
	// title and first approving review, and the event scan its title.
	PRItems bool
}

// PRCollector fetches PRs via GraphQL and records OTel metrics.
type PRCollector struct {
	gql    GraphQLClient
	filter *filter.PRFilter
	cfg    PRCollectorConfig
	logger *slog.Logger

	// windows holds each repo's event scan state, keyed by FullName. Only
	// the Runner goroutine of the collector's target calls Collect, and only
	// Collect itself reads or writes it, never the per-repo workers.
	windows map[string]*eventWindow
	// mergers holds, per repo FullName, the github.pr.merged series that
	// carry github.pr.merged_by and exist: the value is the count of merges
	// not yet added, which recordEvents adds one cycle after the series is
	// created at zero. Only recordEvents and Collect read or write it.
	mergers map[string]map[mergerKey]int64
	// mergedItems holds, per repo FullName, the PRs merged in the last 30
	// days that the event scan saw, by PR number, for vcs.change.time_to_merge.
	// Only Collect reads or writes it, in repo order after the workers.
	mergedItems map[string]map[int]prMergedItem

	// Server-side filter arguments derived from the PR filters; nil means
	// no server-side filter.
	labels      *[]githubv4.String
	eventStates *[]githubv4.PullRequestState
	// skipOpen is true when the states filter excludes both open and draft.
	skipOpen bool

	// OTel instruments.
	// vcs.change.count and issue.count are updowncounters in the registry; the
	// observable variant lets us report a full snapshot each cycle without
	// needing to track deltas manually.
	prCount      metric.Int64ObservableUpDownCounter
	prAge        metric.Float64ObservableGauge
	closeDur     metric.Float64Histogram
	linesAdded   metric.Int64Histogram
	linesRemoved metric.Int64Histogram
	automerged   metric.Int64Counter
	created      metric.Int64Counter
	merged       metric.Int64Counter
	closed       metric.Int64Counter
	reviewStatus metric.Int64ObservableGauge
	ageBucket    metric.Int64ObservableGauge
	// checks is nil unless PRChecks.
	checks metric.Int64ObservableGauge
	// duration, timeToApproval and timeToMerge are nil unless PRItems.
	duration       metric.Float64ObservableGauge
	timeToApproval metric.Float64ObservableGauge
	timeToMerge    metric.Float64ObservableGauge
}

// NewPRCollector creates a PRCollector that records metrics on the given meter.
func NewPRCollector(
	gql GraphQLClient,
	filterCfg config.PRFilters,
	cfg PRCollectorConfig,
	meter metric.Meter,
	logger *slog.Logger,
) (*PRCollector, error) {
	if cfg.LookbackDays <= 0 {
		cfg.LookbackDays = defaultLookbackDays
	}
	if logger == nil {
		logger = slog.Default()
	}

	c := &PRCollector{
		gql:    gql,
		filter: filter.NewPRFilter(filterCfg),
		cfg:    cfg,
		logger: logger,

		windows: make(map[string]*eventWindow),
		mergers: make(map[string]map[mergerKey]int64),

		mergedItems: make(map[string]map[int]prMergedItem),
	}
	c.labels, c.eventStates, c.skipOpen = serverSideFilters(filterCfg)

	var err error

	c.prCount, err = meter.Int64ObservableUpDownCounter(semconv.MetricVCSChangeCount,
		metric.WithDescription("Number of open pull requests grouped by state and label."),
		metric.WithUnit("{change}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricVCSChangeCount, err)
	}

	c.prAge, err = meter.Float64ObservableGauge(semconv.MetricGitHubPrAge,
		metric.WithDescription("Age of the oldest open PR in seconds."),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrAge, err)
	}

	c.closeDur, err = meter.Float64Histogram(semconv.MetricGitHubPrCloseDuration,
		metric.WithDescription("Time from PR creation to close in seconds."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(
			3600, 7200, 14400, 28800, 86400, // 1h, 2h, 4h, 8h, 1d
			172800, 432000, 864000, 1728000, // 2d, 5d, 10d, 20d
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrCloseDuration, err)
	}

	// Shared by both size histograms; see
	// openspec/changes/archive/2026-11-14-pr-author-and-size/design.md.
	lineBuckets := metric.WithExplicitBucketBoundaries(0, 10, 50, 100, 250, 500, 1000, 2500, 5000, 10000)
	c.linesAdded, err = meter.Int64Histogram(semconv.MetricGitHubPrLinesAdded,
		metric.WithDescription("Lines added by a pull request."),
		metric.WithUnit("{line}"),
		lineBuckets,
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrLinesAdded, err)
	}
	c.linesRemoved, err = meter.Int64Histogram(semconv.MetricGitHubPrLinesRemoved,
		metric.WithDescription("Lines removed by a pull request."),
		metric.WithUnit("{line}"),
		lineBuckets,
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrLinesRemoved, err)
	}

	c.automerged, err = meter.Int64Counter(semconv.MetricGitHubPrAutomerged,
		metric.WithDescription("PRs merged with no APPROVED review (automerge proxy)."),
		metric.WithUnit("{pr}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrAutomerged, err)
	}

	c.created, err = meter.Int64Counter(semconv.MetricGitHubPrCreated,
		metric.WithDescription("Number of pull requests created."),
		metric.WithUnit("{pr}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrCreated, err)
	}

	c.merged, err = meter.Int64Counter(semconv.MetricGitHubPrMerged,
		metric.WithDescription("Number of pull requests merged."),
		metric.WithUnit("{pr}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrMerged, err)
	}

	c.closed, err = meter.Int64Counter(semconv.MetricGitHubPrClosed,
		metric.WithDescription("Number of pull requests closed without being merged."),
		metric.WithUnit("{pr}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrClosed, err)
	}

	c.reviewStatus, err = meter.Int64ObservableGauge(semconv.MetricGitHubPrReviewStatus,
		metric.WithDescription("Open PRs grouped by review decision."),
		metric.WithUnit("{pr}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrReviewStatus, err)
	}

	c.ageBucket, err = meter.Int64ObservableGauge(semconv.MetricGitHubPrOpenByAge,
		metric.WithDescription("Open PRs grouped by age bucket."),
		metric.WithUnit("{pr}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrOpenByAge, err)
	}

	if cfg.PRChecks {
		c.checks, err = meter.Int64ObservableGauge(semconv.MetricGitHubPrChecks,
			metric.WithDescription("Open PRs grouped by checks state and mergeability."),
			metric.WithUnit("{pr}"),
		)
		if err != nil {
			return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubPrChecks, err)
		}
	}

	if cfg.PRItems {
		if c.duration, err = meter.Float64ObservableGauge(semconv.MetricVCSChangeDuration,
			metric.WithDescription("Time a pull request has been open, one series per open pull request."),
			metric.WithUnit("s"),
		); err != nil {
			return nil, fmt.Errorf("register %s: %w", semconv.MetricVCSChangeDuration, err)
		}
		if c.timeToApproval, err = meter.Float64ObservableGauge(semconv.MetricVCSChangeTimeToApproval,
			metric.WithDescription("Time from creation to the first approval of an open pull request."),
			metric.WithUnit("s"),
		); err != nil {
			return nil, fmt.Errorf("register %s: %w", semconv.MetricVCSChangeTimeToApproval, err)
		}
		if c.timeToMerge, err = meter.Float64ObservableGauge(semconv.MetricVCSChangeTimeToMerge,
			metric.WithDescription("Time from creation to merge of a pull request merged in the last 30 days."),
			metric.WithUnit("s"),
		); err != nil {
			return nil, fmt.Errorf("register %s: %w", semconv.MetricVCSChangeTimeToMerge, err)
		}
	}

	return c, nil
}

// serverSideFilters maps the PR filters GraphQL can apply to query
// arguments: include_labels to $labels (any-of, as the client-side rule) and
// states to the event scan's $states. The client-side filter re-checks every
// rule, so these only reduce traffic.
func serverSideFilters(cfg config.PRFilters) (labels *[]githubv4.String, states *[]githubv4.PullRequestState, skipOpen bool) {
	if len(cfg.IncludeLabels) > 0 {
		l := make([]githubv4.String, 0, len(cfg.IncludeLabels))
		for _, name := range cfg.IncludeLabels {
			l = append(l, githubv4.String(name))
		}
		labels = &l
	}
	if len(cfg.States) == 0 {
		return labels, nil, false
	}
	seen := make(map[githubv4.PullRequestState]bool)
	var st []githubv4.PullRequestState
	for _, s := range cfg.States {
		var gs githubv4.PullRequestState
		switch strings.ToLower(s) {
		case semconv.AttrGitHubPrStateOpen, semconv.AttrGitHubPrStateDraft:
			gs = githubv4.PullRequestStateOpen
		case semconv.AttrGitHubPrStateClosed:
			gs = githubv4.PullRequestStateClosed
		case semconv.AttrGitHubPrStateMerged:
			gs = githubv4.PullRequestStateMerged
		default:
			continue
		}
		if !seen[gs] {
			seen[gs] = true
			st = append(st, gs)
		}
	}
	if len(st) > 0 {
		states = &st
	}
	return labels, states, !seen[githubv4.PullRequestStateOpen] && len(st) > 0
}

// prStats aggregates per-repo PR data for observable instrument callbacks.
type prStats struct {
	// repoURL is the repository's web URL, read with the open scan; empty
	// when the scan read no page.
	repoURL string
	// countByStateAndLabel: (state, label, author) → count for the
	// vcs.change.count dimension.
	countByStateAndLabel map[stateLabel]int64
	// authors holds the authors of the open PRs; empty unless PRAuthor.
	authors map[string]bool
	// reviewStatusCount: reviewStatus → count of open PRs
	reviewStatusCount map[string]int64
	// ageBucketCount: (state, label, age bucket) → count of open PRs, with
	// the same state and label points as countByStateAndLabel.
	ageBucketCount map[ageBucketKey]int64
	// checksCount: (state, label, checks state, mergeable) → count of open
	// PRs; empty unless PRChecks.
	checksCount map[checksKey]int64
	// oldestOpenAge is the age in seconds of the oldest open PR, or 0 if none.
	oldestOpenAge float64
	// items holds the open selected PRs; empty unless PRItems.
	items []prOpenItem
	// merged holds the retained PRs merged in the last 30 days; empty unless
	// PRItems.
	merged []prMergedItem
}

// prItemID is what identifies a PR in the per-PR series.
type prItemID struct {
	number  int
	title   string
	headRef string
	// author is the github.pr.author value, empty without PRAuthor.
	author string
}

// prOpenItem is an open PR for vcs.change.duration and
// vcs.change.time_to_approval.
type prOpenItem struct {
	prItemID
	// state is the vcs.change.state value: open, or wip for a draft.
	state string
	// open is the seconds from creation to the open scan.
	open float64
	// approval is the seconds from creation to the first approving review;
	// valid when approved.
	approval float64
	approved bool
}

// prMergedItem is a PR merged in the last 30 days, for
// vcs.change.time_to_merge.
type prMergedItem struct {
	prItemID
	repoURL  string
	mergedAt time.Time
	// toMerge is the seconds from creation to merge.
	toMerge float64
}

type stateLabel struct{ state, label, author string }

type ageBucketKey struct{ state, label, bucket string }

type checksKey struct{ state, label, checks, mergeable string }

// prEvents holds the PR events of one repo in one event window. They are
// recorded only once both scans of the repo succeed.
type prEvents struct {
	// byAuthor counts the events per github.pr.author; the key is empty
	// without PRAuthor and for a deleted account.
	byAuthor map[string]eventCounts
	// mergers counts the merged PRs that have a github.pr.merged_by value
	// per (author, merger); empty without PRMergedBy.
	mergers map[mergerKey]int64
	// ended holds the PRs merged or closed in the window.
	ended []endedPR
	// merged holds the PRs merged in the window, for time_to_merge; empty
	// unless PRItems.
	merged []prMergedItem
	// counted maps each event counted in this scan to its time.
	counted map[eventKey]time.Time
}

// eventCounts is the number of PR events of one author in one event window.
// merged counts the merged PRs without a github.pr.merged_by value, which
// is all of them without PRMergedBy.
type eventCounts struct{ created, merged, closed, automerged int64 }

// mergerKey is a github.pr.author and github.pr.merged_by pair; either is
// empty when the attribute is off or the account was deleted.
type mergerKey struct{ author, mergedBy string }

// endedPR is one merged or closed PR, recorded on the histograms.
type endedPR struct {
	duration       float64 // seconds from creation to merge or close
	added, removed int64
	author         string // github.pr.author value, see PRCollector.author
}

type eventKind uint8

const (
	eventCreated eventKind = iota
	eventMerged
	eventClosed
)

// eventKey identifies one PR event across cycles.
type eventKey struct {
	number int
	kind   eventKind
}

// eventWindow is a repo's event scan state after its last successful cycle.
type eventWindow struct {
	// scanFrom is the start of that cycle's window: the next scan starts
	// there, one cycle before its own window, to catch PRs the previous scan
	// skipped because they were updated while it paged.
	scanFrom time.Time
	// counted holds the events already counted that the next scan can see
	// again, with their time.
	counted map[eventKey]time.Time
}

// CollectResult holds the per-repo stats after a Collect call.
type CollectResult struct {
	target string
	org    string
	repo   string
	stats  prStats
}

// PRCollection holds results from one collection cycle.
type PRCollection struct {
	results []CollectResult

	// failed lists the FullName of repos whose collection failed this cycle.
	failed []string
	// errType is the error.type of the first failure, in repo order.
	errType string
}

// FailedRepos returns the FullName of every repo whose collection failed.
func (c *PRCollection) FailedRepos() []string { return c.failed }

// Collect fetches PRs for all repos and returns a PRCollection.
//
// until is the end of this cycle's event window (the cycle start, which the
// caller stores as the repo's next lastCollectedAt). lastCollectedAt maps
// repo FullName to the end of that repo's previous window. A repo's events
// are those in (max(until − lookback, lastCollectedAt), until]. The event
// scan reaches one window further back and skips events already counted, so
// a PR the previous scan missed because it was updated mid-scan is counted
// now, and no event is counted twice. Repos missing from the map (first
// cycle, newly discovered) record no events; their counters are created at
// zero so that rate()/increase() see the first event.
func (c *PRCollector) Collect(ctx context.Context, target string, repos []discovery.Repo, lastCollectedAt map[string]time.Time, until time.Time) (*PRCollection, error) {
	lookbackCutoff := until.AddDate(0, 0, -c.cfg.LookbackDays)
	coll := &PRCollection{}
	current := make(map[string]bool, len(repos))

	// prRepo is one repo's work: its inputs, read from c.windows before the
	// workers start, and its outcome, written by its worker only.
	type prRepo struct {
		since    time.Time
		ok       bool
		scanFrom time.Time
		counted  map[eventKey]time.Time

		stats  prStats
		events prEvents
		err    error
		// ctx is the context of the repo's span, for its failure record.
		ctx context.Context
	}
	work := make([]prRepo, len(repos))
	for i, repo := range repos {
		current[repo.FullName] = true
		w := &work[i]
		w.since, w.ok = lastCollectedAt[repo.FullName]
		w.scanFrom = w.since
		if win := c.windows[repo.FullName]; win != nil {
			w.counted = win.counted
			if win.scanFrom.Before(w.scanFrom) {
				w.scanFrom = win.scanFrom
			}
		}
		if w.scanFrom.Before(lookbackCutoff) {
			w.scanFrom = lookbackCutoff
		}
		w.err = errNotStarted
		w.ctx = ctx
	}

	tracer := tracerOrNoop(c.cfg.Tracer)
	c.cfg.Limiter.each(ctx, len(repos), func(i int) {
		w := &work[i]
		rctx, span := startRepo(ctx, tracer, repos[i])
		w.ctx = rctx
		w.stats, w.events, w.err = c.collectRepo(rctx, repos[i], w.ok, w.scanFrom, until, w.counted)
		endRepo(span, w.err)
	})

	// Merge in repo order, as a serial loop would.
	for i, repo := range repos {
		w := &work[i]
		if w.err != nil {
			c.logger.ErrorContext(w.ctx, "PR collection failed for repo",
				semconv.AttrExporterTarget, target,
				semconv.AttrVCSOwnerName, repo.Owner,
				semconv.AttrVCSRepositoryName, repo.Name,
				"err", w.err,
			)
			coll.failed = append(coll.failed, repo.FullName)
			if coll.errType == "" {
				coll.errType = ghclient.ErrorType(w.err)
			}
			continue
		}
		c.recordEvents(ctx, target, repo, w.events, w.stats)
		if c.cfg.PRItems {
			w.stats.merged = c.retainMerged(repo.FullName, w.events.merged, until)
		}
		if w.ok {
			c.windows[repo.FullName] = nextWindow(w.since, w.counted, w.events.counted)
		}
		coll.results = append(coll.results, CollectResult{
			target: target,
			org:    repo.Owner,
			repo:   repo.Name,
			stats:  w.stats,
		})
	}

	for name := range c.windows {
		if !current[name] {
			delete(c.windows, name)
		}
	}
	for name := range c.mergers {
		if !current[name] {
			delete(c.mergers, name)
		}
	}
	for name := range c.mergedItems {
		if !current[name] {
			delete(c.mergedItems, name)
		}
	}
	return coll, nil
}

// itemWindow is how long a merged PR keeps its vcs.change.time_to_merge series.
const itemWindow = 30 * 24 * time.Hour

// retainMerged adds the PRs merged in this cycle's window to the repo's
// retained set, drops those merged more than 30 days before until, and
// returns a snapshot. SIMPLIFIED: the set lives in memory, so a restart
// empties it and nothing refills it; the upgrade path is a first-cycle scan
// of the merged PRs updated in the last 30 days.
func (c *PRCollector) retainMerged(repo string, merged []prMergedItem, until time.Time) []prMergedItem {
	kept := c.mergedItems[repo]
	if kept == nil {
		kept = make(map[int]prMergedItem)
		c.mergedItems[repo] = kept
	}
	for _, m := range merged {
		kept[m.number] = m
	}
	snapshot := make([]prMergedItem, 0, len(kept))
	for n, m := range kept {
		if m.mergedAt.Before(until.Add(-itemWindow)) {
			delete(kept, n)
			continue
		}
		snapshot = append(snapshot, m)
	}
	return snapshot
}

// nextWindow keeps the counted events the next scan, which starts at since,
// can see again.
func nextWindow(since time.Time, sets ...map[eventKey]time.Time) *eventWindow {
	w := &eventWindow{scanFrom: since, counted: make(map[eventKey]time.Time)}
	for _, set := range sets {
		for k, t := range set {
			if t.After(since) {
				w.counted[k] = t
			}
		}
	}
	return w
}

// collectRepo runs the open scan and, when the repo has a previous window,
// the event scan for (scanFrom, until].
func (c *PRCollector) collectRepo(
	ctx context.Context,
	repo discovery.Repo,
	scanEvents bool,
	scanFrom, until time.Time,
	counted map[eventKey]time.Time,
) (prStats, prEvents, error) {
	stats, err := c.scanOpen(ctx, repo)
	if err != nil {
		return prStats{}, prEvents{}, err
	}
	if !scanEvents {
		return stats, prEvents{}, nil
	}
	events, err := c.scanEvents(ctx, repo, scanFrom, until, counted)
	if err != nil {
		return prStats{}, prEvents{}, err
	}
	return stats, events, nil
}

// scanOpen reads every open PR (drafts included) with no cap and computes
// the open-state gauges.
func (c *PRCollector) scanOpen(ctx context.Context, repo discovery.Repo) (prStats, error) {
	stats := prStats{
		countByStateAndLabel: make(map[stateLabel]int64),
		authors:              make(map[string]bool),
		reviewStatusCount:    make(map[string]int64),
		ageBucketCount:       make(map[ageBucketKey]int64),
		checksCount:          make(map[checksKey]int64),
	}
	if c.skipOpen {
		return stats, nil
	}

	var oldestOpenCreatedAt time.Time
	scanTime := time.Now()
	states := []githubv4.PullRequestState{githubv4.PullRequestStateOpen}
	order := githubv4.IssueOrder{Field: githubv4.IssueOrderFieldCreatedAt, Direction: githubv4.OrderDirectionAsc}

	repoURL, err := c.paginate(ctx, repo, &states, order, c.openShape(), func(n *prScanNode) bool {
		pr := &n.prNode
		state, labels, ok := c.match(pr)
		if !ok {
			return true
		}

		// vcs.change.count: one point per (state, label) pair, plus the state-only
		// bucket (empty label).
		author := c.author(pr)
		if author != "" {
			stats.authors[author] = true
		}
		stats.countByStateAndLabel[stateLabel{state: state, author: author}]++
		for _, l := range labels {
			stats.countByStateAndLabel[stateLabel{state: state, label: l, author: author}]++
		}

		bucket := ageBucket(scanTime.Sub(pr.CreatedAt))
		stats.ageBucketCount[ageBucketKey{state: state, bucket: bucket}]++
		for _, l := range labels {
			stats.ageBucketCount[ageBucketKey{state: state, label: l, bucket: bucket}]++
		}

		if c.cfg.PRChecks {
			checks, mergeable := n.checksState(), mergeableState(n.Mergeable)
			stats.checksCount[checksKey{state: state, checks: checks, mergeable: mergeable}]++
			for _, l := range labels {
				stats.checksCount[checksKey{state: state, label: l, checks: checks, mergeable: mergeable}]++
			}
		}

		if c.cfg.PRItems {
			item := prOpenItem{
				prItemID: c.itemID(pr, n.Title),
				state:    changeState(state),
				open:     scanTime.Sub(pr.CreatedAt).Seconds(),
			}
			if len(n.Approved.Nodes) > 0 {
				item.approved = true
				item.approval = n.Approved.Nodes[0].SubmittedAt.Sub(pr.CreatedAt).Seconds()
			}
			stats.items = append(stats.items, item)
		}

		if state == semconv.AttrGitHubPrStateOpen {
			if oldestOpenCreatedAt.IsZero() || pr.CreatedAt.Before(oldestOpenCreatedAt) {
				oldestOpenCreatedAt = pr.CreatedAt
			}
			stats.reviewStatusCount[reviewDecisionToStatus(pr.ReviewDecision)]++
		}
		return true
	})
	if err != nil {
		return prStats{}, err
	}

	stats.repoURL = repoURL
	if !oldestOpenCreatedAt.IsZero() {
		stats.oldestOpenAge = time.Since(oldestOpenCreatedAt).Seconds()
	}
	return stats, nil
}

// scanEvents reads PRs by last update, newest first, and stops after the
// first page whose last PR was updated at or before since: every PR with an
// event in (since, until] was updated after since and sits before that point.
// Events in counted were recorded by an earlier cycle and are skipped.
//
// A PR updated while the scan pages jumps to the front, behind the cursor,
// and is missed; the next scan starts at this one's since and counts it.
func (c *PRCollector) scanEvents(ctx context.Context, repo discovery.Repo, since, until time.Time, counted map[eventKey]time.Time) (prEvents, error) {
	ev := prEvents{
		byAuthor: make(map[string]eventCounts),
		mergers:  make(map[mergerKey]int64),
		counted:  make(map[eventKey]time.Time),
	}
	// count reports whether the event at t is in the window and not yet
	// counted, and marks it counted.
	count := func(number int, kind eventKind, t *time.Time) bool {
		if t == nil || !t.After(since) || t.After(until) {
			return false
		}
		k := eventKey{number: number, kind: kind}
		if _, done := counted[k]; done {
			return false
		}
		if _, done := ev.counted[k]; done {
			return false
		}
		ev.counted[k] = *t
		return true
	}
	order := githubv4.IssueOrder{Field: githubv4.IssueOrderFieldUpdatedAt, Direction: githubv4.OrderDirectionDesc}

	repoURL, err := c.paginate(ctx, repo, c.eventStates, order, c.eventShape(), func(node *prScanNode) bool {
		pr := &node.prNode
		cont := pr.UpdatedAt.After(since)
		state, _, ok := c.match(pr)
		if !ok {
			return cont
		}

		author := c.author(pr)
		n := ev.byAuthor[author]
		seen := false
		if count(pr.Number, eventCreated, &pr.CreatedAt) {
			n.created++
		}
		switch {
		case state == semconv.AttrGitHubPrStateMerged && count(pr.Number, eventMerged, pr.MergedAt):
			if merger := c.mergedBy(pr); merger != "" {
				ev.mergers[mergerKey{author, merger}]++
				seen = true
			} else {
				n.merged++
			}
			ev.ended = append(ev.ended, ended(pr, *pr.MergedAt, author))
			if c.cfg.PRItems {
				ev.merged = append(ev.merged, prMergedItem{
					prItemID: c.itemID(pr, node.Title),
					mergedAt: *pr.MergedAt,
					toMerge:  pr.MergedAt.Sub(pr.CreatedAt).Seconds(),
				})
			}
			if !hasApprovedReview(pr.Reviews.Nodes) {
				n.automerged++
			}
		case state == semconv.AttrGitHubPrStateClosed && count(pr.Number, eventClosed, pr.ClosedAt):
			n.closed++
			ev.ended = append(ev.ended, ended(pr, *pr.ClosedAt, author))
		}
		if seen || n != (eventCounts{}) {
			ev.byAuthor[author] = n
		}
		return cont
	})
	if err != nil {
		return prEvents{}, err
	}
	for i := range ev.merged {
		ev.merged[i].repoURL = repoURL
	}
	return ev, nil
}

// ended returns the histogram values of a PR merged or closed at t.
func ended(pr *prNode, t time.Time, author string) endedPR {
	return endedPR{
		duration: t.Sub(pr.CreatedAt).Seconds(),
		added:    int64(pr.Additions),
		removed:  int64(pr.Deletions),
		author:   author,
	}
}

// author returns the github.pr.author value of a PR: its GraphQL login when
// PRAuthor is set, else empty, as for a deleted account.
func (c *PRCollector) author(pr *prNode) string {
	if !c.cfg.PRAuthor || pr.Author == nil {
		return ""
	}
	return pr.Author.Login
}

// mergedBy returns the github.pr.merged_by value of a PR: its GraphQL login
// when PRMergedBy is set, else empty, as for a deleted account.
func (c *PRCollector) mergedBy(pr *prNode) string {
	if !c.cfg.PRMergedBy || pr.MergedBy == nil {
		return ""
	}
	return pr.MergedBy.Login
}

// authorAttrs returns base plus github.pr.author, which is left out when
// author is empty.
func authorAttrs(base []attribute.KeyValue, author string) metric.MeasurementOption {
	if author == "" {
		return metric.WithAttributes(base...)
	}
	return metric.WithAttributes(append(base[:len(base):len(base)],
		attribute.String(semconv.AttrGitHubPrAuthor, author))...)
}

// mergedAttrs returns base plus github.pr.author and github.pr.merged_by,
// each left out when empty.
func mergedAttrs(base []attribute.KeyValue, k mergerKey) metric.MeasurementOption {
	if k.mergedBy == "" {
		return authorAttrs(base, k.author)
	}
	return authorAttrs(append(base[:len(base):len(base)],
		attribute.String(semconv.AttrGitHubPrMergedBy, k.mergedBy)), k.author)
}

// paginate runs the PR query of the given shape with the given states and
// order, calling visit for each node. It stops after the last page, or after
// a page in which visit returned false for the last node. It returns the
// repository's web URL from the first page.
func (c *PRCollector) paginate(
	ctx context.Context,
	repo discovery.Repo,
	states *[]githubv4.PullRequestState,
	order githubv4.IssueOrder,
	shape prShape,
	visit func(*prScanNode) bool,
) (repoURL string, err error) {
	var cursor *githubv4.String
	for {
		vars := map[string]interface{}{
			"owner":   githubv4.String(repo.Owner),
			"name":    githubv4.String(repo.Name),
			"states":  states,
			"labels":  c.labels,
			"orderBy": order,
			"cursor":  cursor,
		}

		page, err := c.queryPage(ctx, vars, shape)
		if err != nil {
			return "", fmt.Errorf("graphql PR query for %s: %w", repo.FullName, err)
		}
		if repoURL == "" {
			repoURL = page.url
		}

		cont := true
		for i := range page.nodes {
			cont = visit(&page.nodes[i])
		}

		if !page.hasNext || !cont {
			return repoURL, nil
		}
		cursor = &page.end
	}
}

// prPage is one page of PRs and the repository's web URL.
type prPage struct {
	url     string
	nodes   []prScanNode
	hasNext bool
	end     githubv4.String
}

// queryPage reads one page of the query of the given shape.
func (c *PRCollector) queryPage(ctx context.Context, vars map[string]interface{}, shape prShape) (prPage, error) {
	switch shape {
	case shapeChecks:
		var q prHeavyQuery[prChecksNode]
		err := c.gql.Query(ctx, &q, vars)
		return scanPage(q.Repository.URL, q.Repository.PullRequests, func(n prChecksNode) prScanNode {
			return prScanNode{prNode: n.prNode, prChecksFields: n.prChecksFields}
		}), err
	case shapeChecksItems:
		var q prHeavyQuery[prScanNode]
		err := c.gql.Query(ctx, &q, vars)
		return scanPage(q.Repository.URL, q.Repository.PullRequests, func(n prScanNode) prScanNode { return n }), err
	case shapeItems:
		var q prQuery[prItemsNode]
		err := c.gql.Query(ctx, &q, vars)
		return scanPage(q.Repository.URL, q.Repository.PullRequests, func(n prItemsNode) prScanNode {
			return prScanNode{prNode: n.prNode, prTitleField: n.prTitleField, prApprovalField: n.prApprovalField}
		}), err
	case shapeTitle:
		var q prQuery[prTitleNode]
		err := c.gql.Query(ctx, &q, vars)
		return scanPage(q.Repository.URL, q.Repository.PullRequests, func(n prTitleNode) prScanNode {
			return prScanNode{prNode: n.prNode, prTitleField: n.prTitleField}
		}), err
	}
	var q prQuery[prNode]
	err := c.gql.Query(ctx, &q, vars)
	return scanPage(q.Repository.URL, q.Repository.PullRequests, func(n prNode) prScanNode {
		return prScanNode{prNode: n}
	}), err
}

// scanPage converts a page of nodes of any shape to a prPage.
func scanPage[N any](url string, conn prConn[N], scan func(N) prScanNode) prPage {
	nodes := make([]prScanNode, len(conn.Nodes))
	for i, n := range conn.Nodes {
		nodes[i] = scan(n)
	}
	return prPage{url, nodes, conn.PageInfo.HasNextPage, conn.PageInfo.EndCursor}
}

// itemID returns the identity of a PR in the per-PR series.
func (c *PRCollector) itemID(pr *prNode, title string) prItemID {
	return prItemID{number: pr.Number, title: title, headRef: pr.HeadRefName, author: c.author(pr)}
}

// match applies the PR filters and returns the normalised state and labels.
func (c *PRCollector) match(pr *prNode) (state string, labels []string, ok bool) {
	labels = make([]string, 0, len(pr.Labels.Nodes))
	for _, l := range pr.Labels.Nodes {
		labels = append(labels, l.Name)
	}
	state = normaliseState(pr.State, pr.IsDraft)
	ok = c.filter.Match(filter.PR{
		State:   state,
		Labels:  labels,
		Author:  authorLogin(pr),
		HeadRef: pr.HeadRefName,
	})
	return state, labels, ok
}

// recordEvents adds a repo's window events to the counters and histograms.
// The counters are always added to, even with zero, so their series exist
// from a repo's first cycle. With PRAuthor that holds for the series without
// the author and for each author with an open PR in the repo or an event in
// the window; an author's first event before then creates its series at its
// own value, which rate() cannot see.
//
// For github.pr.merged_by on github.pr.merged the series without it exist as
// above. One with it is created at zero in the cycle of its first merge, and
// that merge is added in the next cycle, so rate() sees it a cycle late
// instead of never. Mergers are unknown beforehand, so no series is created
// before the first merge.
func (c *PRCollector) recordEvents(ctx context.Context, target string, repo discovery.Repo, ev prEvents, open prStats) {
	base := []attribute.KeyValue{
		attribute.String(semconv.AttrExporterTarget, target),
		attribute.String(semconv.AttrVCSOwnerName, repo.Owner),
		attribute.String(semconv.AttrVCSRepositoryName, repo.Name),
	}
	counts := map[string]eventCounts{"": {}}
	for author := range open.authors {
		counts[author] = eventCounts{}
	}
	for author, n := range ev.byAuthor {
		counts[author] = n
	}
	for author, n := range counts {
		attrs := authorAttrs(base, author)
		c.created.Add(ctx, n.created, attrs)
		c.merged.Add(ctx, n.merged, attrs)
		c.closed.Add(ctx, n.closed, attrs)
		c.automerged.Add(ctx, n.automerged, attrs)
	}
	c.recordMergers(ctx, base, repo.FullName, ev.mergers)
	for _, e := range ev.ended {
		hattrs := authorAttrs(base, e.author)
		c.closeDur.Record(ctx, e.duration, hattrs)
		c.linesAdded.Record(ctx, e.added, hattrs)
		c.linesRemoved.Record(ctx, e.removed, hattrs)
	}
}

// recordMergers adds the merges with a github.pr.merged_by value. A series
// seen before gets its carried merges plus the new ones; a new one is created
// at zero and its merges are carried to the next cycle.
func (c *PRCollector) recordMergers(ctx context.Context, base []attribute.KeyValue, repo string, merged map[mergerKey]int64) {
	seen := c.mergers[repo]
	if seen == nil {
		seen = make(map[mergerKey]int64)
		c.mergers[repo] = seen
	}
	for k, carried := range seen {
		c.merged.Add(ctx, carried+merged[k], mergedAttrs(base, k))
		seen[k] = 0
	}
	for k, n := range merged {
		if _, ok := seen[k]; !ok {
			c.merged.Add(ctx, 0, mergedAttrs(base, k))
			seen[k] = n
		}
	}
}

// ObservableRegistration returns a metric.Callback for the observable instruments.
func (c *PRCollector) ObservableRegistration(coll *PRCollection) metric.Callback {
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

			// vcs.change.count: emit one point per (state, label)
			// combination. Points with empty label carry only the state
			// dimension.
			for sl, cnt := range r.stats.countByStateAndLabel {
				attrs := make([]attribute.KeyValue, 0, len(base)+3)
				attrs = append(attrs, base...)
				if r.stats.repoURL != "" {
					attrs = append(attrs, attribute.String(semconv.AttrVCSRepositoryURLFull, r.stats.repoURL))
				}
				attrs = append(attrs, attribute.String(semconv.AttrVCSChangeState, changeState(sl.state)))
				if sl.label != "" {
					attrs = append(attrs, attribute.String(semconv.AttrGitHubPrLabel, sl.label))
				}
				obs.ObserveInt64(c.prCount, cnt, authorAttrs(attrs, sl.author))
			}

			// pr.age (oldest open)
			if r.stats.oldestOpenAge > 0 {
				obs.ObserveFloat64(c.prAge, r.stats.oldestOpenAge,
					metric.WithAttributes(base...))
			}

			// pr.age_bucket: same state and label points as vcs.change.count.
			for k, cnt := range r.stats.ageBucketCount {
				attrs := make([]attribute.KeyValue, 0, len(base)+3)
				attrs = append(attrs, base...)
				attrs = append(attrs, attribute.String(semconv.AttrGitHubPrState, k.state))
				if k.label != "" {
					attrs = append(attrs, attribute.String(semconv.AttrGitHubPrLabel, k.label))
				}
				attrs = append(attrs, attribute.String(semconv.AttrGitHubPrAgeBucket, k.bucket))
				obs.ObserveInt64(c.ageBucket, cnt, metric.WithAttributes(attrs...))
			}

			// pr.checks: same state and label points as vcs.change.count.
			if c.checks != nil {
				for k, cnt := range r.stats.checksCount {
					attrs := make([]attribute.KeyValue, 0, len(base)+4)
					attrs = append(attrs, base...)
					attrs = append(attrs, attribute.String(semconv.AttrGitHubPrState, k.state))
					if k.label != "" {
						attrs = append(attrs, attribute.String(semconv.AttrGitHubPrLabel, k.label))
					}
					attrs = append(attrs,
						attribute.String(semconv.AttrGitHubPrChecksState, k.checks),
						attribute.String(semconv.AttrGitHubPrMergeable, k.mergeable))
					obs.ObserveInt64(c.checks, cnt, metric.WithAttributes(attrs...))
				}
			}

			if c.duration != nil {
				c.observeItems(obs, base, &r.stats)
			}

			// pr.review_status
			for rs, cnt := range r.stats.reviewStatusCount {
				attrs := append(append([]attribute.KeyValue{}, base...), //nolint:gocritic
					attribute.String(semconv.AttrGitHubPrReviewStatus, rs))
				obs.ObserveInt64(c.reviewStatus, cnt, metric.WithAttributes(attrs...))
			}
		}
		return nil
	}
}

// observeItems observes the per-PR series of a repo: vcs.change.duration and
// vcs.change.time_to_approval for each open PR, vcs.change.time_to_merge for
// each retained merged PR. base holds the exporter.target and repository
// attributes.
func (c *PRCollector) observeItems(obs metric.Observer, base []attribute.KeyValue, stats *prStats) {
	itemAttrs := func(url string, id prItemID, extra ...attribute.KeyValue) metric.MeasurementOption {
		attrs := make([]attribute.KeyValue, 0, len(base)+len(extra)+4)
		attrs = append(attrs, base...)
		if url != "" {
			attrs = append(attrs, attribute.String(semconv.AttrVCSRepositoryURLFull, url))
		}
		attrs = append(attrs,
			attribute.String(semconv.AttrVCSChangeID, strconv.Itoa(id.number)),
			attribute.String(semconv.AttrVCSChangeTitle, id.title),
			attribute.String(semconv.AttrVCSRefHeadName, id.headRef))
		return authorAttrs(append(attrs, extra...), id.author)
	}
	for _, it := range stats.items {
		obs.ObserveFloat64(c.duration, it.open,
			itemAttrs(stats.repoURL, it.prItemID, attribute.String(semconv.AttrVCSChangeState, it.state)))
		if it.approved {
			obs.ObserveFloat64(c.timeToApproval, it.approval, itemAttrs(stats.repoURL, it.prItemID))
		}
	}
	for _, m := range stats.merged {
		obs.ObserveFloat64(c.timeToMerge, m.toMerge, itemAttrs(m.repoURL, m.prItemID))
	}
}

// ObservableInstruments returns the observable instruments for batch RegisterCallback.
func (c *PRCollector) ObservableInstruments() []metric.Observable {
	obs := []metric.Observable{c.prCount, c.prAge, c.reviewStatus, c.ageBucket}
	if c.checks != nil {
		obs = append(obs, c.checks)
	}
	if c.duration != nil {
		obs = append(obs, c.duration, c.timeToApproval, c.timeToMerge)
	}
	return obs
}

// ── helpers ──────────────────────────────────────────────────────────────────

// normaliseState converts GitHub GraphQL PR state strings to semconv values.
// Draft PRs have State "OPEN" with IsDraft=true.
func normaliseState(state string, isDraft bool) string {
	switch state {
	case "OPEN":
		if isDraft {
			return semconv.AttrGitHubPrStateDraft
		}
		return semconv.AttrGitHubPrStateOpen
	case "CLOSED":
		return semconv.AttrGitHubPrStateClosed
	case "MERGED":
		return semconv.AttrGitHubPrStateMerged
	default:
		return state
	}
}

// changeState returns the vcs.change.state of a PR in an open-scan github.pr.state:
// open stays open, draft is wip.
func changeState(prState string) string {
	if prState == semconv.AttrGitHubPrStateDraft {
		return semconv.AttrVCSChangeStateWip
	}
	return semconv.AttrVCSChangeStateOpen
}

// ageBucket returns the github.pr.age_bucket of a PR of the given age: each
// bucket includes its lower bound and excludes its upper bound.
func ageBucket(age time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case age < day:
		return semconv.AttrGitHubPrAgeBucketUnder1d
	case age < 7*day:
		return semconv.AttrGitHubPrAgeBucketD17
	case age < 30*day:
		return semconv.AttrGitHubPrAgeBucketD730
	case age < 90*day:
		return semconv.AttrGitHubPrAgeBucketD3090
	default:
		return semconv.AttrGitHubPrAgeBucketOver90d
	}
}

// checksState returns the github.pr.checks_state of a PR: the state of its
// head commit's status check rollup, none without a rollup. EXPECTED, a
// required check that has not reported, is pending.
func (n *prChecksFields) checksState() string {
	if len(n.Commits.Nodes) == 0 || n.Commits.Nodes[0].Commit.StatusCheckRollup == nil {
		return semconv.AttrGitHubPrChecksStateNone
	}
	switch n.Commits.Nodes[0].Commit.StatusCheckRollup.State {
	case "SUCCESS":
		return semconv.AttrGitHubPrChecksStateSuccess
	case "FAILURE":
		return semconv.AttrGitHubPrChecksStateFailure
	case "PENDING", "EXPECTED":
		return semconv.AttrGitHubPrChecksStatePending
	case "ERROR":
		return semconv.AttrGitHubPrChecksStateError
	default:
		return semconv.AttrGitHubPrChecksStateNone
	}
}

// mergeableState maps a GraphQL MergeableState to a github.pr.mergeable value.
func mergeableState(s string) string {
	switch s {
	case "MERGEABLE":
		return semconv.AttrGitHubPrMergeableMergeable
	case "CONFLICTING":
		return semconv.AttrGitHubPrMergeableConflicting
	default:
		return semconv.AttrGitHubPrMergeableUnknown
	}
}

// reviewDecisionToStatus maps a nullable GraphQL reviewDecision to a semconv value.
func reviewDecisionToStatus(rd *string) string {
	if rd == nil {
		return semconv.AttrGitHubPrReviewStatusNone
	}
	switch *rd {
	case "APPROVED":
		return semconv.AttrGitHubPrReviewStatusApproved
	case "CHANGES_REQUESTED":
		return semconv.AttrGitHubPrReviewStatusChangesRequested
	case "REVIEW_REQUIRED":
		return semconv.AttrGitHubPrReviewStatusPending
	default:
		return semconv.AttrGitHubPrReviewStatusNone
	}
}

// hasApprovedReview returns true if any review node has state "APPROVED".
func hasApprovedReview(reviews []struct{ State string }) bool {
	for _, r := range reviews {
		if r.State == "APPROVED" {
			return true
		}
	}
	return false
}

// authorLogin returns the PR author's REST login. GraphQL returns a GitHub
// App bot's login without the "[bot]" suffix that REST and config use.
func authorLogin(pr *prNode) string {
	if pr.Author == nil {
		return ""
	}
	return restLogin(pr.Author.Typename, pr.Author.Login)
}

// restLogin converts a GraphQL author login to its REST form: GraphQL reports
// a GitHub App bot as "renovate" with __typename Bot, REST as "renovate[bot]".
func restLogin(typename, login string) string {
	if typename == "Bot" && !strings.HasSuffix(login, "[bot]") {
		return login + "[bot]"
	}
	return login
}
