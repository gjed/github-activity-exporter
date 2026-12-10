package collector_test

import (
	"testing"
	"time"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

const (
	ageRepoPrefix = tgtRepo + "github.pr.age_bucket="
	ageRepoSuffix = "," + orgRepo
)

// ageSeries is the key of a github.pr.age_bucket point; attributes encode
// sorted by key, so the bucket comes before the label and the state.
func ageSeries(bucket, label, state string) string {
	if label != "" {
		label = ",github.pr.label=" + label
	}
	return ageRepoPrefix + bucket + label + ",github.pr.state=" + state + ageRepoSuffix
}

func ageNodes(now time.Time) []collector.ExportedPRNode {
	day := 24 * time.Hour
	return []collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-2 * time.Hour), Labels: []string{"renovate"}},
		{Number: 2, State: "OPEN", CreatedAt: now.Add(-3 * day), Labels: []string{"renovate", "automerge"}},
		{Number: 3, State: "OPEN", IsDraft: true, CreatedAt: now.Add(-3 * day), Labels: []string{"renovate"}},
		{Number: 4, State: "OPEN", CreatedAt: now.Add(-100 * day)},
		{Number: 5, State: "OPEN", CreatedAt: now.Add(-100 * day), Author: "alice"},
		{Number: 6, State: "MERGED", CreatedAt: now.Add(-100 * day), MergedAt: ptrTime(now.Add(-time.Minute))},
		{Number: 7, State: "CLOSED", CreatedAt: now.Add(-40 * day), ClosedAt: ptrTime(now.Add(-time.Minute))},
	}
}

// Open PRs are counted per age bucket with the state and label points of
// vcs.change.count; closed and merged PRs and empty buckets have no point.
func TestPRCollector_AgeBucket(t *testing.T) {
	now := time.Now()
	rm := collectPRs(t, ageNodes(now), false, sinceAll(oneRepo, now.Add(-time.Hour)), now)

	assertSeries(t, rm, semconv.MetricGitHubPrOpenByAge, map[string]int64{
		ageSeries("<1d", "", "open"):           1,
		ageSeries("<1d", "renovate", "open"):   1,
		ageSeries("1-7d", "", "open"):          1,
		ageSeries("1-7d", "renovate", "open"):  1,
		ageSeries("1-7d", "automerge", "open"): 1,
		ageSeries("1-7d", "", "draft"):         1,
		ageSeries("1-7d", "renovate", "draft"): 1,
		ageSeries("90d+", "", "open"):          2,
	})
}

// The gauge is split by state and label only: github.pr.author leaves its
// series as they are, and the series of vcs.change.count are unchanged.
func TestPRCollector_AgeBucketIgnoresAuthor(t *testing.T) {
	now := time.Now()
	since := sinceAll(oneRepo, now.Add(-time.Hour))
	off := collectPRs(t, ageNodes(now), false, since, now)
	on := collectPRs(t, ageNodes(now), true, since, now)

	assertSeries(t, on, semconv.MetricGitHubPrOpenByAge, intSeries(t, off, semconv.MetricGitHubPrOpenByAge))
	assertSeries(t, off, semconv.MetricVCSChangeCount, map[string]int64{
		tgtRepo + "vcs.change.state=open," + orgRepo + "," + repoURL:                           4,
		tgtRepo + "github.pr.label=renovate,vcs.change.state=open," + orgRepo + "," + repoURL:  2,
		tgtRepo + "github.pr.label=automerge,vcs.change.state=open," + orgRepo + "," + repoURL: 1,
		tgtRepo + "vcs.change.state=wip," + orgRepo + "," + repoURL:                            1,
		tgtRepo + "github.pr.label=renovate,vcs.change.state=wip," + orgRepo + "," + repoURL:   1,
	})
}
