package collector_test

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// itemKey is the key of a per-PR data point of oneRepo on the target tgt:
// the attributes encode sorted by key.
func itemKey(attrs ...attribute.KeyValue) string {
	return itemKeyAt("https://github.com/org/repo", attrs...)
}

func prAttrs(id, title, head string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String(semconv.AttrVCSChangeID, id),
		attribute.String(semconv.AttrVCSChangeTitle, title),
		attribute.String(semconv.AttrVCSRefHeadName, head),
	}
}

func floatSeries(t *testing.T, rm metricdata.ResourceMetrics, name string) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, dp := range findGaugeFloat(t, rm, name) {
		out[dp.Attributes.Encoded(attribute.DefaultEncoder())] = dp.Value
	}
	return out
}

// assertFloatSeries checks the data points of a float gauge: same keys, each
// value within a second of the expected one.
func assertFloatSeries(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]float64) {
	t.Helper()
	got := floatSeries(t, rm, name)
	if len(got) != len(want) {
		t.Errorf("%s = %v, want %v", name, got, want)
		return
	}
	for k, w := range want {
		if g, ok := got[k]; !ok || math.Abs(g-w) > 5 {
			t.Errorf("%s[%s] = %v (present %v), want %v", name, k, g, ok, w)
		}
	}
}

// itemsRun is a PRCollector the test drives one cycle at a time.
type itemsRun struct {
	t      *testing.T
	gql    *collector.FixturePRClient
	coll   *collector.PRCollector
	reader *metric.ManualReader
	mp     *metric.MeterProvider
}

func newItemsRun(t *testing.T, nodes []collector.ExportedPRNode, cfg collector.PRCollectorConfig, filters config.PRFilters) *itemsRun {
	t.Helper()
	gql := collector.NewFixturePRClient(nodes)
	mp, reader := newTestMeterProvider()
	coll, err := collector.NewPRCollector(gql, filters, cfg, mp.Meter("test"), nil)
	if err != nil {
		t.Fatalf("NewPRCollector: %v", err)
	}
	return &itemsRun{t: t, gql: gql, coll: coll, reader: reader, mp: mp}
}

// cycle runs one Collect and returns the exported metrics. since nil is the
// repo's first cycle.
func (r *itemsRun) cycle(since *time.Time, until time.Time) metricdata.ResourceMetrics {
	r.t.Helper()
	last := map[string]time.Time{}
	if since != nil {
		last = sinceAll(oneRepo, *since)
	}
	result, err := r.coll.Collect(context.Background(), "tgt", oneRepo, last, until)
	if err != nil {
		r.t.Fatalf("Collect: %v", err)
	}
	reg, err := r.mp.Meter("test").RegisterCallback(r.coll.ObservableRegistration(result), r.coll.ObservableInstruments()...)
	if err != nil {
		r.t.Fatalf("RegisterCallback: %v", err)
	}
	defer func() { _ = reg.Unregister() }()
	return collectMetrics(r.t, r.reader)
}

func itemNodes(now time.Time) []collector.ExportedPRNode {
	return []collector.ExportedPRNode{
		{Number: 1, State: "OPEN", Title: "Fix it", HeadRefName: "fix-it", CreatedAt: now.Add(-2 * time.Hour), ApprovedAt: ptrTime(now.Add(-90 * time.Minute)), Author: "alice"},
		{Number: 2, State: "OPEN", IsDraft: true, Title: "WIP: more", HeadRefName: "more", CreatedAt: now.Add(-3 * time.Hour)},
		{Number: 3, State: "MERGED", Title: "Old", HeadRefName: "old", CreatedAt: now.Add(-5 * time.Hour), MergedAt: ptrTime(now.Add(-time.Hour)), Author: "bob"},
		{Number: 4, State: "CLOSED", Title: "Dropped", HeadRefName: "dropped", CreatedAt: now.Add(-5 * time.Hour), ClosedAt: ptrTime(now.Add(-time.Hour))},
	}
}

// With the setting on, each open PR has a duration series with its state
// (wip for a draft), and a time_to_approval series when it has an approving
// review; a merged or closed PR has no duration series.
func TestPRItems_OpenSeries(t *testing.T) {
	now := time.Now()
	r := newItemsRun(t, itemNodes(now), collector.PRCollectorConfig{LookbackDays: 30, PRItems: true}, config.PRFilters{})
	since := now.Add(-time.Hour)
	rm := r.cycle(&since, now)

	assertFloatSeries(t, rm, semconv.MetricVCSChangeDuration, map[string]float64{
		itemKey(append(prAttrs("1", "Fix it", "fix-it"), attribute.String(semconv.AttrVCSChangeState, "open"))...): 7200,
		itemKey(append(prAttrs("2", "WIP: more", "more"), attribute.String(semconv.AttrVCSChangeState, "wip"))...): 10800,
	})
	assertFloatSeries(t, rm, semconv.MetricVCSChangeTimeToApproval, map[string]float64{
		itemKey(prAttrs("1", "Fix it", "fix-it")...): 1800,
	})
}

// github.pr.author is on the per-PR series only with collection.pr_author.
func TestPRItems_AuthorOnlyWithPRAuthor(t *testing.T) {
	now := time.Now()
	since := now.Add(-time.Hour)
	for _, prAuthor := range []bool{false, true} {
		t.Run(fmt.Sprintf("pr_author=%v", prAuthor), func(t *testing.T) {
			r := newItemsRun(t, itemNodes(now), collector.PRCollectorConfig{LookbackDays: 30, PRItems: true, PRAuthor: prAuthor}, config.PRFilters{})
			rm := r.cycle(&since, now)
			for _, name := range []string{semconv.MetricVCSChangeDuration, semconv.MetricVCSChangeTimeToApproval, semconv.MetricVCSChangeTimeToMerge} {
				for _, dp := range findGaugeFloat(t, rm, name) {
					id, _ := dp.Attributes.Value(semconv.AttrVCSChangeID)
					author, ok := dp.Attributes.Value(semconv.AttrGitHubPrAuthor)
					want := map[string]string{"1": "alice", "3": "bob"}[id.AsString()]
					if ok != (prAuthor && want != "") || (ok && author.AsString() != want) {
						t.Errorf("%s of PR %s: author = %q (present %v), pr_author = %v", name, id.AsString(), author.AsString(), ok, prAuthor)
					}
				}
			}
		})
	}
}

// With the setting off no per-PR metric exists and the requests are the plain
// ones; with it on there is no further request, only the fields differ.
func TestPRItems_OffExportsNothingAndAddsNoRequest(t *testing.T) {
	now := time.Now()
	since := now.Add(-time.Hour)

	off := newItemsRun(t, itemNodes(now), collector.PRCollectorConfig{LookbackDays: 30}, config.PRFilters{})
	rm := off.cycle(&since, now)
	for _, name := range []string{semconv.MetricVCSChangeDuration, semconv.MetricVCSChangeTimeToApproval, semconv.MetricVCSChangeTimeToMerge} {
		if got := floatSeries(t, rm, name); len(got) != 0 {
			t.Errorf("%s = %v with collection.pr_items off, want none", name, got)
		}
	}
	for _, req := range off.gql.Requests() {
		if req.Items {
			t.Errorf("request %+v reads the item fields with collection.pr_items off", req)
		}
	}

	on := newItemsRun(t, itemNodes(now), collector.PRCollectorConfig{LookbackDays: 30, PRItems: true}, config.PRFilters{})
	on.cycle(&since, now)
	if a, b := len(off.gql.Requests()), len(on.gql.Requests()); a != b {
		t.Errorf("requests with the setting on = %d, off = %d, want equal", b, a)
	}
	for _, req := range on.gql.Requests() {
		if !req.Items {
			t.Errorf("request %+v does not read the item fields with collection.pr_items on", req)
		}
	}
}

// With checks and items on the open scan pages 25 and reads both field sets.
func TestPRItems_WithChecks(t *testing.T) {
	now := time.Now()
	nodes := itemNodes(now)
	nodes[0].Mergeable, nodes[0].ChecksState = "MERGEABLE", "SUCCESS"
	r := newItemsRun(t, nodes, collector.PRCollectorConfig{LookbackDays: 30, PRItems: true, PRChecks: true}, config.PRFilters{})
	since := now.Add(-time.Hour)
	rm := r.cycle(&since, now)

	reqs := r.gql.Requests()
	if len(reqs) != 2 || !reqs[0].Checks || !reqs[0].Items || reqs[0].First != 25 || reqs[1].Checks || !reqs[1].Items || reqs[1].First != 100 {
		t.Errorf("requests = %+v, want the open scan with checks and items at 25 and the event scan with items at 100", reqs)
	}
	if got := floatSeries(t, rm, semconv.MetricVCSChangeDuration); len(got) != 2 {
		t.Errorf("%s = %v, want 2 series", semconv.MetricVCSChangeDuration, got)
	}
	if got := intSeries(t, rm, semconv.MetricGitHubPrChecks); len(got) == 0 {
		t.Errorf("%s has no series with collection.pr_checks on", semconv.MetricGitHubPrChecks)
	}
}

// A PR that closes between two cycles has no series from the next one, and a
// title edit replaces the series.
func TestPRItems_SeriesEndAndTitleEdit(t *testing.T) {
	now := time.Now()
	r := newItemsRun(t, itemNodes(now), collector.PRCollectorConfig{LookbackDays: 30, PRItems: true}, config.PRFilters{})
	since := now.Add(-time.Hour)
	first := r.cycle(&since, now)
	if got := floatSeries(t, first, semconv.MetricVCSChangeDuration); len(got) != 2 {
		t.Fatalf("first cycle: %v, want 2 series", got)
	}

	r.gql.Nodes[0].State = "MERGED"
	r.gql.Nodes[0].MergedAt = ptrTime(now.Add(time.Minute))
	r.gql.Nodes[1].Title = "Ready: more"
	next := now.Add(5 * time.Minute)
	rm := r.cycle(&now, next)

	assertFloatSeries(t, rm, semconv.MetricVCSChangeDuration, map[string]float64{
		itemKey(append(prAttrs("2", "Ready: more", "more"), attribute.String(semconv.AttrVCSChangeState, "wip"))...): 10800,
	})
	if got := floatSeries(t, rm, semconv.MetricVCSChangeTimeToApproval); len(got) != 0 {
		t.Errorf("time_to_approval = %v after the PR merged, want none", got)
	}
}

// vcs.change.time_to_merge: a PR merged in the window has a series for 30
// days after its merge, then none; a restart empties them.
func TestPRItems_TimeToMergeRetention(t *testing.T) {
	t0 := time.Now()
	nodes := []collector.ExportedPRNode{
		{Number: 3, State: "MERGED", Title: "Old", HeadRefName: "old", CreatedAt: t0.Add(-5 * time.Hour), MergedAt: ptrTime(t0.Add(-time.Hour)), Author: "bob"},
	}
	cfg := collector.PRCollectorConfig{LookbackDays: 30, PRItems: true}
	r := newItemsRun(t, nodes, cfg, config.PRFilters{})

	// The repo's first cycle reads no event: nothing to keep yet.
	first := r.cycle(nil, t0.Add(-2*time.Hour))
	if got := floatSeries(t, first, semconv.MetricVCSChangeTimeToMerge); len(got) != 0 {
		t.Fatalf("first cycle: %v, want none", got)
	}

	key := itemKey(prAttrs("3", "Old", "old")...)
	since := t0.Add(-2 * time.Hour)
	for _, step := range []struct {
		at   time.Duration
		want bool
	}{
		{0, true},
		{time.Hour, true},
		{29 * 24 * time.Hour, true},
		{31 * 24 * time.Hour, false},
	} {
		now := t0.Add(step.at)
		rm := r.cycle(&since, now)
		since = now
		got := floatSeries(t, rm, semconv.MetricVCSChangeTimeToMerge)
		if step.want {
			assertFloatSeries(t, rm, semconv.MetricVCSChangeTimeToMerge, map[string]float64{key: 4 * 3600})
		} else if len(got) != 0 {
			t.Errorf("%v after the merge: %v, want none", step.at, got)
		}
	}

	// A restart is a new collector: the retention is gone and nothing refills it.
	restarted := newItemsRun(t, nodes, cfg, config.PRFilters{})
	restarted.cycle(nil, t0)
	rm := restarted.cycle(&t0, t0.Add(5*time.Minute))
	if got := floatSeries(t, rm, semconv.MetricVCSChangeTimeToMerge); len(got) != 0 {
		t.Errorf("after a restart: %v, want none", got)
	}
}

// time_to_merge follows the PR filters, and the series of a repo that leaves
// discovery end.
func TestPRItems_TimeToMergeFiltersAndDiscovery(t *testing.T) {
	now := time.Now()
	nodes := []collector.ExportedPRNode{
		{Number: 3, State: "MERGED", Title: "Fix", HeadRefName: "fix-a", CreatedAt: now.Add(-5 * time.Hour), MergedAt: ptrTime(now.Add(-time.Hour))},
		{Number: 4, State: "MERGED", Title: "Feat", HeadRefName: "feat-b", CreatedAt: now.Add(-5 * time.Hour), MergedAt: ptrTime(now.Add(-time.Hour))},
	}
	r := newItemsRun(t, nodes, collector.PRCollectorConfig{LookbackDays: 30, PRItems: true}, config.PRFilters{HeadBranchPrefix: "fix-"})
	since := now.Add(-2 * time.Hour)
	rm := r.cycle(&since, now)
	assertFloatSeries(t, rm, semconv.MetricVCSChangeTimeToMerge, map[string]float64{
		itemKey(prAttrs("3", "Fix", "fix-a")...): 4 * 3600,
	})

	if _, err := r.coll.Collect(context.Background(), "tgt", nil, nil, now); err != nil {
		t.Fatalf("Collect without repos: %v", err)
	}
	rm = r.cycle(&now, now.Add(time.Minute))
	if got := floatSeries(t, rm, semconv.MetricVCSChangeTimeToMerge); len(got) != 0 {
		t.Errorf("after the repo left discovery: %v, want none", got)
	}
}

// The real GraphQL client sends the item fields only with the setting on and
// decodes them: the open scan reads title and the first approving review, the
// event scan the title.
func TestPRItems_QueryShape(t *testing.T) {
	const (
		approved   = `,title,approved: reviews(states: APPROVED, first: 1){nodes{submittedAt}}`
		itemsOpen  = queryHead + "100" + queryTail + approved + queryEnd
		itemsEvent = queryHead + "100" + queryTail + ",title" + queryEnd
	)
	page := `{"data":{"repository":{"url":"https://github.com/org/repo","pullRequests":{"nodes":[{"number":7,"state":"OPEN","isDraft":true,"createdAt":"2026-12-01T10:00:00Z","headRefName":"feat","labels":{"nodes":[]},"reviews":{"nodes":[]},
		"title":"Add it","approved":{"nodes":[{"submittedAt":"2026-12-01T12:30:00Z"}]}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	queries, rm := queriesSent(t, collector.PRCollectorConfig{LookbackDays: 30, PRItems: true}, page)

	if len(queries) != 2 || queries[0] != itemsOpen || queries[1] != itemsEvent {
		t.Errorf("queries = %q, want %q then %q", queries, itemsOpen, itemsEvent)
	}
	assertFloatSeries(t, rm, semconv.MetricVCSChangeTimeToApproval, map[string]float64{
		itemKeyAt("https://github.com/org/repo", prAttrs("7", "Add it", "feat")...): 9000,
	})
	if got := floatSeries(t, rm, semconv.MetricVCSChangeDuration); len(got) != 1 {
		t.Errorf("%s = %v, want 1 series", semconv.MetricVCSChangeDuration, got)
	}
}

// itemKeyAt is itemKey on another repository URL.
func itemKeyAt(url string, attrs ...attribute.KeyValue) string {
	all := append([]attribute.KeyValue{
		attribute.String(semconv.AttrExporterTarget, "tgt"),
		attribute.String(semconv.AttrVCSOwnerName, "org"),
		attribute.String(semconv.AttrVCSRepositoryName, "repo"),
		attribute.String(semconv.AttrVCSRepositoryURLFull, url),
	}, attrs...)
	set := attribute.NewSet(all...)
	return set.Encoded(attribute.DefaultEncoder())
}

// With checks and items the open scan sends one query with both field sets.
func TestPRItems_QueryShapeChecksAndItems(t *testing.T) {
	page := `{"data":{"repository":{"pullRequests":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	queries, _ := queriesSent(t, collector.PRCollectorConfig{LookbackDays: 30, PRItems: true, PRChecks: true}, page)
	want := queryHead + "25" + queryTail +
		`,mergeable,commits(last: 1){nodes{commit{statusCheckRollup{state}}}},title,approved: reviews(states: APPROVED, first: 1){nodes{submittedAt}}` + queryEnd
	if len(queries) != 2 || queries[0] != want {
		t.Errorf("open scan query = %q, want %q", queries, want)
	}
}
