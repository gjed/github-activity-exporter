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

// The Runner drives the Dependabot collector with the others: it exports its
// gauges, counts a failed repo as a GraphQL error and marks the cycle
// partial, and records a collect span with the dependabot collector value.
func TestRunner_DependabotCollector(t *testing.T) {
	now := time.Now()
	ok := collector.FixtureAlertRepo{Alerts: []collector.ExportedAlert{{Severity: "HIGH", Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now}}}
	client := &collector.FixtureAlertClient{
		Repos:       map[string]collector.FixtureAlertRepo{"a": ok, "broken": ok, "denied": ok},
		AliasErrors: map[string]string{"broken": "INTERNAL", "denied": "FORBIDDEN"},
	}
	tp, rec := newRecorder(t)
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	dep, err := collector.NewDependabotCollector(client, meter, nil, collector.WithTracer(tp.Tracer("test")))
	if err != nil {
		t.Fatalf("NewDependabotCollector: %v", err)
	}
	self := &fakeSelfMetrics{}
	r, err := collector.NewRunner(config.Target{Name: "tgt"}, staticRepoSource{repos: alertRepos("a", "broken", "denied")},
		collector.RunnerCollectors{Dependabot: dep}, meter, nil,
		collector.WithSelfMetrics(self), collector.WithCycleTracer(tp.Tracer("test")))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r.RunOnce(context.Background())

	rm := collectMetrics(t, reader)
	assertSeries(t, rm, semconv.MetricGitHubDependabotAlertsEnabled, map[string]int64{
		alertEnabledSeries("a"):      1,
		alertEnabledSeries("denied"): 0,
	})
	assertSeries(t, rm, semconv.MetricGitHubDependabotAlertCount, map[string]int64{
		alertCountSeries("a", "high", "npm", "runtime"): 1,
	})
	if want := fmt.Sprint([]string{semconv.AttrGitHubApiEndpointGraphQL}); fmt.Sprint(self.apiErrors) != want {
		t.Errorf("api errors = %v, want %v", self.apiErrors, want)
	}

	var collects, partial int
	for _, s := range rec.Ended() {
		switch s.Name() {
		case semconv.SpanGitHubExporterCollect:
			if attrsOf(s)[semconv.AttrGitHubExporterCollector].AsString() == semconv.AttrGitHubExporterCollectorDependabot {
				collects++
			}
		case semconv.SpanGitHubExporterCycle:
			if attrsOf(s)[semconv.AttrGitHubExporterCycleOutcome].AsString() == semconv.AttrGitHubExporterCycleOutcomePartial {
				partial++
			}
		}
	}
	if collects != 1 || partial != 1 {
		t.Errorf("dependabot collect spans = %d, partial cycles = %d, want 1 and 1", collects, partial)
	}
}
