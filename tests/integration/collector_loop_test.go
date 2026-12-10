//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// TestCollectionLoop_MockData starts a full collection cycle using fixture data
// (no network calls) and asserts that the expected metric values are recorded.
func TestCollectionLoop_MockData(t *testing.T) {
	now := time.Now()
	// MergedAt is 1ms in the future relative to "now" so it is guaranteed to
	// be after the first RunOnce's lastCollectedAt (which is set to ~now).
	mergedAt := now.Add(10 * time.Millisecond)

	// ── PR fixture: 2 open, 1 merged (automerge, no reviews) ─────────────────
	prNodes := []collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-48 * time.Hour)},
		{Number: 2, State: "OPEN", CreatedAt: now.Add(-24 * time.Hour)},
		{Number: 3, State: "MERGED", CreatedAt: now.Add(-5 * time.Hour), MergedAt: &mergedAt},
	}

	// ── Issue fixture: 1 open real issue, 1 dashboard ─────────────────────────
	openIssues := makeIssues(now)

	// ── Dashboard fixture ──────────────────────────────────────────────────────
	dashBody := `
This issue lists Renovate updates and detected dependencies.

## Awaiting Schedule
- [ ] <!-- unschedule-branch=renovate/foo -->foo
- [ ] <!-- unschedule-branch=renovate/bar -->bar

## Rate-Limited
- [x] <!-- unlimit-branch=renovate/baz -->baz

## Pending Approval

## Open
- [ ] <!-- rebase-branch=renovate/quux -->quux
`

	// Build a test meter provider with a manual reader for synchronous collection.
	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	meter := mp.Meter("integration-test")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// ── Build collectors ───────────────────────────────────────────────────────
	prColl, err := collector.NewPRCollector(
		collector.NewFixturePRClient(prNodes),
		config.PRFilters{},
		collector.PRCollectorConfig{LookbackDays: 30},
		meter,
		nil,
	)
	if err != nil {
		t.Fatalf("NewPRCollector: %v", err)
	}

	issColl, err := collector.NewIssueCollector(
		&collector.FixtureIssueClient{Issues: openIssues},
		config.IssueFilters{},
		meter,
		nil,
	)
	if err != nil {
		t.Fatalf("NewIssueCollector: %v", err)
	}

	dashIssues := makeDashboardIssueWithBody(dashBody)
	dashColl, err := collector.NewDashboardCollector(
		&collector.FixtureIssueClient{Issues: dashIssues},
		"renovate[bot]",
		meter,
		nil,
	)
	if err != nil {
		t.Fatalf("NewDashboardCollector: %v", err)
	}

	// ── Build runner ───────────────────────────────────────────────────────────
	targetCfg := config.Target{Name: "test-target", Auth: config.Auth{Token: "x"}, Repos: []string{"org/repo"}}
	source := &fakeRepoSource{repos: []discovery.Repo{{Owner: "org", Name: "repo", FullName: "org/repo"}}}

	runner, err := collector.NewRunner(targetCfg, source, collector.RunnerCollectors{
		PR:        prColl,
		Issue:     issColl,
		Dashboard: dashColl,
	}, meter, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// ── Two collection cycles ──────────────────────────────────────────────────
	// First cycle: sets lastCollectedAt = now (no events recorded).
	// Second cycle: records events for PRs closed after the first cycle.
	runner.RunOnce(ctx)
	time.Sleep(20 * time.Millisecond) // ensure mergedAt < lastCollectedAt of cycle 2
	runner.RunOnce(ctx)

	// ── Collect metrics ────────────────────────────────────────────────────────
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}

	// ── Assertions ─────────────────────────────────────────────────────────────

	// PR state counts
	prCounts := gaugeInt64Map(t, rm, semconv.MetricVCSChangeCount, semconv.AttrVCSChangeState)
	if prCounts["open"] != 2 {
		t.Errorf("vcs.change.count{vcs.change.state=open} = %d, want 2", prCounts["open"])
	}

	// PR age gauge should exist (oldest open PR is ~48h)
	prAge := gaugeFloat64Values(t, rm, semconv.MetricGitHubPrAge)
	if len(prAge) == 0 {
		t.Error("no github.pr.age data points")
	}

	// PR close duration histogram should have 1 observation (merged PR)
	closeDur := histogramPoints(t, rm, semconv.MetricGitHubPrCloseDuration)
	if len(closeDur) == 0 || closeDur[0].Count != 1 {
		t.Errorf("github.pr.close.duration count = %d, want 1", func() uint64 {
			if len(closeDur) > 0 {
				return closeDur[0].Count
			}
			return 0
		}())
	}

	// Issue count
	issCounts := gaugeInt64Map(t, rm, semconv.MetricGitHubIssueCount, semconv.AttrGitHubIssueState)
	if issCounts["open"] != 1 {
		t.Errorf("github.issue.count{state=open} = %d, want 1", issCounts["open"])
	}

	// Dashboard queue
	dashSections := gaugeInt64Map(t, rm, semconv.MetricRenovateDashboardQueue, semconv.AttrRenovateDashboardSection)
	if dashSections[semconv.AttrRenovateDashboardSectionAwaitingSchedule] != 2 {
		t.Errorf("awaiting-schedule = %d, want 2", dashSections[semconv.AttrRenovateDashboardSectionAwaitingSchedule])
	}
	if dashSections[semconv.AttrRenovateDashboardSectionRateLimited] != 1 {
		t.Errorf("rate-limited = %d, want 1", dashSections[semconv.AttrRenovateDashboardSectionRateLimited])
	}

	// parse_error should be 0
	parseErr := gaugeInt64Values(t, rm, semconv.MetricRenovateDashboardParseError)
	for _, v := range parseErr {
		if v != 0 {
			t.Errorf("renovate.dashboard.parse_error = %d, want 0", v)
		}
	}
}

// ── helpers ──────────────────────────────────────────────────────────────────

func gaugeInt64Map(t *testing.T, rm metricdata.ResourceMetrics, name, attrKey string) map[string]int64 {
	t.Helper()
	key := attribute.Key(attrKey)
	m := make(map[string]int64)
	dpsInt64 := func(data metricdata.Aggregation) []metricdata.DataPoint[int64] {
		if g, ok := data.(metricdata.Gauge[int64]); ok {
			return g.DataPoints
		}
		if s, ok := data.(metricdata.Sum[int64]); ok {
			return s.DataPoints
		}
		return nil
	}
	for _, sm := range rm.ScopeMetrics {
		for _, met := range sm.Metrics {
			if met.Name == name {
				for _, dp := range dpsInt64(met.Data) {
					if v, ok := dp.Attributes.Value(key); ok {
						m[v.AsString()] += dp.Value
					}
				}
			}
		}
	}
	return m
}

func gaugeFloat64Values(t *testing.T, rm metricdata.ResourceMetrics, name string) []float64 {
	t.Helper()
	var vals []float64
	for _, sm := range rm.ScopeMetrics {
		for _, met := range sm.Metrics {
			if met.Name == name {
				if g, ok := met.Data.(metricdata.Gauge[float64]); ok {
					for _, dp := range g.DataPoints {
						vals = append(vals, dp.Value)
					}
				}
			}
		}
	}
	return vals
}

func gaugeInt64Values(t *testing.T, rm metricdata.ResourceMetrics, name string) []int64 {
	t.Helper()
	var vals []int64
	for _, sm := range rm.ScopeMetrics {
		for _, met := range sm.Metrics {
			if met.Name == name {
				if g, ok := met.Data.(metricdata.Gauge[int64]); ok {
					for _, dp := range g.DataPoints {
						vals = append(vals, dp.Value)
					}
				}
			}
		}
	}
	return vals
}

func histogramPoints(t *testing.T, rm metricdata.ResourceMetrics, name string) []metricdata.HistogramDataPoint[float64] {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, met := range sm.Metrics {
			if met.Name == name {
				if h, ok := met.Data.(metricdata.Histogram[float64]); ok {
					return h.DataPoints
				}
			}
		}
	}
	return nil
}
