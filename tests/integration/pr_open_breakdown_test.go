//go:build integration

package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"go.opentelemetry.io/otel/metric"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	"github.com/gjed/github-activity-exporter/internal/exporter"
	sc "github.com/gjed/github-activity-exporter/internal/semconv"
)

// runOpenCycle runs one PR collection cycle on open PRs of several ages,
// labels, states, checks and mergeability, and registers the observable
// callback so the gauges are exported.
func runOpenCycle(t *testing.T, meter metric.Meter, cfg collector.PRCollectorConfig) {
	t.Helper()
	cfg.LookbackDays = 30
	now := time.Now()
	day := 24 * time.Hour
	gql := collector.NewFixturePRClient([]collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-time.Hour), Labels: []string{"renovate"}, Author: "renovate", AuthorIsBot: true, Mergeable: "MERGEABLE", ChecksState: "SUCCESS"},
		{Number: 2, State: "OPEN", CreatedAt: now.Add(-3 * day), Labels: []string{"renovate", "automerge"}, Mergeable: "CONFLICTING", ChecksState: "FAILURE"},
		{Number: 3, State: "OPEN", IsDraft: true, CreatedAt: now.Add(-40 * day), Mergeable: "UNKNOWN", ChecksState: "PENDING"},
		{Number: 4, State: "OPEN", CreatedAt: now.Add(-120 * day), Mergeable: "MERGEABLE"},
		{Number: 5, State: "OPEN", CreatedAt: now.Add(-10 * day), Mergeable: "MERGEABLE", ChecksState: "ERROR"},
	})
	pr, err := collector.NewPRCollector(gql, config.PRFilters{}, cfg, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	repos := []discovery.Repo{{Owner: "acme", Name: "repo", FullName: "acme/repo"}}
	result, err := pr.Collect(context.Background(), "acme", repos, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := meter.RegisterCallback(pr.ObservableRegistration(result), pr.ObservableInstruments()...); err != nil {
		t.Fatal(err)
	}
}

// TestLiveCheck_PROpenBreakdown pushes github.pr.open.by_age, and
// github.pr.checks with collection.pr_checks on, over OTLP: every case
// conforms, github.pr.open.by_age is always there, and the checks gauge and its
// attributes only with the setting on.
func TestLiveCheck_PROpenBreakdown(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("pr_checks=%v", on), func(t *testing.T) {
			out, err := runLiveCheck(t, func(t *testing.T, p *exporter.Provider) {
				runOpenCycle(t, p.Meter(), collector.PRCollectorConfig{PRChecks: on})
			})
			if err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
			stats, err := liveCheckStatistics(out)
			if err != nil {
				t.Fatal(err)
			}
			if stats.SeenRegistryMetrics[sc.MetricGitHubPrOpenByAge] == 0 {
				t.Errorf("live-check did not see %s", sc.MetricGitHubPrOpenByAge)
			}
			if got := stats.SeenRegistryMetrics[sc.MetricGitHubPrChecks] > 0; got != on {
				t.Errorf("live-check saw %s = %v, want %v", sc.MetricGitHubPrChecks, got, on)
			}
			attrs := liveCheckAttributes(t, out)
			if attrs[sc.AttrGitHubPrAgeBucket] == 0 {
				t.Errorf("live-check did not see %s", sc.AttrGitHubPrAgeBucket)
			}
			for _, a := range []string{sc.AttrGitHubPrChecksState, sc.AttrGitHubPrMergeable} {
				if got := attrs[a] > 0; got != on {
					t.Errorf("live-check saw %s = %v, want %v", a, got, on)
				}
			}
		})
	}
}

// labelValues returns the values of label in every sample of family.
func labelValues(f *dto.MetricFamily, label string) map[string]bool {
	out := map[string]bool{}
	for _, m := range f.GetMetric() {
		for _, l := range m.GetLabel() {
			if l.GetName() == label {
				out[l.GetValue()] = true
			}
		}
	}
	return out
}

// TestPrometheusLiveCheck_PROpenBreakdown checks /metrics with the setting
// on and off: live-check passes, the bucket values are the fixed ones, and
// "off" exposes no github.pr.checks.
func TestPrometheusLiveCheck_PROpenBreakdown(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("pr_checks=%v", on), func(t *testing.T) {
			families := scrapeWith(t, func(t *testing.T, m metric.Meter) {
				runOpenCycle(t, m, collector.PRCollectorConfig{PRChecks: on})
			})
			buckets := labelValues(families[sc.MetricGitHubPrOpenByAge], sc.AttrGitHubPrAgeBucket)
			for _, b := range []string{"<1d", "1-7d", "7-30d", "30-90d", "90d+"} {
				if !buckets[b] {
					t.Errorf("%s lacks bucket %q: %v", sc.MetricGitHubPrOpenByAge, b, buckets)
				}
			}
			count := families[sc.MetricVCSChangeCount]
			for attr, want := range map[string][]string{
				sc.AttrVCSChangeState:       {sc.AttrVCSChangeStateOpen, sc.AttrVCSChangeStateWip},
				sc.AttrVCSOwnerName:         {"acme"},
				sc.AttrVCSRepositoryName:    {"repo"},
				sc.AttrVCSRepositoryURLFull: {"https://github.com/acme/repo"},
			} {
				got := labelValues(count, attr)
				if len(got) != len(want) {
					t.Errorf("%s %s = %v, want %v", sc.MetricVCSChangeCount, attr, got, want)
				}
				for _, v := range want {
					if !got[v] {
						t.Errorf("%s lacks %s=%q: %v", sc.MetricVCSChangeCount, attr, v, got)
					}
				}
			}
			if got := labelValues(count, sc.AttrGitHubPrState); len(got) != 0 {
				t.Errorf("%s carries %s: %v", sc.MetricVCSChangeCount, sc.AttrGitHubPrState, got)
			}
			for _, m := range count.GetMetric() {
				var pairs []string
				for _, l := range m.GetLabel() {
					pairs = append(pairs, fmt.Sprintf("%s=%q", l.GetName(), l.GetValue()))
				}
				t.Logf("/metrics: %s{%s} %v", sc.MetricVCSChangeCount, strings.Join(pairs, ","), m.GetGauge().GetValue())
			}
			f := families[sc.MetricGitHubPrChecks]
			if (f != nil) != on {
				t.Fatalf("%s exposed = %v, want %v", sc.MetricGitHubPrChecks, f != nil, on)
			}
			if on {
				got := labelValues(f, sc.AttrGitHubPrChecksState)
				for _, v := range []string{"success", "failure", "pending", "error", "none"} {
					if !got[v] {
						t.Errorf("%s lacks %s=%q: %v", sc.MetricGitHubPrChecks, sc.AttrGitHubPrChecksState, v, got)
					}
				}
			}
			if _, err := runPrometheusLiveCheck(t, families); err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
		})
	}
}
