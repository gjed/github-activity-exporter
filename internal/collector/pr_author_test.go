package collector_test

import (
	"context"
	"maps"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// intSeries maps the encoded attributes of every point of an int64 metric to
// its value.
func intSeries(t *testing.T, rm metricdata.ResourceMetrics, name string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	for _, dp := range findGaugeInt(t, rm, name) {
		out[dp.Attributes.Encoded(attribute.DefaultEncoder())] = dp.Value
	}
	return out
}

func assertSeries(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]int64) {
	t.Helper()
	if got := intSeries(t, rm, name); !maps.Equal(got, want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

const (
	tgtRepo = "exporter.target=tgt,"
	// orgRepo are the repo attributes of oneRepo; they sort after the
	// github.* ones. repoURL is its vcs.repository.url.full, on vcs.change.count only.
	orgRepo   = "vcs.owner.name=org,vcs.repository.name=repo"
	repoURL   = "vcs.repository.url.full=https://github.com/org/repo"
	aliceRepo = tgtRepo + "github.pr.author=alice," + orgRepo
	renoRepo  = tgtRepo + "github.pr.author=renovate," + orgRepo
	noneRepo  = tgtRepo + orgRepo
)

// collectPRs runs one Collect over nodes with the observable callback
// registered, and returns the exported metrics.
func collectPRs(t *testing.T, nodes []collector.ExportedPRNode, prAuthor bool, since map[string]time.Time, now time.Time) metricdata.ResourceMetrics {
	t.Helper()
	return collectPRsWith(t, nodes, collector.PRCollectorConfig{LookbackDays: 30, PRAuthor: prAuthor}, since, now)
}

func collectPRsWith(t *testing.T, nodes []collector.ExportedPRNode, cfg collector.PRCollectorConfig, since map[string]time.Time, now time.Time) metricdata.ResourceMetrics {
	t.Helper()
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	coll, err := collector.NewPRCollector(collector.NewFixturePRClient(nodes), config.PRFilters{}, cfg, meter, nil)
	if err != nil {
		t.Fatalf("NewPRCollector: %v", err)
	}
	result, err := coll.Collect(context.Background(), "tgt", oneRepo, since, now)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, err := meter.RegisterCallback(coll.ObservableRegistration(result), coll.ObservableInstruments()...); err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}
	return collectMetrics(t, reader)
}

// With the setting on, the open PR gauge and the four counters carry the
// GraphQL login verbatim; a deleted account has the series without it.
func TestPRCollector_CountersWithAuthor(t *testing.T) {
	now := time.Now()
	rm := collectPRs(t, sizeNodes(now), true, sinceAll(oneRepo, now.Add(-time.Hour)), now)

	assertSeries(t, rm, semconv.MetricGitHubPrCreated, map[string]int64{aliceRepo: 1, renoRepo: 0, noneRepo: 0})
	assertSeries(t, rm, semconv.MetricGitHubPrMerged, map[string]int64{aliceRepo: 1, renoRepo: 1, noneRepo: 0})
	assertSeries(t, rm, semconv.MetricGitHubPrClosed, map[string]int64{aliceRepo: 0, renoRepo: 0, noneRepo: 1})
	assertSeries(t, rm, semconv.MetricGitHubPrAutomerged, map[string]int64{aliceRepo: 1, renoRepo: 1, noneRepo: 0})
	assertSeries(t, rm, semconv.MetricVCSChangeCount, map[string]int64{
		tgtRepo + "github.pr.author=alice,vcs.change.state=open," + orgRepo + "," + repoURL: 1,
	})
	// The age and review status gauges never carry it.
	for _, dp := range findGaugeFloat(t, rm, semconv.MetricGitHubPrAge) {
		if _, ok := dp.Attributes.Value(semconv.AttrGitHubPrAuthor); ok {
			t.Errorf("%s carries github.pr.author", semconv.MetricGitHubPrAge)
		}
	}
	for _, dp := range findGaugeInt(t, rm, semconv.MetricGitHubPrReviewStatus) {
		if _, ok := dp.Attributes.Value(semconv.AttrGitHubPrAuthor); ok {
			t.Errorf("%s carries github.pr.author", semconv.MetricGitHubPrReviewStatus)
		}
	}
}

// With the setting off, no PR metric carries the author, and the counters
// and the gauge hold the repo-level values: the series a run before the
// attribute existed exports.
func TestPRCollector_CountersWithoutAuthor(t *testing.T) {
	now := time.Now()
	rm := collectPRs(t, sizeNodes(now), false, sinceAll(oneRepo, now.Add(-time.Hour)), now)

	assertSeries(t, rm, semconv.MetricGitHubPrCreated, map[string]int64{noneRepo: 1})
	assertSeries(t, rm, semconv.MetricGitHubPrMerged, map[string]int64{noneRepo: 2})
	assertSeries(t, rm, semconv.MetricGitHubPrClosed, map[string]int64{noneRepo: 1})
	assertSeries(t, rm, semconv.MetricGitHubPrAutomerged, map[string]int64{noneRepo: 2})
	assertSeries(t, rm, semconv.MetricVCSChangeCount, map[string]int64{
		tgtRepo + "vcs.change.state=open," + orgRepo + "," + repoURL: 1,
	})
}

// With the setting on, the counters of an author with an open PR exist at
// zero from the repo's first cycle, which records no events.
func TestPRCollector_AuthorCountersExistAtZero(t *testing.T) {
	now := time.Now()
	nodes := []collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-time.Hour), Author: "alice"},
		{Number: 2, State: "OPEN", CreatedAt: now.Add(-time.Hour), Author: "renovate", AuthorIsBot: true},
	}
	rm := collectPRs(t, nodes, true, nil, now)
	zero := map[string]int64{aliceRepo: 0, renoRepo: 0, noneRepo: 0}
	for _, name := range []string{semconv.MetricGitHubPrCreated, semconv.MetricGitHubPrMerged, semconv.MetricGitHubPrClosed, semconv.MetricGitHubPrAutomerged} {
		assertSeries(t, rm, name, zero)
	}
}
