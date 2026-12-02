package collector_test

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

const (
	aliceBobRepo = tgtRepo + "github.pr.author=alice,github.pr.merged_by=bob,github.repo=repo"
	renoBobRepo  = tgtRepo + "github.pr.author=renovate,github.pr.merged_by=bob,github.repo=repo"
	renoGhaRepo  = tgtRepo + "github.pr.author=renovate,github.pr.merged_by=github-actions,github.repo=repo"
	bobRepo      = tgtRepo + "github.pr.merged_by=bob,github.repo=repo"
	ghaRepo      = tgtRepo + "github.pr.merged_by=github-actions,github.repo=repo"
)

// mergerNodes: four PRs merged in the window by bob, bob, nobody (the merger
// account was deleted) and a bot, one merged before it, one open and one
// closed.
func mergerNodes(now time.Time) []collector.ExportedPRNode {
	in := now.Add(-30 * time.Minute)
	before := now.Add(-3 * time.Hour)
	return []collector.ExportedPRNode{
		{Number: 1, State: "MERGED", CreatedAt: before, MergedAt: &in, Author: "alice", MergedBy: "bob"},
		{Number: 2, State: "MERGED", CreatedAt: before, MergedAt: &in, Author: "renovate", AuthorIsBot: true, MergedBy: "bob"},
		{Number: 3, State: "MERGED", CreatedAt: before, MergedAt: &in, Author: "alice"},
		{Number: 4, State: "MERGED", CreatedAt: before, MergedAt: &in, Author: "renovate", AuthorIsBot: true, MergedBy: "github-actions"},
		{Number: 5, State: "MERGED", CreatedAt: before, MergedAt: &before, Author: "alice", MergedBy: "carol"},
		{Number: 6, State: "OPEN", CreatedAt: in, Author: "alice"},
		{Number: 7, State: "CLOSED", CreatedAt: before, ClosedAt: &in},
	}
}

// mergerCycles runs the collector over three cycles on one fixture and
// returns github.pr.merged and github.pr.automerged after each. Cycle 1 has
// the merges of mergerNodes, cycle 2 nothing new, cycle 3 a merge by bob.
func mergerCycles(t *testing.T, author, mergedBy bool) (merged, automerged [3]map[string]int64) {
	t.Helper()
	now := time.Now()
	gql := collector.NewFixturePRClient(mergerNodes(now))
	mp, reader := newTestMeterProvider()
	cfg := collector.PRCollectorConfig{LookbackDays: 30, PRAuthor: author, PRMergedBy: mergedBy}
	coll, err := collector.NewPRCollector(gql, config.PRFilters{}, cfg, mp.Meter("test"), nil)
	if err != nil {
		t.Fatalf("NewPRCollector: %v", err)
	}
	last := now.Add(-time.Hour)
	for i := range 3 {
		until := now.Add(time.Duration(i) * time.Minute)
		if i == 2 {
			at := until.Add(-30 * time.Second)
			gql.Nodes = append(gql.Nodes, collector.ExportedPRNode{
				Number: 8, State: "MERGED", CreatedAt: until.Add(-time.Hour), MergedAt: &at, Author: "alice", MergedBy: "bob",
			})
		}
		if _, err := coll.Collect(context.Background(), "tgt", oneRepo, sinceAll(oneRepo, last), until); err != nil {
			t.Fatalf("Collect: %v", err)
		}
		last = until
		rm := collectMetrics(t, reader)
		merged[i] = intSeries(t, rm, semconv.MetricGitHubPrMerged)
		automerged[i] = intSeries(t, rm, semconv.MetricGitHubPrAutomerged)
	}
	return merged, automerged
}

func assertMap(t *testing.T, name string, got, want map[string]int64) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

// With the setting on and no author, github.pr.merged is split by merger. A
// merger's series is created at zero in the cycle of its first merge, which
// is added in the next cycle, so increase() sees it; a PR whose merger
// account was deleted stays on the series without it.
func TestPRCollector_MergedByOnly(t *testing.T) {
	merged, automerged := mergerCycles(t, false, true)
	assertMap(t, "merged 1", merged[0], map[string]int64{bobRepo: 0, ghaRepo: 0, noneRepo: 1})
	assertMap(t, "merged 2", merged[1], map[string]int64{bobRepo: 2, ghaRepo: 1, noneRepo: 1})
	assertMap(t, "merged 3", merged[2], map[string]int64{bobRepo: 3, ghaRepo: 1, noneRepo: 1})
	// github.pr.automerged never carries the merger.
	assertMap(t, "automerged", automerged[0], map[string]int64{noneRepo: 4})
}

// With both settings on, github.pr.merged carries the author and the merger;
// the series that exist with only the author stay, and every PR is counted
// once across them.
func TestPRCollector_MergedByAndAuthor(t *testing.T) {
	merged, automerged := mergerCycles(t, true, true)
	assertMap(t, "merged 1", merged[0], map[string]int64{
		aliceBobRepo: 0, renoBobRepo: 0, renoGhaRepo: 0,
		aliceRepo: 1, renoRepo: 0, noneRepo: 0,
	})
	assertMap(t, "merged 2", merged[1], map[string]int64{
		aliceBobRepo: 1, renoBobRepo: 1, renoGhaRepo: 1,
		aliceRepo: 1, renoRepo: 0, noneRepo: 0,
	})
	assertMap(t, "merged 3", merged[2], map[string]int64{
		aliceBobRepo: 2, renoBobRepo: 1, renoGhaRepo: 1,
		aliceRepo: 1, renoRepo: 0, noneRepo: 0,
	})
	assertMap(t, "automerged", automerged[0], map[string]int64{aliceRepo: 2, renoRepo: 2, noneRepo: 0})
}

// With the merger off the series are those of the author setting alone, or
// of neither.
func TestPRCollector_MergedByOff(t *testing.T) {
	merged, automerged := mergerCycles(t, true, false)
	assertMap(t, "merged", merged[0], map[string]int64{aliceRepo: 2, renoRepo: 2, noneRepo: 0})
	assertMap(t, "automerged", automerged[0], map[string]int64{aliceRepo: 2, renoRepo: 2, noneRepo: 0})
	assertMap(t, "merged 3", merged[2], map[string]int64{aliceRepo: 3, renoRepo: 2, noneRepo: 0})

	merged, automerged = mergerCycles(t, false, false)
	assertMap(t, "merged", merged[0], map[string]int64{noneRepo: 4})
	assertMap(t, "automerged", automerged[0], map[string]int64{noneRepo: 4})
	assertMap(t, "merged 3", merged[2], map[string]int64{noneRepo: 5})
}

// A repo's first cycle records no events: with the setting on, the series
// without a merger exist at zero and no merger series is created.
func TestPRCollector_MergedByFirstCycle(t *testing.T) {
	now := time.Now()
	cfg := collector.PRCollectorConfig{LookbackDays: 30, PRAuthor: true, PRMergedBy: true}
	rm := collectPRsWith(t, mergerNodes(now), cfg, nil, now)
	assertMap(t, "merged", intSeries(t, rm, semconv.MetricGitHubPrMerged),
		map[string]int64{aliceRepo: 0, noneRepo: 0})
}
