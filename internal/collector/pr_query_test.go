package collector_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shurcooL/githubv4"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// Both scans' query text without the github.pr.checks fields: with
// collection.pr_checks off the exporter must send exactly this.
const (
	queryHead = `query($cursor:String$labels:[String!]$name:String!$orderBy:IssueOrder!$owner:String!$states:[PullRequestState!]){repository(owner: $owner, name: $name){url,pullRequests(first: `
	queryTail = `, states: $states, labels: $labels, orderBy: $orderBy, after: $cursor){nodes{number,state,isDraft,createdAt,updatedAt,mergedAt,closedAt,headRefName,additions,deletions,author{__typename,login},mergedBy{login},labels(first: 20){nodes{name}},reviews(first: 50){nodes{state}},reviewDecision`
	queryEnd  = `},pageInfo{hasNextPage,endCursor}}}}`

	baseQuery   = queryHead + "100" + queryTail + queryEnd
	checksQuery = queryHead + "25" + queryTail +
		`,mergeable,commits(last: 1){nodes{commit{statusCheckRollup{state}}}}` + queryEnd
)

// queriesSent runs one cycle with both scans through the real GraphQL client
// against a server that answers the open scan with openPage and the event
// scan with an empty page, and returns the query texts in order and the
// exported metrics.
func queriesSent(t *testing.T, cfg collector.PRCollectorConfig, openPage string) ([]string, metricdata.ResourceMetrics) {
	t.Helper()
	const empty = `{"data":{"repository":{"pullRequests":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query     string
			Variables struct{ OrderBy struct{ Field string } }
		}
		_ = json.Unmarshal(body, &req)
		queries = append(queries, req.Query)
		if req.Variables.OrderBy.Field == "CREATED_AT" {
			_, _ = w.Write([]byte(openPage))
			return
		}
		_, _ = w.Write([]byte(empty))
	}))
	t.Cleanup(srv.Close)

	mp, reader := newTestMeterProvider()
	coll, err := collector.NewPRCollector(githubv4.NewEnterpriseClient(srv.URL, srv.Client()), config.PRFilters{}, cfg, mp.Meter("test"), nil)
	if err != nil {
		t.Fatalf("NewPRCollector: %v", err)
	}
	now := time.Now()
	result, err := coll.Collect(context.Background(), "tgt", oneRepo, sinceAll(oneRepo, now.Add(-time.Hour)), now)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, err := mp.Meter("test").RegisterCallback(coll.ObservableRegistration(result), coll.ObservableInstruments()...); err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}
	return queries, collectMetrics(t, reader)
}

// With collection.pr_checks off the open scan and the event scan send the
// query without the checks fields, and no github.pr.checks series exists.
func TestPRCollector_ChecksOffQueriesUnchanged(t *testing.T) {
	page := `{"data":{"repository":{"pullRequests":{"nodes":[{"number":1,"state":"OPEN","isDraft":false,"createdAt":"2026-12-01T10:00:00Z","labels":{"nodes":[]},"reviews":{"nodes":[]}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	queries, rm := queriesSent(t, collector.PRCollectorConfig{LookbackDays: 30}, page)

	if len(queries) != 2 || queries[0] != baseQuery || queries[1] != baseQuery {
		t.Errorf("queries = %q, want two of %q", queries, baseQuery)
	}
	if got := intSeries(t, rm, semconv.MetricGitHubPrChecks); len(got) != 0 {
		t.Errorf("%s = %v with collection.pr_checks off, want no series", semconv.MetricGitHubPrChecks, got)
	}
}

// With it on only the open scan changes: 25 PRs per page and the checks
// fields, decoded from the response into github.pr.checks.
func TestPRCollector_ChecksOnQueryShape(t *testing.T) {
	page := `{"data":{"repository":{"pullRequests":{"nodes":[{"number":1,"state":"OPEN","isDraft":false,"createdAt":"2026-12-01T10:00:00Z","labels":{"nodes":[]},"reviews":{"nodes":[]},
		"mergeable":"CONFLICTING","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	queries, rm := queriesSent(t, collector.PRCollectorConfig{LookbackDays: 30, PRChecks: true}, page)

	if len(queries) != 2 || queries[0] != checksQuery || queries[1] != baseQuery {
		t.Errorf("queries = %q, want %q then %q", queries, checksQuery, baseQuery)
	}
	assertSeries(t, rm, semconv.MetricGitHubPrChecks, map[string]int64{
		checksSeries("failure", "conflicting", "", "open"): 1,
	})
}

// vcs.repository.url.full is the web URL the server reports for the repo, so
// a GitHub Enterprise target gets its own host, never github.com.
func TestPRCollector_RepoURLOnOwnHost(t *testing.T) {
	page := `{"data":{"repository":{"url":"https://ghe.example.com/org/repo","pullRequests":{"nodes":[
		{"number":1,"state":"OPEN","isDraft":false,"createdAt":"2026-12-01T10:00:00Z","labels":{"nodes":[]},"reviews":{"nodes":[]}},
		{"number":2,"state":"OPEN","isDraft":true,"createdAt":"2026-12-01T10:00:00Z","labels":{"nodes":[]},"reviews":{"nodes":[]}}],
		"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`
	_, rm := queriesSent(t, collector.PRCollectorConfig{LookbackDays: 30}, page)

	const url = "vcs.repository.url.full=https://ghe.example.com/org/repo"
	assertSeries(t, rm, semconv.MetricVCSChangeCount, map[string]int64{
		tgtRepo + "vcs.change.state=open," + orgRepo + "," + url: 1,
		tgtRepo + "vcs.change.state=wip," + orgRepo + "," + url:  1,
	})
	for _, dp := range findGaugeInt(t, rm, semconv.MetricGitHubPrOpenByAge) {
		if _, ok := dp.Attributes.Value(semconv.AttrVCSRepositoryURLFull); ok {
			t.Errorf("%s carries vcs.repository.url.full; only vcs.change.count does", semconv.MetricGitHubPrOpenByAge)
		}
	}
}
