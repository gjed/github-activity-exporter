//go:build integration

package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/exporter"
	sc "github.com/gjed/github-activity-exporter/internal/semconv"
)

// runItemCycles runs two collection cycles of a target with a PR and an issue
// collector, as main builds them: prItems and issueItems are the two
// switches. The second cycle's event scan sees a PR merged after the first,
// which is what vcs.change.time_to_merge records.
func runItemCycles(t *testing.T, meter metric.Meter, prItems, issueItems bool) {
	t.Helper()
	now := time.Now()
	hour := time.Hour
	prs := collector.NewFixturePRClient([]collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-48 * hour), HeadRefName: "renovate/foo", Title: "chore(deps): update foo", Author: "renovate", AuthorIsBot: true, ApprovedAt: ptr(now.Add(-47 * hour))},
		{Number: 2, State: "OPEN", IsDraft: true, CreatedAt: now.Add(-5 * hour), HeadRefName: "feat/wip", Title: "feat: wip", Author: "dev"},
	})
	pr, err := collector.NewPRCollector(prs, config.PRFilters{}, collector.PRCollectorConfig{LookbackDays: 30, PRAuthor: true, PRItems: prItems}, meter, nil)
	if err != nil {
		t.Fatal(err)
	}

	var issueOpts []collector.Option
	if issueItems {
		issueOpts = append(issueOpts, collector.WithIssueItems())
	}
	iss, err := collector.NewIssueCollector(&collector.FixtureIssueClient{Issues: []collector.ExportedIssueNode{
		{Number: 12, State: "OPEN", Title: "Crash on startup", CreatedAt: now.Add(-72 * hour)},
		{Number: 13, State: "CLOSED", Title: "Fixed", CreatedAt: now.Add(-96 * hour)},
	}}, config.IssueFilters{}, meter, nil, issueOpts...)
	if err != nil {
		t.Fatal(err)
	}

	r, err := collector.NewRunner(config.Target{Name: "acme"},
		alertRepoSource{{Owner: "acme", Name: "repo", FullName: "acme/repo"}},
		collector.RunnerCollectors{PR: pr, Issue: iss}, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.RunOnce(context.Background())

	merged := time.Now()
	prs.Nodes = append(prs.Nodes, collector.ExportedPRNode{
		Number: 3, State: "MERGED", CreatedAt: merged.Add(-4 * hour), MergedAt: &merged,
		HeadRefName: "fix/bar", Title: "fix: bar", Author: "dev",
	})
	time.Sleep(20 * time.Millisecond)
	r.RunOnce(context.Background())
}

func ptr[T any](v T) *T { return &v }

var (
	prItemMetrics    = []string{sc.MetricVCSChangeDuration, sc.MetricVCSChangeTimeToApproval, sc.MetricVCSChangeTimeToMerge}
	issueItemMetrics = []string{sc.MetricGitHubIssueOpenDuration}
	issueItemAttrs   = []string{sc.AttrGitHubIssueNumber, sc.AttrGitHubIssueTitle}
)

// itemCases are the switch combinations: each is independent of the other.
var itemCases = []struct{ pr, issue bool }{{false, false}, {true, false}, {false, true}, {true, true}}

// TestLiveCheck_ItemSeries pushes the per-PR and per-issue gauges over OTLP
// with every combination of collection.pr_items and collection.issue_items:
// all conform to the registry, including vcs.change.time_to_approval, which
// has stability development, and a metric or attribute exists only with its
// own switch on. The vcs.* attributes of the per-PR gauges are not in the
// registry's attribute statistics, which count only the attributes the
// registry defines itself; the Prometheus test checks them on the samples.
func TestLiveCheck_ItemSeries(t *testing.T) {
	for _, tc := range itemCases {
		t.Run(fmt.Sprintf("pr_items=%v+issue_items=%v", tc.pr, tc.issue), func(t *testing.T) {
			out, err := runLiveCheck(t, func(t *testing.T, p *exporter.Provider) {
				runItemCycles(t, p.Meter(), tc.pr, tc.issue)
			})
			if err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
			stats, err := liveCheckStatistics(out)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range prItemMetrics {
				if got := stats.SeenRegistryMetrics[m] > 0; got != tc.pr {
					t.Errorf("live-check saw %s = %v, want %v", m, got, tc.pr)
				}
			}
			for _, m := range issueItemMetrics {
				if got := stats.SeenRegistryMetrics[m] > 0; got != tc.issue {
					t.Errorf("live-check saw %s = %v, want %v", m, got, tc.issue)
				}
			}
			attrs := liveCheckAttributes(t, out)
			for _, a := range issueItemAttrs {
				if got := attrs[a] > 0; got != tc.issue {
					t.Errorf("live-check saw %s = %v, want %v", a, got, tc.issue)
				}
			}
			for name := range stats.SeenNonRegistryMetrics {
				if strings.HasPrefix(name, "vcs.change.") || strings.HasPrefix(name, "github.issue.") {
					t.Errorf("live-check saw %s, which the registry does not declare", name)
				}
			}
		})
	}
}

// TestPrometheusLiveCheck_ItemSeries checks /metrics with every combination
// of the switches: live-check passes, the families exist only with their
// switch on, and each carries one series per item with the item's title.
func TestPrometheusLiveCheck_ItemSeries(t *testing.T) {
	for _, tc := range itemCases {
		t.Run(fmt.Sprintf("pr_items=%v+issue_items=%v", tc.pr, tc.issue), func(t *testing.T) {
			families := scrapeWith(t, func(t *testing.T, m metric.Meter) {
				runItemCycles(t, m, tc.pr, tc.issue)
			})
			for _, m := range prItemMetrics {
				if got := families[m] != nil; got != tc.pr {
					t.Errorf("%s exposed = %v, want %v", m, got, tc.pr)
				}
			}
			for _, m := range issueItemMetrics {
				if got := families[m] != nil; got != tc.issue {
					t.Errorf("%s exposed = %v, want %v", m, got, tc.issue)
				}
			}
			if tc.pr {
				duration := families[sc.MetricVCSChangeDuration]
				if got := labelValues(duration, sc.AttrVCSChangeTitle); len(got) != 2 || !got["chore(deps): update foo"] || !got["feat: wip"] {
					t.Errorf("%s titles = %v, want the 2 open PRs", sc.MetricVCSChangeDuration, got)
				}
				if got := labelValues(duration, sc.AttrVCSChangeState); len(got) != 2 || !got["open"] || !got["wip"] {
					t.Errorf("%s states = %v, want open and wip", sc.MetricVCSChangeDuration, got)
				}
				if got := labelValues(duration, sc.AttrGitHubPrAuthor); len(got) != 2 || !got["renovate"] || !got["dev"] {
					t.Errorf("%s authors = %v, want renovate and dev", sc.MetricVCSChangeDuration, got)
				}
				if got := labelValues(duration, sc.AttrVCSRepositoryURLFull); len(got) != 1 || !got["https://github.com/acme/repo"] {
					t.Errorf("%s repository urls = %v", sc.MetricVCSChangeDuration, got)
				}
				if got := labelValues(duration, sc.AttrVCSRefHeadName); len(got) != 2 || !got["renovate/foo"] || !got["feat/wip"] {
					t.Errorf("%s head refs = %v", sc.MetricVCSChangeDuration, got)
				}
				if got := labelValues(duration, sc.AttrVCSChangeID); len(got) != 2 || !got["1"] || !got["2"] {
					t.Errorf("%s ids = %v, want 1 and 2", sc.MetricVCSChangeDuration, got)
				}
				if got := len(families[sc.MetricVCSChangeTimeToApproval].GetMetric()); got != 1 {
					t.Errorf("%s series = %d, want 1 (the approved PR)", sc.MetricVCSChangeTimeToApproval, got)
				}
				if got := labelValues(families[sc.MetricVCSChangeTimeToMerge], sc.AttrVCSChangeTitle); len(got) != 1 || !got["fix: bar"] {
					t.Errorf("%s titles = %v, want the merged PR", sc.MetricVCSChangeTimeToMerge, got)
				}
			}
			if tc.issue {
				open := families[sc.MetricGitHubIssueOpenDuration]
				if got := labelValues(open, sc.AttrGitHubIssueTitle); len(got) != 1 || !got["Crash on startup"] {
					t.Errorf("%s titles = %v, want the open issue only", sc.MetricGitHubIssueOpenDuration, got)
				}
				if got := labelValues(open, sc.AttrGitHubIssueNumber); len(got) != 1 || !got["12"] {
					t.Errorf("%s numbers = %v, want 12", sc.MetricGitHubIssueOpenDuration, got)
				}
			}
			if _, err := runPrometheusLiveCheck(t, families); err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
		})
	}
}
