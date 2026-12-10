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

// runRepoMetadataCycle runs one collection cycle of a target with a PR
// collector and, when on, the repo metadata collector, as main builds them:
// with the setting off the collector does not exist. The repos cover every
// visibility, the archived and template flags, a repo with no language and
// one with more than 10.
func runRepoMetadataCycle(t *testing.T, meter metric.Meter, on bool) {
	t.Helper()
	var many []collector.FixtureLanguage
	for i := range 12 {
		many = append(many, collector.FixtureLanguage{Name: fmt.Sprintf("Lang%02d", i), Size: int64(5000 - i*100)})
	}
	client := &collector.FixtureRepoMetadataClient{Repos: map[string]collector.FixtureRepoMetadata{
		"public":   {Stars: 40, Forks: 3, Watchers: 2, DiskUsageKB: 2048, Visibility: "PUBLIC", Languages: many},
		"private":  {Stars: 1, Visibility: "PRIVATE", DiskUsageKB: 10, Languages: []collector.FixtureLanguage{{Name: "Go", Size: 900}}},
		"internal": {Visibility: "INTERNAL", Archived: true, Template: true},
		"unsized":  {Stars: 5, Visibility: "PUBLIC", NullDiskUsage: true, NullLanguages: true},
	}}
	repos := alertRepoSource{
		{Owner: "acme", Name: "public", FullName: "acme/public"},
		{Owner: "acme", Name: "private", FullName: "acme/private"},
		{Owner: "acme", Name: "internal", FullName: "acme/internal"},
		{Owner: "acme", Name: "unsized", FullName: "acme/unsized"},
	}

	now := time.Now()
	pr, err := collector.NewPRCollector(collector.NewFixturePRClient([]collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-time.Hour)},
	}), config.PRFilters{}, collector.PRCollectorConfig{LookbackDays: 30}, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	colls := collector.RunnerCollectors{PR: pr}
	if on {
		if colls.RepoMetadata, err = collector.NewRepoMetadataCollector(client, meter, nil); err != nil {
			t.Fatal(err)
		}
	}
	r, err := collector.NewRunner(config.Target{Name: "acme"}, repos, colls, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.RunOnce(context.Background())
}

var repoMetadataMetrics = []string{
	sc.MetricGitHubRepoStars, sc.MetricGitHubRepoForks, sc.MetricGitHubRepoWatchers,
	sc.MetricGitHubRepoDiskUsage, sc.MetricGitHubRepoLanguageSize, sc.MetricGitHubRepoInfo,
}

var repoMetadataAttributes = []string{
	sc.AttrGitHubRepoLanguage, sc.AttrGitHubRepoVisibility, sc.AttrGitHubRepoArchived, sc.AttrGitHubRepoTemplate,
}

// TestLiveCheck_RepoMetadata pushes the github.repo.* gauges over OTLP with
// collection.repo_metadata on and off: both conform to the registry, and with
// it off no github.repo.* metric or attribute exists.
func TestLiveCheck_RepoMetadata(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("repo_metadata=%v", on), func(t *testing.T) {
			out, err := runLiveCheck(t, func(t *testing.T, p *exporter.Provider) {
				runRepoMetadataCycle(t, p.Meter(), on)
			})
			if err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
			stats, err := liveCheckStatistics(out)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range repoMetadataMetrics {
				if got := stats.SeenRegistryMetrics[m] > 0; got != on {
					t.Errorf("live-check saw %s = %v, want %v", m, got, on)
				}
			}
			attrs := liveCheckAttributes(t, out)
			for _, a := range repoMetadataAttributes {
				if got := attrs[a] > 0; got != on {
					t.Errorf("live-check saw %s = %v, want %v", a, got, on)
				}
			}
			for name := range stats.SeenNonRegistryMetrics {
				if strings.HasPrefix(name, "github.repo.") {
					t.Errorf("live-check saw %s, which the registry does not declare", name)
				}
			}
		})
	}
}

// TestPrometheusLiveCheck_RepoMetadata checks /metrics with the setting on
// and off: live-check passes, every visibility shows up with the flags and
// the languages are the 10 largest, and off exposes no github.repo.* family.
func TestPrometheusLiveCheck_RepoMetadata(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("repo_metadata=%v", on), func(t *testing.T) {
			families := scrapeWith(t, func(t *testing.T, m metric.Meter) {
				runRepoMetadataCycle(t, m, on)
			})
			for name := range families {
				if !on && strings.HasPrefix(name, "github.repo.") {
					t.Errorf("%s exposed with the setting off", name)
				}
			}
			for _, m := range repoMetadataMetrics {
				if got := families[m] != nil; got != on {
					t.Errorf("%s exposed = %v, want %v", m, got, on)
				}
			}
			if on {
				visibility := labelValues(families[sc.MetricGitHubRepoInfo], sc.AttrGitHubRepoVisibility)
				for _, v := range sc.AttrGitHubRepoVisibilityValues() {
					if !visibility[v] {
						t.Errorf("%s lacks %s=%q: %v", sc.MetricGitHubRepoInfo, sc.AttrGitHubRepoVisibility, v, visibility)
					}
				}
				for _, attr := range []string{sc.AttrGitHubRepoArchived, sc.AttrGitHubRepoTemplate} {
					got := labelValues(families[sc.MetricGitHubRepoInfo], attr)
					if !got["true"] || !got["false"] {
						t.Errorf("%s lacks both values of %s: %v", sc.MetricGitHubRepoInfo, attr, got)
					}
				}
				if got := len(labelValues(families[sc.MetricGitHubRepoLanguageSize], sc.AttrGitHubRepoLanguage)); got != 11 {
					t.Errorf("languages exposed = %d, want the 10 largest of one repo and Go", got)
				}
				if got := len(families[sc.MetricGitHubRepoStars].GetMetric()); got != 4 {
					t.Errorf("%s series = %d, want one per repo", sc.MetricGitHubRepoStars, got)
				}
				if got := len(families[sc.MetricGitHubRepoDiskUsage].GetMetric()); got != 3 {
					t.Errorf("%s series = %d, want the 3 repos with a disk usage", sc.MetricGitHubRepoDiskUsage, got)
				}
			}
			if _, err := runPrometheusLiveCheck(t, families); err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
		})
	}
}
