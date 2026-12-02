//go:build integration

package integration

import (
	"fmt"
	"slices"
	"testing"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/exporter"
	sc "github.com/gjed/github-activity-exporter/internal/semconv"
)

var mergedByCases = []struct{ author, mergedBy bool }{
	{false, false},
	{false, true},
	{true, true},
}

// TestLiveCheck_PRMergedBy pushes github.pr.merged over OTLP with
// collection.pr_merged_by on and off, alone and with collection.pr_author:
// every case conforms, and only "on" carries github.pr.merged_by.
func TestLiveCheck_PRMergedBy(t *testing.T) {
	for _, c := range mergedByCases {
		t.Run(fmt.Sprintf("author_%v_merged_by_%v", c.author, c.mergedBy), func(t *testing.T) {
			out, err := runLiveCheck(t, func(t *testing.T, p *exporter.Provider) {
				runPRCycles(t, p.Meter(), collector.PRCollectorConfig{PRAuthor: c.author, PRMergedBy: c.mergedBy})
			})
			if err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
			stats, err := liveCheckStatistics(out)
			if err != nil {
				t.Fatal(err)
			}
			if stats.SeenRegistryMetrics[sc.MetricGitHubPrMerged] == 0 {
				t.Errorf("live-check did not see %s", sc.MetricGitHubPrMerged)
			}
			attrs := liveCheckAttributes(t, out)
			if got := attrs[sc.AttrGitHubPrMergedBy] > 0; got != c.mergedBy {
				t.Errorf("live-check saw %s = %v, want %v", sc.AttrGitHubPrMergedBy, got, c.mergedBy)
			}
			if got := attrs[sc.AttrGitHubPrAuthor] > 0; got != c.author {
				t.Errorf("live-check saw %s = %v, want %v", sc.AttrGitHubPrAuthor, got, c.author)
			}
		})
	}
}

// TestPrometheusLiveCheck_PRMergedBy checks /metrics with the setting on and
// off: live-check passes, the merger values are the GraphQL logins, and
// "off" exposes no github.pr.merged_by.
func TestPrometheusLiveCheck_PRMergedBy(t *testing.T) {
	for _, c := range mergedByCases {
		t.Run(fmt.Sprintf("author_%v_merged_by_%v", c.author, c.mergedBy), func(t *testing.T) {
			families := scrapePRCycles(t, collector.PRCollectorConfig{PRAuthor: c.author, PRMergedBy: c.mergedBy})
			f := families[sc.MetricGitHubPrMerged]
			if f == nil {
				t.Fatalf("%s not exposed", sc.MetricGitHubPrMerged)
			}
			var mergers []string
			for _, m := range f.GetMetric() {
				for _, l := range m.GetLabel() {
					if l.GetName() == sc.AttrGitHubPrMergedBy {
						mergers = append(mergers, l.GetValue())
					}
				}
			}
			slices.Sort(mergers)
			want := []string(nil)
			if c.mergedBy {
				want = []string{"bob", "github-actions"}
			}
			if !slices.Equal(mergers, want) {
				t.Errorf("%s: github.pr.merged_by values = %v, want %v", sc.MetricGitHubPrMerged, mergers, want)
			}
			if _, err := runPrometheusLiveCheck(t, families); err != nil {
				t.Fatalf("weaver registry live-check failed (schema violation): %v", err)
			}
		})
	}
}
