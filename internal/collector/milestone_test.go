package collector_test

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// daysAgo is the time n days before now.
func daysAgo(n int) time.Time { return time.Now().Add(-time.Duration(n) * 24 * time.Hour) }

// milestoneDueKey is the key of a github.milestone.due point.
func milestoneDueKey(repo string, number int, title string) string {
	return fmt.Sprintf("exporter.target=tgt,github.milestone.number=%d,github.milestone.title=%s,vcs.owner.name=org,vcs.repository.name=%s",
		number, title, repo)
}

// milestoneItems is the five github.milestone.items points of a milestone,
// by key: open and closed issues, then open, closed and merged pull requests.
func milestoneItems(repo string, number int, title string, openIssues, closedIssues, openPRs, closedPRs, mergedPRs int64) map[string]int64 {
	key := func(kind, state string) string { return milestoneItemKey(repo, number, title, kind, state) }
	return map[string]int64{
		key("issue", "open"):          openIssues,
		key("issue", "closed"):        closedIssues,
		key("pull_request", "open"):   openPRs,
		key("pull_request", "closed"): closedPRs,
		key("pull_request", "merged"): mergedPRs,
	}
}

func joinSeries(parts ...map[string]int64) map[string]int64 {
	out := map[string]int64{}
	for _, p := range parts {
		maps.Copy(out, p)
	}
	return out
}

type milestoneRun struct {
	coll        *collector.MilestoneCollection
	items, dues map[string]int64
}

// collectMilestones runs one Collect of a MilestoneCollector over repos with
// the observable callback registered, and returns the series of both gauges.
func collectMilestones(t *testing.T, client *collector.FixtureMilestoneClient, repos []discovery.Repo, opts ...collector.Option) milestoneRun {
	t.Helper()
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	coll, err := collector.NewMilestoneCollector(client, meter, nil, opts...)
	if err != nil {
		t.Fatalf("NewMilestoneCollector: %v", err)
	}
	result, err := coll.Collect(context.Background(), "tgt", repos)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, err := meter.RegisterCallback(coll.ObservableRegistration(result), coll.ObservableInstruments()...); err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}
	rm := collectMetrics(t, reader)
	return milestoneRun{
		coll:  result,
		items: intSeries(t, rm, semconv.MetricGitHubMilestoneItems),
		dues:  intSeries(t, rm, semconv.MetricGitHubMilestoneDue),
	}
}

func assertMilestoneSeries(t *testing.T, name string, got, want map[string]int64) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

// milestoneRequests lists the requests as "open[a b]" or "closed[a]@c5", in order.
func milestoneRequests(client *collector.FixtureMilestoneClient) []string {
	var out []string
	for _, r := range client.Requests() {
		s := fmt.Sprintf("open%v", r.Repos)
		if r.Closed {
			s = fmt.Sprintf("closed%v", r.Repos)
		}
		if r.Cursor != "" {
			s += "@" + r.Cursor
		}
		out = append(out, s)
	}
	return out
}

// Each open milestone exports its five counts, 0 included, and its due date
// as Unix seconds when it has one; a milestone without a due date has no due
// point.
func TestMilestoneCollector_Values(t *testing.T) {
	due := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	client := &collector.FixtureMilestoneClient{Repos: map[string]collector.FixtureMilestoneRepo{
		"a": {Milestones: []collector.FixtureMilestone{
			{Number: 3, Title: "v2.0", DueOn: due, OpenIssues: 4, ClosedIssues: 10, OpenPRs: 2, ClosedPRs: 1, MergedPRs: 7},
			{Number: 4, Title: "backlog"},
		}},
		"b": {},
	}}
	run := collectMilestones(t, client, alertRepos("a", "b"))

	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems, run.items, joinSeries(
		milestoneItems("a", 3, "v2.0", 4, 10, 2, 1, 7),
		milestoneItems("a", 4, "backlog", 0, 0, 0, 0, 0),
	))
	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneDue, run.dues, map[string]int64{
		milestoneDueKey("a", 3, "v2.0"): 1798675200,
	})
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}
	if got := fmt.Sprint(milestoneRequests(client)); got != "[open[a b]]" {
		t.Errorf("requests = %s, want one open read of both repos and no closed read", got)
	}
}

// A milestone closed within 30 days is exported with its final counts, one
// closed longer ago is not, and a milestone closed within the window but
// updated since is still dropped by its close date.
func TestMilestoneCollector_ClosedWindow(t *testing.T) {
	client := &collector.FixtureMilestoneClient{Repos: map[string]collector.FixtureMilestoneRepo{
		"a": {Milestones: []collector.FixtureMilestone{
			{Number: 1, Title: "open", OpenIssues: 1},
			{Number: 2, Title: "recent", ClosedAt: daysAgo(5), DueOn: daysAgo(10), ClosedIssues: 6, MergedPRs: 3},
			{Number: 3, Title: "old", ClosedAt: daysAgo(40), ClosedIssues: 9},
			{Number: 4, Title: "edited", ClosedAt: daysAgo(60), UpdatedAt: daysAgo(3), ClosedIssues: 2},
		}},
	}}
	run := collectMilestones(t, client, alertRepos("a"))

	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems, run.items, joinSeries(
		milestoneItems("a", 1, "open", 1, 0, 0, 0, 0),
		milestoneItems("a", 2, "recent", 0, 6, 0, 0, 3),
	))
	if want := fmt.Sprint(map[string]int64{milestoneDueKey("a", 2, "recent"): daysAgo(10).Unix()}); fmt.Sprint(run.dues) != want {
		t.Errorf("due = %v, want %v", run.dues, want)
	}
}

// Closed milestones are read the most recently updated first, and paging
// stops at the first one updated before the window: nothing older follows.
func TestMilestoneCollector_ClosedStopsAtOldUpdate(t *testing.T) {
	var ms []collector.FixtureMilestone
	for i, d := range []int{2, 10, 45, 60, 70} {
		ms = append(ms, collector.FixtureMilestone{Number: int64(i + 1), Title: fmt.Sprintf("m%d", i+1), ClosedAt: daysAgo(d), ClosedIssues: 1})
	}
	client := &collector.FixtureMilestoneClient{
		Repos:          map[string]collector.FixtureMilestoneRepo{"a": {Milestones: ms}},
		ClosedPageSize: 2,
	}
	run := collectMilestones(t, client, alertRepos("a"))

	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems, run.items, joinSeries(
		milestoneItems("a", 1, "m1", 0, 1, 0, 0, 0),
		milestoneItems("a", 2, "m2", 0, 1, 0, 0, 0),
	))
	if got := fmt.Sprint(milestoneRequests(client)); got != "[open[a] closed[a] closed[a]@c2]" {
		t.Errorf("requests = %s, want the open read and two closed pages, none after the 45-day-old milestone", got)
	}
}

// A repo whose most recently updated closed milestone is older than the
// window is not read for closed milestones.
func TestMilestoneCollector_NoClosedReadWithoutRecentClose(t *testing.T) {
	client := &collector.FixtureMilestoneClient{Repos: map[string]collector.FixtureMilestoneRepo{
		"quiet": {Milestones: []collector.FixtureMilestone{{Number: 1, Title: "old", ClosedAt: daysAgo(90), ClosedIssues: 4}}},
		"busy":  {Milestones: []collector.FixtureMilestone{{Number: 1, Title: "new", ClosedAt: daysAgo(1), ClosedIssues: 4}}},
	}}
	run := collectMilestones(t, client, alertRepos("quiet", "busy"))

	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems, run.items, milestoneItems("busy", 1, "new", 0, 4, 0, 0, 0))
	if got := fmt.Sprint(milestoneRequests(client)); got != "[open[quiet busy] closed[busy]]" {
		t.Errorf("requests = %s, want the closed read of busy only", got)
	}
}

// A repo with more open milestones than a page holds continues past the first
// page with queries of its own, one repo each.
func TestMilestoneCollector_MoreOpenThanAPage(t *testing.T) {
	var ms []collector.FixtureMilestone
	for i := 1; i <= 130; i++ {
		ms = append(ms, collector.FixtureMilestone{Number: int64(i), Title: fmt.Sprintf("m%03d", i), OpenIssues: int64(i)})
	}
	client := &collector.FixtureMilestoneClient{Repos: map[string]collector.FixtureMilestoneRepo{
		"big":   {Milestones: ms},
		"small": {Milestones: []collector.FixtureMilestone{{Number: 1, Title: "s"}}},
	}}
	run := collectMilestones(t, client, alertRepos("big", "small"))

	if got, want := len(run.items), (130+1)*5; got != want {
		t.Errorf("items series = %d, want %d", got, want)
	}
	if got := run.items[milestoneItemKey("big", 130, "m130", "issue", "open")]; got != 130 {
		t.Errorf("milestone 130 open issues = %d, want 130 (read on the last page)", got)
	}
	if got := fmt.Sprint(milestoneRequests(client)); got != "[open[big small] open[big]@c25 open[big]@c50 open[big]@c75 open[big]@c100 open[big]@c125]" {
		t.Errorf("requests = %s, want the batch, then big alone for each page after the first", got)
	}
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}
}

func milestoneItemKey(repo string, number int, title, kind, state string) string {
	return fmt.Sprintf("exporter.target=tgt,github.milestone.item.kind=%s,github.milestone.item.state=%s,github.milestone.number=%d,github.milestone.title=%s,vcs.owner.name=org,vcs.repository.name=%s",
		kind, state, number, title, repo)
}

// The two queries read the fields of the issue and no repo name reaches the
// text; the closed read orders by update time.
func TestMilestoneCollector_QueryText(t *testing.T) {
	client := &collector.FixtureMilestoneClient{Repos: map[string]collector.FixtureMilestoneRepo{
		"a": {Milestones: []collector.FixtureMilestone{{Number: 1, Title: "x", ClosedAt: daysAgo(1)}}},
	}}
	collectMilestones(t, client, alertRepos("a"))
	reqs := client.Requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want an open and a closed read", len(reqs))
	}
	counts := "openIssues: issues(states: OPEN){totalCount},closedIssues: issues(states: CLOSED){totalCount}," +
		"openPRs: pullRequests(states: OPEN){totalCount},mergedPRs: pullRequests(states: MERGED){totalCount},closedPRs: pullRequests(states: CLOSED){totalCount}"
	for i, wants := range [][]string{{
		"query MilestoneOpenBatch($cursor: String, ",
		"r0: repository(owner: $o0, name: $n0)",
		"milestones(states: OPEN, first: 25, after: $cursor){nodes{number,title,dueOn,closedAt,updatedAt," + counts + "},pageInfo{hasNextPage,endCursor}}",
		"latestClosed: milestones(states: CLOSED, first: 1, orderBy: {field: UPDATED_AT, direction: DESC}){nodes{updatedAt}}",
	}, {
		"query MilestoneClosedBatch($cursor: String, ",
		"milestones(states: CLOSED, first: 5, orderBy: {field: UPDATED_AT, direction: DESC}, after: $cursor){nodes{number,title,dueOn,closedAt,updatedAt," + counts + "},pageInfo{hasNextPage,endCursor}}",
	}} {
		for _, want := range wants {
			if !strings.Contains(reqs[i].Query, want) {
				t.Errorf("query %d lacks %q:\n%s", i, want, reqs[i].Query)
			}
		}
		if strings.Contains(reqs[i].Query, "owner: \"") {
			t.Errorf("query %d holds a repo name: %s", i, reqs[i].Query)
		}
	}
}

// Any error fails that repo only, as the other collectors do.
func TestMilestoneCollector_OtherErrorFailsRepoOnly(t *testing.T) {
	ok := collector.FixtureMilestoneRepo{Milestones: []collector.FixtureMilestone{{Number: 1, Title: "m", OpenIssues: 1}}}
	client := &collector.FixtureMilestoneClient{
		Repos:       map[string]collector.FixtureMilestoneRepo{"a": ok, "broken": ok, "b": ok},
		AliasErrors: map[string]string{"broken": "INTERNAL"},
	}
	run := collectMilestones(t, client, alertRepos("a", "broken", "b"))

	if got := run.coll.FailedRepos(); len(got) != 1 || got[0] != "org/broken" {
		t.Errorf("FailedRepos = %v, want [org/broken]", got)
	}
	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems, run.items, joinSeries(
		milestoneItems("a", 1, "m", 1, 0, 0, 0, 0),
		milestoneItems("b", 1, "m", 1, 0, 0, 0, 0),
	))
}

// A repo whose closed read fails exports nothing, not its open milestones
// alone, and does not fail the others.
func TestMilestoneCollector_ClosedReadFailureFailsWholeRepo(t *testing.T) {
	repo := func() collector.FixtureMilestoneRepo {
		return collector.FixtureMilestoneRepo{Milestones: []collector.FixtureMilestone{
			{Number: 1, Title: "open", OpenIssues: 1},
			{Number: 2, Title: "done", ClosedAt: daysAgo(2), ClosedIssues: 3},
		}}
	}
	client := &collector.FixtureMilestoneClient{
		Repos:             map[string]collector.FixtureMilestoneRepo{"a": repo(), "broken": repo()},
		ClosedAliasErrors: map[string]string{"broken": "INTERNAL"},
	}
	run := collectMilestones(t, client, alertRepos("a", "broken"))

	if got := run.coll.FailedRepos(); len(got) != 1 || got[0] != "org/broken" {
		t.Errorf("FailedRepos = %v, want [org/broken]", got)
	}
	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems, run.items, joinSeries(
		milestoneItems("a", 1, "open", 1, 0, 0, 0, 0),
		milestoneItems("a", 2, "done", 0, 3, 0, 0, 0),
	))
}

// A repo that exceeds the query's resource limits in a batch is read again
// with a query of its own, for the open and the closed read alike.
func TestMilestoneCollector_ResourceLimitFallback(t *testing.T) {
	repo := collector.FixtureMilestoneRepo{Milestones: []collector.FixtureMilestone{
		{Number: 1, Title: "open", OpenIssues: 1},
		{Number: 2, Title: "done", ClosedAt: daysAgo(2), ClosedIssues: 3},
	}}
	client := &collector.FixtureMilestoneClient{
		Repos:               map[string]collector.FixtureMilestoneRepo{"a": repo, "heavy": repo},
		BatchResourceLimits: map[string]bool{"heavy": true},
	}
	run := collectMilestones(t, client, alertRepos("a", "heavy"))

	want := "[open[a heavy] open[heavy] closed[a heavy] closed[heavy]]"
	if got := fmt.Sprint(milestoneRequests(client)); got != want {
		t.Errorf("requests = %s, want %s", got, want)
	}
	if len(run.items) != 20 || len(run.coll.FailedRepos()) != 0 {
		t.Errorf("items series = %d, FailedRepos = %v, want 20 and none", len(run.items), run.coll.FailedRepos())
	}
}

// A request that fails as a whole retries each repo with a query of its own;
// when those fail too, every repo is failed and exports nothing.
func TestMilestoneCollector_RequestError(t *testing.T) {
	client := &collector.FixtureMilestoneClient{
		Repos: map[string]collector.FixtureMilestoneRepo{"a": {}, "b": {}},
		Err:   ghclient.GraphQLError{Type: "502", Message: "bad gateway"},
	}
	run := collectMilestones(t, client, alertRepos("a", "b"))
	if got := run.coll.FailedRepos(); len(got) != 2 {
		t.Errorf("FailedRepos = %v, want both", got)
	}
	if got := len(client.Requests()); got != 3 {
		t.Errorf("requests = %d, want the batch and one per repo", got)
	}
	if len(run.items) != 0 || len(run.dues) != 0 {
		t.Errorf("series = %v %v, want none", run.items, run.dues)
	}
}

// With a limiter of 2, no more than 2 batches run at once and every repo is
// read, in batches of graphql_batch_size.
func TestMilestoneCollector_UsesTheLimiterAndBatchSize(t *testing.T) {
	repos := map[string]collector.FixtureMilestoneRepo{}
	var names []string
	for i := range 12 {
		n := fmt.Sprintf("r%02d", i)
		repos[n] = collector.FixtureMilestoneRepo{}
		names = append(names, n)
	}
	track := &inFlight{}
	client := &trackedMilestoneClient{FixtureMilestoneClient: &collector.FixtureMilestoneClient{Repos: repos}, track: track}
	mp, _ := newTestMeterProvider()
	coll, err := collector.NewMilestoneCollector(client, mp.Meter("test"), nil,
		collector.WithGraphQLBatchSize(2), collector.WithLimiter(collector.NewLimiter(2)))
	if err != nil {
		t.Fatal(err)
	}
	result, err := coll.Collect(context.Background(), "tgt", alertRepos(names...))
	if err != nil {
		t.Fatal(err)
	}
	if peak := track.peak.Load(); peak != 2 {
		t.Errorf("peak in-flight batches = %d, want 2", peak)
	}
	if got := client.batches.Load(); got != 6 {
		t.Errorf("batches = %d, want 6 of 2 repos", got)
	}
	if len(result.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", result.FailedRepos())
	}
}

type trackedMilestoneClient struct {
	*collector.FixtureMilestoneClient
	track   *inFlight
	batches atomic.Int64
}

func (c *trackedMilestoneClient) QueryRaw(ctx context.Context, query string, vars map[string]any) (*ghclient.RawResponse, error) {
	c.track.enter()
	defer c.track.leave()
	c.batches.Add(1)
	return c.FixtureMilestoneClient.QueryRaw(ctx, query, vars)
}
