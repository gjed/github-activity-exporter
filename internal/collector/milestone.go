package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gjed/github-activity-exporter/internal/discovery"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// milestoneOpenPageSize and milestoneClosedPageSize are the page sizes of
// milestoneOpenRepo.Milestones and milestoneClosedRepo.Milestones, which a
// struct tag cannot take from a constant; the fixture client serves pages of
// these sizes. Both are small because GitHub computes the five counts of
// every milestone on a page, which took about 1 s per 1,000 items in the
// milestones measured, and fails a request that runs past about 10 s: a page
// of 50 open milestones of grafana/grafana timed out where 25 took 2.3 s. The
// closed page is smaller still because the milestones past the window are
// read in vain.
const (
	milestoneOpenPageSize   = 25
	milestoneClosedPageSize = 5
)

// milestoneWindow is how long after it closes a milestone keeps its series.
const milestoneWindow = 30 * 24 * time.Hour

// milestoneCount is a connection read for its totalCount only.
type milestoneCount struct{ TotalCount int64 }

// milestoneNode is one milestone with the number of its items in each state.
// ClosedAt is null for an open milestone.
type milestoneNode struct {
	Number       int64
	Title        string
	DueOn        *time.Time
	ClosedAt     *time.Time
	UpdatedAt    time.Time
	OpenIssues   milestoneCount `graphql:"openIssues: issues(states: OPEN)"`
	ClosedIssues milestoneCount `graphql:"closedIssues: issues(states: CLOSED)"`
	OpenPRs      milestoneCount `graphql:"openPRs: pullRequests(states: OPEN)"`
	MergedPRs    milestoneCount `graphql:"mergedPRs: pullRequests(states: MERGED)"`
	ClosedPRs    milestoneCount `graphql:"closedPRs: pullRequests(states: CLOSED)"`
}

// milestonePage is one page of a repo's milestones.
type milestonePage struct {
	Nodes    []milestoneNode
	PageInfo pageInfo
}

// milestoneOpenRepo is one page of a repo's open milestones, and the update
// time of its most recently updated closed milestone, which says whether the
// repo needs the closed read: it has no counts, so it costs next to nothing.
// $cursor is nullable: nil means the first page.
type milestoneOpenRepo struct {
	Milestones   *milestonePage `graphql:"milestones(states: OPEN, first: 25, after: $cursor)"`
	LatestClosed *struct {
		Nodes []struct{ UpdatedAt time.Time }
	} `graphql:"latestClosed: milestones(states: CLOSED, first: 1, orderBy: {field: UPDATED_AT, direction: DESC})"`
}

// milestoneClosedRepo is one page of a repo's closed milestones, the most
// recently updated first.
type milestoneClosedRepo struct {
	Milestones *milestonePage `graphql:"milestones(states: CLOSED, first: 5, orderBy: {field: UPDATED_AT, direction: DESC}, after: $cursor)"`
}

// milestoneOpenBatch and milestoneClosedBatch read milestoneOpenRepo and
// milestoneClosedRepo for each repo of a batch, with the $cursor variable. A
// repo continues past its first page with a batch of one.
var (
	milestoneOpenBatch = repoBatchQuery{
		name:      "MilestoneOpenBatch",
		selection: selectionOf(reflect.TypeFor[milestoneOpenRepo]()),
		varDecls:  "$cursor: String",
	}
	milestoneClosedBatch = repoBatchQuery{
		name:      "MilestoneClosedBatch",
		selection: selectionOf(reflect.TypeFor[milestoneClosedRepo]()),
		varDecls:  "$cursor: String",
	}
)

// milestoneInfo is one milestone, as exported.
type milestoneInfo struct {
	number int64
	title  string
	// due is nil when the milestone has no due date.
	due *time.Time

	openIssues, closedIssues      int64
	openPRs, closedPRs, mergedPRs int64
}

func (n *milestoneNode) info() milestoneInfo {
	return milestoneInfo{
		number:       n.Number,
		title:        n.Title,
		due:          n.DueOn,
		openIssues:   n.OpenIssues.TotalCount,
		closedIssues: n.ClosedIssues.TotalCount,
		openPRs:      n.OpenPRs.TotalCount,
		closedPRs:    n.ClosedPRs.TotalCount,
		mergedPRs:    n.MergedPRs.TotalCount,
	}
}

// MilestoneCollectResult holds the milestones of one repo after a Collect call.
type MilestoneCollectResult struct {
	target     string
	org        string
	repo       string
	milestones []milestoneInfo
}

// MilestoneCollection holds results from one collection cycle.
type MilestoneCollection struct {
	results []MilestoneCollectResult

	// failed lists the FullName of repos whose collection failed this cycle.
	failed []string
	// errType is the error.type of the first failure, in repo order.
	errType string
}

// FailedRepos returns the FullName of every repo whose collection failed.
func (c *MilestoneCollection) FailedRepos() []string { return c.failed }

// MilestoneCollector reads the open milestones of repos, and those closed in
// the last 30 days, via GraphQL and records them as the github.milestone.*
// gauges. It keeps no state between cycles: a milestone that is no longer
// open or recently closed has no series from the next cycle.
type MilestoneCollector struct {
	gql       RawGraphQLClient
	logger    *slog.Logger
	batchSize int
	limiter   *Limiter
	tracer    trace.Tracer

	items metric.Int64ObservableGauge
	due   metric.Int64ObservableGauge
}

// NewMilestoneCollector creates a MilestoneCollector that records metrics on
// the given meter.
func NewMilestoneCollector(
	gql RawGraphQLClient,
	meter metric.Meter,
	logger *slog.Logger,
	opts ...Option,
) (*MilestoneCollector, error) {
	if logger == nil {
		logger = slog.Default()
	}
	o := applyOptions(opts)

	c := &MilestoneCollector{
		gql:       gql,
		logger:    logger,
		batchSize: o.batchSize,
		limiter:   o.limiter,
		tracer:    o.tracer,
	}

	var err error
	c.items, err = meter.Int64ObservableGauge(semconv.MetricGitHubMilestoneItems,
		metric.WithDescription("Number of issues and pull requests of a milestone, by kind and state."),
		metric.WithUnit("{item}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubMilestoneItems, err)
	}
	c.due, err = meter.Int64ObservableGauge(semconv.MetricGitHubMilestoneDue,
		metric.WithDescription("Due date of the milestone, in seconds since the Unix epoch."),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", semconv.MetricGitHubMilestoneDue, err)
	}
	return c, nil
}

// Collect reads the milestones of every repo, graphql_batch_size repos per
// request.
func (c *MilestoneCollector) Collect(ctx context.Context, target string, repos []discovery.Repo) (*MilestoneCollection, error) {
	coll := &MilestoneCollection{}

	bs, reads, errs, ctxs := eachBatch(ctx, c.limiter, c.tracer, repos, c.batchSize, c.readBatch)
	for b, batch := range bs {
		for i, repo := range batch {
			if err := errs[b][i]; err != nil {
				c.logger.ErrorContext(ctxs[b], "milestone collection failed for repo",
					semconv.AttrExporterTarget, target,
					semconv.AttrVCSOwnerName, repo.Owner,
					semconv.AttrVCSRepositoryName, repo.Name,
					"err", err)
				coll.failed = append(coll.failed, repo.FullName)
				if coll.errType == "" {
					coll.errType = ghclient.ErrorType(err)
				}
				continue
			}
			coll.results = append(coll.results, MilestoneCollectResult{
				target:     target,
				org:        repo.Owner,
				repo:       repo.Name,
				milestones: reads[b][i],
			})
		}
	}
	return coll, nil
}

// readBatch reads the milestones of repos: the open ones with one batched
// query, then the recently closed ones of the repos that have some with a
// second. A repo GitHub answered with an error fails; one without a usable
// batched result, or with more pages, continues with queries of its own. A
// repo whose open or closed read fails exports nothing, so a milestone is
// never missing because half of its repo failed. It reads only fields set at
// construction, so batches can run concurrently.
func (c *MilestoneCollector) readBatch(ctx context.Context, repos []discovery.Repo) ([][]milestoneInfo, []error) {
	reads := make([][]milestoneInfo, len(repos))
	errs := make([]error, len(repos))
	cutoff := time.Now().Add(-milestoneWindow)

	q := milestoneOpenBatch
	q.vars = map[string]any{"cursor": nil}
	out := runRepoBatch(ctx, c.gql, q, repos)

	var closed []int
	for i, repo := range repos {
		var first milestoneOpenRepo
		switch {
		case out.failed[i] != nil:
			errs[i] = out.failed[i]
		case out.retry[i]:
			errs[i] = c.fetch(ctx, milestoneOpenBatch, repo, "", &first)
		default:
			errs[i] = decodeMilestones(out.data[i], &first)
		}
		if errs[i] == nil {
			reads[i], errs[i] = c.readOpen(ctx, repo, &first)
		}
		if errs[i] != nil {
			errs[i] = fmt.Errorf("graphql milestone query for %s: %w", repo.FullName, errs[i])
			continue
		}
		if l := first.LatestClosed; l != nil && len(l.Nodes) > 0 && !l.Nodes[0].UpdatedAt.Before(cutoff) {
			closed = append(closed, i)
		}
	}
	c.readClosed(ctx, repos, closed, cutoff, reads, errs)
	return reads, errs
}

// readClosed reads the milestones closed since cutoff of repos[i] for each i
// of idx, with one batched query, and appends them to reads[i]. A repo that
// fails gets errs[i] and no milestones.
func (c *MilestoneCollector) readClosed(ctx context.Context, repos []discovery.Repo, idx []int, cutoff time.Time, reads [][]milestoneInfo, errs []error) {
	if len(idx) == 0 {
		return
	}
	sub := make([]discovery.Repo, len(idx))
	for k, i := range idx {
		sub[k] = repos[i]
	}
	q := milestoneClosedBatch
	q.vars = map[string]any{"cursor": nil}
	out := runRepoBatch(ctx, c.gql, q, sub)

	for k, i := range idx {
		var first milestoneClosedRepo
		var err error
		switch {
		case out.failed[k] != nil:
			err = out.failed[k]
		case out.retry[k]:
			err = c.fetch(ctx, milestoneClosedBatch, sub[k], "", &first)
		default:
			err = decodeMilestones(out.data[k], &first)
		}
		var recent []milestoneInfo
		if err == nil {
			recent, err = c.readRecent(ctx, sub[k], &first, cutoff)
		}
		if err != nil {
			reads[i], errs[i] = nil, fmt.Errorf("graphql closed milestone query for %s: %w", sub[k].FullName, err)
			continue
		}
		reads[i] = append(reads[i], recent...)
	}
}

// readOpen returns every open milestone of a repo: those of its first page r
// and of the pages after it.
func (c *MilestoneCollector) readOpen(ctx context.Context, repo discovery.Repo, r *milestoneOpenRepo) ([]milestoneInfo, error) {
	var ms []milestoneInfo
	err := readPages(r.Milestones, func(cursor string) (*milestonePage, error) {
		var next milestoneOpenRepo
		if err := c.fetch(ctx, milestoneOpenBatch, repo, cursor, &next); err != nil {
			return nil, err
		}
		return next.Milestones, nil
	}, func(n *milestoneNode) bool {
		ms = append(ms, n.info())
		return true
	})
	return ms, err
}

// readRecent returns the milestones of a repo closed since cutoff: those of
// its first page r and of the pages after it. The pages are the most
// recently updated first, and a milestone is never closed after it was last
// updated, so reading stops at the first one updated before cutoff.
func (c *MilestoneCollector) readRecent(ctx context.Context, repo discovery.Repo, r *milestoneClosedRepo, cutoff time.Time) ([]milestoneInfo, error) {
	var ms []milestoneInfo
	err := readPages(r.Milestones, func(cursor string) (*milestonePage, error) {
		var next milestoneClosedRepo
		if err := c.fetch(ctx, milestoneClosedBatch, repo, cursor, &next); err != nil {
			return nil, err
		}
		return next.Milestones, nil
	}, func(n *milestoneNode) bool {
		if n.UpdatedAt.Before(cutoff) {
			return false
		}
		closedAt := n.UpdatedAt
		if n.ClosedAt != nil {
			closedAt = *n.ClosedAt
		}
		if !closedAt.Before(cutoff) {
			ms = append(ms, n.info())
		}
		return true
	})
	return ms, err
}

// readPages passes the milestones of first, then of the pages next returns
// for each end cursor, to keep, until keep returns false or the last page.
func readPages(first *milestonePage, next func(cursor string) (*milestonePage, error), keep func(*milestoneNode) bool) error {
	var last string
	for page := first; ; {
		if page == nil {
			return errors.New("page without milestones")
		}
		for i := range page.Nodes {
			if !keep(&page.Nodes[i]) {
				return nil
			}
		}
		if !page.PageInfo.HasNextPage {
			return nil
		}
		cursor := string(page.PageInfo.EndCursor)
		if cursor == "" || cursor == last {
			return errors.New("no next cursor")
		}
		last = cursor
		var err error
		if page, err = next(cursor); err != nil {
			return err
		}
	}
}

// fetch reads one page of a repo with a query of its own into dst, the first
// page when cursor is empty.
func (c *MilestoneCollector) fetch(ctx context.Context, q repoBatchQuery, repo discovery.Repo, cursor string, dst any) error {
	q.vars = map[string]any{"cursor": nil}
	if cursor != "" {
		q.vars["cursor"] = cursor
	}
	out := runRepoBatch(ctx, c.gql, q, []discovery.Repo{repo})
	switch {
	case out.failed[0] != nil:
		return out.failed[0]
	case out.reqErr != nil:
		return out.reqErr
	case out.retry[0]:
		return ghclient.GraphQLError{Type: errResourceLimits, Message: "no usable result for the repo"}
	}
	return decodeMilestones(out.data[0], dst)
}

func decodeMilestones(raw json.RawMessage, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("decoding milestone query: %w", err)
	}
	return nil
}

// ObservableRegistration returns a metric.Callback for the milestone gauges.
func (c *MilestoneCollector) ObservableRegistration(coll *MilestoneCollection) metric.Callback {
	return func(_ context.Context, obs metric.Observer) error {
		if coll == nil {
			return nil
		}
		for _, r := range coll.results {
			for _, m := range r.milestones {
				base := []attribute.KeyValue{
					attribute.String(semconv.AttrExporterTarget, r.target),
					attribute.String(semconv.AttrVCSOwnerName, r.org),
					attribute.String(semconv.AttrVCSRepositoryName, r.repo),
					attribute.Int64(semconv.AttrGitHubMilestoneNumber, m.number),
					attribute.String(semconv.AttrGitHubMilestoneTitle, m.title),
				}
				for _, it := range []struct {
					kind, state string
					n           int64
				}{
					{semconv.AttrGitHubMilestoneItemKindIssue, semconv.AttrGitHubMilestoneItemStateOpen, m.openIssues},
					{semconv.AttrGitHubMilestoneItemKindIssue, semconv.AttrGitHubMilestoneItemStateClosed, m.closedIssues},
					{semconv.AttrGitHubMilestoneItemKindPullRequest, semconv.AttrGitHubMilestoneItemStateOpen, m.openPRs},
					{semconv.AttrGitHubMilestoneItemKindPullRequest, semconv.AttrGitHubMilestoneItemStateClosed, m.closedPRs},
					{semconv.AttrGitHubMilestoneItemKindPullRequest, semconv.AttrGitHubMilestoneItemStateMerged, m.mergedPRs},
				} {
					attrs := append(slices.Clone(base),
						attribute.String(semconv.AttrGitHubMilestoneItemKind, it.kind),
						attribute.String(semconv.AttrGitHubMilestoneItemState, it.state))
					obs.ObserveInt64(c.items, it.n, metric.WithAttributes(attrs...))
				}
				if m.due != nil {
					obs.ObserveInt64(c.due, m.due.Unix(), metric.WithAttributes(base...))
				}
			}
		}
		return nil
	}
}

// ObservableInstruments returns the observable instruments for batch RegisterCallback.
func (c *MilestoneCollector) ObservableInstruments() []metric.Observable {
	return []metric.Observable{c.items, c.due}
}
