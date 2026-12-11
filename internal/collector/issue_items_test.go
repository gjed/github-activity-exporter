package collector_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// issueItemKey is the key of a github.issue.open.duration data point of
// issueRepo on the target tgt.
func issueItemKey(number int, title string) string {
	set := attribute.NewSet(
		attribute.String(semconv.AttrExporterTarget, "tgt"),
		attribute.String(semconv.AttrVCSOwnerName, "org"),
		attribute.String(semconv.AttrVCSRepositoryName, "repo"),
		attribute.String(semconv.AttrVCSRepositoryURLFull, "https://github.com/org/repo"),
		attribute.Int(semconv.AttrGitHubIssueNumber, number),
		attribute.String(semconv.AttrGitHubIssueTitle, title),
	)
	return set.Encoded(attribute.DefaultEncoder())
}

// collectIssueItems runs the issue collector once over repos and returns the
// metrics and the failed repos.
func collectIssueItems(t *testing.T, gql collector.BatchGraphQLClient, filters config.IssueFilters, repos []discovery.Repo, opts ...collector.Option) (metricdata.ResourceMetrics, []string) {
	t.Helper()
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	coll, err := collector.NewIssueCollector(gql, filters, meter, nil, opts...)
	if err != nil {
		t.Fatalf("NewIssueCollector: %v", err)
	}
	result, err := coll.Collect(context.Background(), "tgt", repos)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, err := meter.RegisterCallback(coll.ObservableRegistration(result), coll.ObservableInstruments()...); err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}
	return collectMetrics(t, reader), result.FailedRepos()
}

func openIssues(now time.Time, n int) []collector.ExportedIssueNode {
	var out []collector.ExportedIssueNode
	for i := range n {
		out = append(out, collector.ExportedIssueNode{Number: i + 1, State: "OPEN", Title: fmt.Sprintf("issue %d", i+1), CreatedAt: now.Add(-time.Duration(i+1) * time.Hour)})
	}
	return out
}

func countKind(f *collector.FixtureIssueClient, kind string) int {
	n := 0
	for _, r := range f.Requests() {
		if r.Query == kind {
			n++
		}
	}
	return n
}

// With the setting on each open issue has a series with its number, title and
// the repository URL; a closed issue has none.
func TestIssueItems_OpenSeries(t *testing.T) {
	now := time.Now()
	gql := &collector.FixtureIssueClient{Issues: []collector.ExportedIssueNode{
		{Number: 12, State: "OPEN", Title: "Crash", CreatedAt: now.Add(-3 * time.Hour)},
		{Number: 13, State: "CLOSED", Title: "Fixed", CreatedAt: now.Add(-5 * time.Hour)},
		{Number: 14, State: "OPEN", Title: "Slow", CreatedAt: now.Add(-time.Hour), Labels: []string{"bug"}},
	}}
	rm, failed := collectIssueItems(t, gql, config.IssueFilters{}, []discovery.Repo{issueRepo}, collector.WithIssueItems())

	if len(failed) != 0 {
		t.Fatalf("failed = %v", failed)
	}
	assertFloatSeries(t, rm, semconv.MetricGitHubIssueOpenDuration, map[string]float64{
		issueItemKey(12, "Crash"): 3 * 3600,
		issueItemKey(14, "Slow"):  3600,
	})
	// The counts are unchanged.
	if got := intSeries(t, rm, semconv.MetricGitHubIssueCount); len(got) == 0 {
		t.Error("github.issue.count has no series with collection.issue_items on")
	}
}

// With the setting off the collector sends the requests it always did, pages
// no issue and exports no item series.
func TestIssueItems_OffSendsNoItemRequest(t *testing.T) {
	now := time.Now()
	gql := &collector.FixtureIssueClient{Issues: openIssues(now, 250)}
	rm, _ := collectIssueItems(t, gql, config.IssueFilters{}, []discovery.Repo{issueRepo})

	if got := floatSeries(t, rm, semconv.MetricGitHubIssueOpenDuration); len(got) != 0 {
		t.Errorf("series = %v, want none", got)
	}
	if got := requestKinds(gql); !slices.Equal(got, []string{"issue-count"}) {
		t.Errorf("requests = %v, want one issue-count", got)
	}
}

// With the setting on, the listing adds one request per 100 open issues per
// repo, and at least one; the count requests are the same.
func TestIssueItems_RequestsPerHundredOpenIssues(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		open, want int
	}{{0, 1}, {1, 1}, {100, 1}, {101, 2}, {250, 3}} {
		t.Run(fmt.Sprint(tc.open), func(t *testing.T) {
			off := &collector.FixtureIssueClient{Issues: openIssues(now, tc.open)}
			collectIssueItems(t, off, config.IssueFilters{}, []discovery.Repo{issueRepo})
			on := &collector.FixtureIssueClient{Issues: openIssues(now, tc.open)}
			rm, _ := collectIssueItems(t, on, config.IssueFilters{}, []discovery.Repo{issueRepo}, collector.WithIssueItems())

			if got := countKind(on, "issue-items"); got != tc.want {
				t.Errorf("issue-items requests = %d, want %d", got, tc.want)
			}
			if a, b := countKind(off, "issue-count"), countKind(on, "issue-count"); a != b {
				t.Errorf("issue-count requests = %d with items, %d without", b, a)
			}
			if got := floatSeries(t, rm, semconv.MetricGitHubIssueOpenDuration); len(got) != tc.open {
				t.Errorf("series = %d, want %d", len(got), tc.open)
			}
		})
	}
}

// Two repos are listed on their own: the request count is per repo.
func TestIssueItems_PerRepoRequests(t *testing.T) {
	now := time.Now()
	gql := &collector.FixtureIssueClient{Issues: openIssues(now, 150)}
	other := discovery.Repo{Owner: "org", Name: "other", FullName: "org/other"}
	collectIssueItems(t, gql, config.IssueFilters{}, []discovery.Repo{issueRepo, other}, collector.WithIssueItems())
	if got := countKind(gql, "issue-items"); got != 4 {
		t.Errorf("issue-items requests = %d, want 4 (2 repos of 150 open issues)", got)
	}
}

// The issue filters apply: a title pattern drops an issue, and a states filter
// without open lists nothing and sends no request.
func TestIssueItems_Filters(t *testing.T) {
	now := time.Now()
	issues := []collector.ExportedIssueNode{
		{State: "OPEN", Title: "Dependency Dashboard", CreatedAt: now.Add(-time.Hour)},
		{State: "OPEN", Title: "Crash", CreatedAt: now.Add(-time.Hour)},
	}

	patterns := config.IssueFilters{ExcludeTitleRegexps: []*regexp.Regexp{regexp.MustCompile(`^Dependency Dashboard$`)}}
	rm, _ := collectIssueItems(t, &collector.FixtureIssueClient{Issues: issues}, patterns, []discovery.Repo{issueRepo}, collector.WithIssueItems())
	assertFloatSeries(t, rm, semconv.MetricGitHubIssueOpenDuration, map[string]float64{issueItemKey(2, "Crash"): 3600})

	gql := &collector.FixtureIssueClient{Issues: issues}
	rm, _ = collectIssueItems(t, gql, config.IssueFilters{States: []string{"closed"}}, []discovery.Repo{issueRepo}, collector.WithIssueItems())
	if got := floatSeries(t, rm, semconv.MetricGitHubIssueOpenDuration); len(got) != 0 {
		t.Errorf("states=[closed]: series = %v, want none", got)
	}
	if n := countKind(gql, "issue-items"); n != 0 {
		t.Errorf("states=[closed]: %d issue-items requests, want 0", n)
	}
}

// A repo whose listing fails is reported failed and exports neither counts nor
// item series.
func TestIssueItems_ListingFailureFailsRepo(t *testing.T) {
	now := time.Now()
	gql := &collector.FixtureIssueClient{Issues: openIssues(now, 2), ItemsErr: errors.New("boom")}
	rm, failed := collectIssueItems(t, gql, config.IssueFilters{}, []discovery.Repo{issueRepo}, collector.WithIssueItems())
	if !slices.Equal(failed, []string{"org/repo"}) {
		t.Errorf("failed = %v, want org/repo", failed)
	}
	if got := intSeries(t, rm, semconv.MetricGitHubIssueCount); len(got) != 0 {
		t.Errorf("issue counts of a failed repo = %v, want none", got)
	}
}

// A closed issue ends its series with the next read, and a title edit starts
// a new one.
func TestIssueItems_ClosingAndTitleEdit(t *testing.T) {
	now := time.Now()
	gql := &collector.FixtureIssueClient{Issues: []collector.ExportedIssueNode{
		{Number: 1, State: "OPEN", Title: "A", CreatedAt: now.Add(-time.Hour)},
		{Number: 2, State: "OPEN", Title: "B", CreatedAt: now.Add(-time.Hour)},
	}}
	rm, _ := collectIssueItems(t, gql, config.IssueFilters{}, []discovery.Repo{issueRepo}, collector.WithIssueItems())
	if got := floatSeries(t, rm, semconv.MetricGitHubIssueOpenDuration); len(got) != 2 {
		t.Fatalf("first read: %v, want 2 series", got)
	}

	gql.Issues[0].State = "CLOSED"
	gql.Issues[1].Title = "B2"
	rm, _ = collectIssueItems(t, gql, config.IssueFilters{}, []discovery.Repo{issueRepo}, collector.WithIssueItems())
	assertFloatSeries(t, rm, semconv.MetricGitHubIssueOpenDuration, map[string]float64{issueItemKey(2, "B2"): 3600})
}

// The listing goes through the real GitHub client: it sends the open issue
// query with the variables it uses and no other, and decodes the response.
func TestIssueItems_RealClientQuery(t *testing.T) {
	var queries []string
	var vars []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string
			Variables map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(req.Query, "oldest:") {
			_, _ = w.Write([]byte(`{"data":{"repository":{"open":{"totalCount":1},"closed":{"totalCount":0},"oldest":{"nodes":[{"createdAt":"2026-01-01T00:00:00Z"}]},"labels":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`))
			return
		}
		queries = append(queries, req.Query)
		vars = append(vars, req.Variables)
		_, _ = w.Write([]byte(`{"data":{"repository":{"url":"https://ghe.example.com/org/repo","issues":{"nodes":[{"number":5,"title":"Crash","createdAt":"2026-01-01T00:00:00Z"}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`))
	}))
	defer srv.Close()
	ghc, err := ghclient.NewClient(ghclient.NewPATAuthenticator("token"), ghclient.WithBaseURL(srv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	rm, failed := collectIssueItems(t, ghc, config.IssueFilters{}, []discovery.Repo{issueRepo}, collector.WithIssueItems())
	if len(failed) != 0 {
		t.Fatalf("failed = %v", failed)
	}
	const want = `query($cursor:String$name:String!$owner:String!){repository(owner: $owner, name: $name){url,issues(first: 100, states: OPEN, after: $cursor){nodes{number,title,createdAt},pageInfo{hasNextPage,endCursor}}}}`
	if len(queries) != 1 || queries[0] != want {
		t.Errorf("queries = %q, want %q", queries, want)
	}
	if len(vars) == 1 && (vars[0]["owner"] != "org" || vars[0]["name"] != "repo" || len(vars[0]) != 3) {
		t.Errorf("variables = %v, want owner, name and cursor", vars[0])
	}
	dps := findGaugeFloat(t, rm, semconv.MetricGitHubIssueOpenDuration)
	if len(dps) != 1 {
		t.Fatalf("series = %v, want 1", dps)
	}
	if v, _ := dps[0].Attributes.Value(semconv.AttrVCSRepositoryURLFull); v.AsString() != "https://ghe.example.com/org/repo" {
		t.Errorf("vcs.repository.url.full = %q, want the repository's own host", v.AsString())
	}
	if v, _ := dps[0].Attributes.Value(semconv.AttrGitHubIssueNumber); v.AsInt64() != 5 {
		t.Errorf("github.issue.number = %v, want 5", v)
	}
}

// cancelAfterCounts cancels the cycle once the batched count query is served,
// as a SIGTERM between the count and the listing phases would.
type cancelAfterCounts struct {
	*collector.FixtureIssueClient
	cancel context.CancelFunc
}

func (c cancelAfterCounts) QueryRaw(ctx context.Context, query string, vars map[string]any) (*ghclient.RawResponse, error) {
	resp, err := c.FixtureIssueClient.QueryRaw(ctx, query, vars)
	c.cancel()
	return resp, err
}

// A listing that never starts because the cycle was cancelled leaves its repo
// reported as failed, not collected without item series.
func TestIssueItems_CancelledBeforeListingFailsRepos(t *testing.T) {
	gql := &collector.FixtureIssueClient{Issues: openIssues(time.Now(), 3)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mp, _ := newTestMeterProvider()
	coll, err := collector.NewIssueCollector(cancelAfterCounts{gql, cancel}, config.IssueFilters{}, mp.Meter("test"), nil, collector.WithIssueItems())
	if err != nil {
		t.Fatalf("NewIssueCollector: %v", err)
	}
	other := discovery.Repo{Owner: "org", Name: "other", FullName: "org/other"}
	result, err := coll.Collect(ctx, "tgt", []discovery.Repo{issueRepo, other})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if got := result.FailedRepos(); !slices.Equal(got, []string{"org/repo", "org/other"}) {
		t.Errorf("failed = %v, want both repos", got)
	}
	if n := countKind(gql, "issue-items"); n != 0 {
		t.Errorf("issue-items requests = %d after cancellation, want 0", n)
	}
}
