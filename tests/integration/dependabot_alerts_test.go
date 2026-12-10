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
	"github.com/gjed/github-activity-exporter/internal/discovery"
	"github.com/gjed/github-activity-exporter/internal/exporter"
	sc "github.com/gjed/github-activity-exporter/internal/semconv"
)

type alertRepoSource []discovery.Repo

func (s alertRepoSource) Repos(context.Context) ([]discovery.Repo, error) { return s, nil }

// runAlertCycle runs one collection cycle of a target with a PR collector
// and, when on, the Dependabot alert collector, as main builds them: with the
// setting off the collector does not exist. The repos have alerts in every
// severity, scope and ecosystem of the registry, a repo has alerts disabled
// and one is refused to the credential.
func runAlertCycle(t *testing.T, meter metric.Meter, on bool) {
	t.Helper()
	now := time.Now()
	day := 24 * time.Hour

	var alerts []collector.ExportedAlert
	for i, eco := range sc.AttrGitHubDependabotAlertEcosystemValues() {
		sev := []string{"CRITICAL", "HIGH", "MODERATE", "LOW"}[i%4]
		scope := []string{"RUNTIME", "DEVELOPMENT"}[i%2]
		alerts = append(alerts, collector.ExportedAlert{Severity: sev, Ecosystem: strings.ToUpper(eco), Scope: scope, CreatedAt: now.Add(-time.Duration(i+1) * day)})
	}
	alertClient := &collector.FixtureAlertClient{
		Repos: map[string]collector.FixtureAlertRepo{
			"repo":   {Alerts: alerts},
			"clean":  {},
			"off":    {Disabled: true},
			"denied": {Alerts: alerts[:1]},
		},
		AliasErrors: map[string]string{"denied": "FORBIDDEN"},
	}
	repos := alertRepoSource{
		{Owner: "acme", Name: "repo", FullName: "acme/repo"},
		{Owner: "acme", Name: "clean", FullName: "acme/clean"},
		{Owner: "acme", Name: "off", FullName: "acme/off"},
		{Owner: "acme", Name: "denied", FullName: "acme/denied"},
	}

	pr, err := collector.NewPRCollector(collector.NewFixturePRClient([]collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-time.Hour)},
	}), config.PRFilters{}, collector.PRCollectorConfig{LookbackDays: 30}, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	colls := collector.RunnerCollectors{PR: pr}
	if on {
		if colls.Dependabot, err = collector.NewDependabotCollector(alertClient, meter, nil); err != nil {
			t.Fatal(err)
		}
	}
	r, err := collector.NewRunner(config.Target{Name: "acme"}, repos, colls, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.RunOnce(context.Background())
}

var dependabotMetrics = []string{sc.MetricGitHubDependabotAlertCount, sc.MetricGitHubDependabotAlertAge, sc.MetricGitHubDependabotAlertsEnabled}

var dependabotAttributes = []string{sc.AttrGitHubDependabotAlertSeverity, sc.AttrGitHubDependabotAlertEcosystem, sc.AttrGitHubDependabotAlertScope}

// TestLiveCheck_DependabotAlerts pushes the github.dependabot.* gauges over
// OTLP with collection.dependabot_alerts on and off: both conform to the
// registry, and with it off no github.dependabot.* metric or attribute exists.
func TestLiveCheck_DependabotAlerts(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("dependabot_alerts=%v", on), func(t *testing.T) {
			out, err := runLiveCheck(t, func(t *testing.T, p *exporter.Provider) {
				runAlertCycle(t, p.Meter(), on)
			})
			if err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
			stats, err := liveCheckStatistics(out)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range dependabotMetrics {
				if got := stats.SeenRegistryMetrics[m] > 0; got != on {
					t.Errorf("live-check saw %s = %v, want %v", m, got, on)
				}
			}
			attrs := liveCheckAttributes(t, out)
			for _, a := range dependabotAttributes {
				if got := attrs[a] > 0; got != on {
					t.Errorf("live-check saw %s = %v, want %v", a, got, on)
				}
			}
			for name := range stats.SeenNonRegistryMetrics {
				if strings.HasPrefix(name, "github.dependabot.") {
					t.Errorf("live-check saw %s, which the registry does not declare", name)
				}
			}
		})
	}
}

// TestPrometheusLiveCheck_DependabotAlerts checks /metrics with the setting on
// and off: live-check passes, every enum value of the fixture shows up, and
// off exposes no github.dependabot.* family.
func TestPrometheusLiveCheck_DependabotAlerts(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("dependabot_alerts=%v", on), func(t *testing.T) {
			families := scrapeWith(t, func(t *testing.T, m metric.Meter) {
				runAlertCycle(t, m, on)
			})
			for name := range families {
				if !on && strings.HasPrefix(name, "github.dependabot.") {
					t.Errorf("%s exposed with the setting off", name)
				}
			}
			for _, m := range dependabotMetrics {
				if got := families[m] != nil; got != on {
					t.Errorf("%s exposed = %v, want %v", m, got, on)
				}
			}
			if on {
				for attr, want := range map[string][]string{
					sc.AttrGitHubDependabotAlertSeverity:  sc.AttrGitHubDependabotAlertSeverityValues(),
					sc.AttrGitHubDependabotAlertEcosystem: sc.AttrGitHubDependabotAlertEcosystemValues(),
					sc.AttrGitHubDependabotAlertScope:     sc.AttrGitHubDependabotAlertScopeValues(),
				} {
					got := labelValues(families[sc.MetricGitHubDependabotAlertCount], attr)
					for _, v := range want {
						if !got[v] {
							t.Errorf("%s lacks %s=%q: %v", sc.MetricGitHubDependabotAlertCount, attr, v, got)
						}
					}
				}
				enabled := map[string]float64{}
				for _, m := range families[sc.MetricGitHubDependabotAlertsEnabled].GetMetric() {
					for _, l := range m.GetLabel() {
						if l.GetName() == sc.AttrVCSRepositoryName {
							enabled[l.GetValue()] = m.GetGauge().GetValue()
						}
					}
				}
				if fmt.Sprint(enabled) != "map[clean:1 denied:0 off:0 repo:1]" {
					t.Errorf("%s by repo = %v", sc.MetricGitHubDependabotAlertsEnabled, enabled)
				}
			}
			if _, err := runPrometheusLiveCheck(t, families); err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
		})
	}
}
