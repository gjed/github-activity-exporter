package collector_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// The Runner drives the milestone collector with the others: it exports its
// gauges, counts a failed repo as a GraphQL error and marks the cycle
// partial, and records a collect span with the milestones collector value.
func TestRunner_MilestoneCollector(t *testing.T) {
	ok := collector.FixtureMilestoneRepo{Milestones: []collector.FixtureMilestone{{Number: 1, Title: "m", OpenIssues: 2}}}
	client := &collector.FixtureMilestoneClient{
		Repos:       map[string]collector.FixtureMilestoneRepo{"a": ok, "broken": ok},
		AliasErrors: map[string]string{"broken": "INTERNAL"},
	}
	tp, rec := newRecorder(t)
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	coll, err := collector.NewMilestoneCollector(client, meter, nil, collector.WithTracer(tp.Tracer("test")))
	if err != nil {
		t.Fatalf("NewMilestoneCollector: %v", err)
	}
	self := &fakeSelfMetrics{}
	r, err := collector.NewRunner(config.Target{Name: "tgt"}, staticRepoSource{repos: alertRepos("a", "broken")},
		collector.RunnerCollectors{Milestones: coll}, meter, nil,
		collector.WithSelfMetrics(self), collector.WithCycleTracer(tp.Tracer("test")))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r.RunOnce(context.Background())

	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems,
		intSeries(t, collectMetrics(t, reader), semconv.MetricGitHubMilestoneItems), milestoneItems("a", 1, "m", 2, 0, 0, 0, 0))
	if want := fmt.Sprint([]string{semconv.AttrGitHubApiEndpointGraphQL}); fmt.Sprint(self.apiErrors) != want {
		t.Errorf("api errors = %v, want %v", self.apiErrors, want)
	}

	var collects, partial int
	for _, s := range rec.Ended() {
		switch s.Name() {
		case semconv.SpanGitHubExporterCollect:
			if attrsOf(s)[semconv.AttrGitHubExporterCollector].AsString() == semconv.AttrGitHubExporterCollectorMilestones {
				collects++
			}
		case semconv.SpanGitHubExporterCycle:
			if attrsOf(s)[semconv.AttrGitHubExporterCycleOutcome].AsString() == semconv.AttrGitHubExporterCycleOutcomePartial {
				partial++
			}
		}
	}
	if collects != 1 || partial != 1 {
		t.Errorf("milestones collect spans = %d, partial cycles = %d, want 1 and 1", collects, partial)
	}
}

// A milestone has series while it is open or was closed within 30 days; every
// cycle reads the repos again, so a milestone that closed 31 days ago, was
// deleted, or belongs to a repo that left discovery has no series from the
// next cycle, and a renamed milestone starts new series and ends the old.
func TestRunner_MilestoneSeriesLifecycle(t *testing.T) {
	client := &collector.FixtureMilestoneClient{Repos: map[string]collector.FixtureMilestoneRepo{
		"a": {Milestones: []collector.FixtureMilestone{
			{Number: 1, Title: "v1", OpenIssues: 3},
			{Number: 2, Title: "closing", ClosedAt: daysAgo(29), ClosedIssues: 5},
			{Number: 3, Title: "doomed", OpenIssues: 1},
		}},
		"b": {Milestones: []collector.FixtureMilestone{{Number: 1, Title: "b1", OpenIssues: 1}}},
	}}
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	coll, err := collector.NewMilestoneCollector(client, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := &changingRepoSource{}
	source.set(alertRepos("a", "b"))
	r, err := collector.NewRunner(config.Target{Name: "tgt"}, source, collector.RunnerCollectors{Milestones: coll}, meter, nil)
	if err != nil {
		t.Fatal(err)
	}

	r.RunOnce(context.Background())
	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems, intSeries(t, collectMetrics(t, reader), semconv.MetricGitHubMilestoneItems), joinSeries(
		milestoneItems("a", 1, "v1", 3, 0, 0, 0, 0),
		milestoneItems("a", 2, "closing", 0, 5, 0, 0, 0),
		milestoneItems("a", 3, "doomed", 1, 0, 0, 0, 0),
		milestoneItems("b", 1, "b1", 1, 0, 0, 0, 0),
	))

	// Two days later: milestone 2 closed 31 days ago, 3 is deleted, 1 is
	// renamed, and b is no longer discovered.
	client.Repos["a"] = collector.FixtureMilestoneRepo{Milestones: []collector.FixtureMilestone{
		{Number: 1, Title: "v1.0", OpenIssues: 2, MergedPRs: 1},
		{Number: 2, Title: "closing", ClosedAt: time.Now().Add(-31 * 24 * time.Hour), ClosedIssues: 5},
	}}
	source.set(alertRepos("a"))
	r.RunOnce(context.Background())

	assertMilestoneSeries(t, semconv.MetricGitHubMilestoneItems, intSeries(t, collectMetrics(t, reader), semconv.MetricGitHubMilestoneItems),
		milestoneItems("a", 1, "v1.0", 2, 0, 0, 0, 1))
}
