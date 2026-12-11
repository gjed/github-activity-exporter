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

// runMilestoneCycle runs one collection cycle of a target with a PR collector
// and, when on, the milestone collector, as main builds them: with the
// setting off the collector does not exist. The repos cover an open
// milestone with a due date, one without, an empty one, and a milestone
// closed recently, which gets the second read, and one closed long ago.
func runMilestoneCycle(t *testing.T, meter metric.Meter, on bool) {
	t.Helper()
	now := time.Now()
	day := 24 * time.Hour
	client := &collector.FixtureMilestoneClient{Repos: map[string]collector.FixtureMilestoneRepo{
		"planned": {Milestones: []collector.FixtureMilestone{
			{Number: 1, Title: "v2.0", DueOn: now.Add(14 * day), OpenIssues: 4, ClosedIssues: 10, OpenPRs: 2, MergedPRs: 7, ClosedPRs: 1},
			{Number: 2, Title: "later", OpenIssues: 1},
			{Number: 3, Title: "v1.0", DueOn: now.Add(-20 * day), ClosedAt: now.Add(-5 * day), ClosedIssues: 12, MergedPRs: 20},
			{Number: 4, Title: "v0.9", ClosedAt: now.Add(-80 * day), ClosedIssues: 3},
		}},
		"empty":  {Milestones: []collector.FixtureMilestone{{Number: 1, Title: "nothing yet"}}},
		"nomile": {},
	}}
	repos := alertRepoSource{
		{Owner: "acme", Name: "planned", FullName: "acme/planned"},
		{Owner: "acme", Name: "empty", FullName: "acme/empty"},
		{Owner: "acme", Name: "nomile", FullName: "acme/nomile"},
	}

	pr, err := collector.NewPRCollector(collector.NewFixturePRClient([]collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-time.Hour)},
	}), config.PRFilters{}, collector.PRCollectorConfig{LookbackDays: 30}, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	colls := collector.RunnerCollectors{PR: pr}
	if on {
		if colls.Milestones, err = collector.NewMilestoneCollector(client, meter, nil); err != nil {
			t.Fatal(err)
		}
	}
	r, err := collector.NewRunner(config.Target{Name: "acme"}, repos, colls, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.RunOnce(context.Background())
}

var milestoneMetrics = []string{sc.MetricGitHubMilestoneItems, sc.MetricGitHubMilestoneDue}

var milestoneAttributes = []string{
	sc.AttrGitHubMilestoneNumber, sc.AttrGitHubMilestoneTitle, sc.AttrGitHubMilestoneItemKind, sc.AttrGitHubMilestoneItemState,
}

// TestLiveCheck_Milestones pushes the github.milestone.* gauges over OTLP
// with collection.milestones on and off: both conform to the registry, and
// with it off no github.milestone.* metric or attribute exists.
func TestLiveCheck_Milestones(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("milestones=%v", on), func(t *testing.T) {
			out, err := runLiveCheck(t, func(t *testing.T, p *exporter.Provider) {
				runMilestoneCycle(t, p.Meter(), on)
			})
			if err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
			stats, err := liveCheckStatistics(out)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range milestoneMetrics {
				if got := stats.SeenRegistryMetrics[m] > 0; got != on {
					t.Errorf("live-check saw %s = %v, want %v", m, got, on)
				}
			}
			attrs := liveCheckAttributes(t, out)
			for _, a := range milestoneAttributes {
				if got := attrs[a] > 0; got != on {
					t.Errorf("live-check saw %s = %v, want %v", a, got, on)
				}
			}
			for name := range stats.SeenNonRegistryMetrics {
				if strings.HasPrefix(name, "github.milestone.") {
					t.Errorf("live-check saw %s, which the registry does not declare", name)
				}
			}
		})
	}
}

// TestPrometheusLiveCheck_Milestones checks /metrics with the setting on and
// off: live-check passes, every kind and state shows up, only milestones with
// a due date have a due series, a milestone closed long ago has none, and
// off exposes no github.milestone.* family.
func TestPrometheusLiveCheck_Milestones(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("milestones=%v", on), func(t *testing.T) {
			families := scrapeWith(t, func(t *testing.T, m metric.Meter) {
				runMilestoneCycle(t, m, on)
			})
			for name := range families {
				if !on && strings.HasPrefix(name, "github.milestone.") {
					t.Errorf("%s exposed with the setting off", name)
				}
			}
			for _, m := range milestoneMetrics {
				if got := families[m] != nil; got != on {
					t.Errorf("%s exposed = %v, want %v", m, got, on)
				}
			}
			if on {
				items := families[sc.MetricGitHubMilestoneItems]
				for _, a := range []struct {
					attr string
					want []string
				}{
					{sc.AttrGitHubMilestoneItemKind, sc.AttrGitHubMilestoneItemKindValues()},
					{sc.AttrGitHubMilestoneItemState, sc.AttrGitHubMilestoneItemStateValues()},
				} {
					got := labelValues(items, a.attr)
					for _, v := range a.want {
						if !got[v] {
							t.Errorf("%s lacks %s=%q: %v", sc.MetricGitHubMilestoneItems, a.attr, v, got)
						}
					}
				}
				titles := labelValues(items, sc.AttrGitHubMilestoneTitle)
				if len(titles) != 4 || titles["v0.9"] {
					t.Errorf("milestone titles = %v, want the 4 open or recently closed, not v0.9", titles)
				}
				if got := len(items.GetMetric()); got != 4*5 {
					t.Errorf("%s series = %d, want 5 per milestone", sc.MetricGitHubMilestoneItems, got)
				}
				if got := len(families[sc.MetricGitHubMilestoneDue].GetMetric()); got != 2 {
					t.Errorf("%s series = %d, want the 2 milestones with a due date", sc.MetricGitHubMilestoneDue, got)
				}
			}
			if _, err := runPrometheusLiveCheck(t, families); err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
		})
	}
}
