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

// checksSeries is the key of a github.pr.checks point; attributes encode
// sorted by key.
func checksSeries(checks, mergeable, label, state string) string {
	if label != "" {
		label = ",github.pr.label=" + label
	}
	return tgtRepo + "github.pr.checks_state=" + checks + label + ",github.pr.mergeable=" + mergeable + ",github.pr.state=" + state + ",github.repo=repo"
}

func checksNodes(now time.Time) []collector.ExportedPRNode {
	hour := time.Hour
	return []collector.ExportedPRNode{
		{Number: 1, State: "OPEN", CreatedAt: now.Add(-1 * hour), Labels: []string{"renovate"}, Mergeable: "MERGEABLE", ChecksState: "SUCCESS"},
		{Number: 2, State: "OPEN", CreatedAt: now.Add(-2 * hour), Labels: []string{"renovate"}, Mergeable: "CONFLICTING", ChecksState: "FAILURE"},
		{Number: 3, State: "OPEN", CreatedAt: now.Add(-3 * hour), Mergeable: "UNKNOWN", ChecksState: "PENDING"},
		{Number: 4, State: "OPEN", CreatedAt: now.Add(-4 * hour), Mergeable: "MERGEABLE", ChecksState: "ERROR"},
		{Number: 5, State: "OPEN", CreatedAt: now.Add(-5 * hour), Mergeable: "MERGEABLE", ChecksState: "EXPECTED"},
		{Number: 6, State: "OPEN", CreatedAt: now.Add(-6 * hour), Mergeable: "MERGEABLE"},
		{Number: 7, State: "OPEN", IsDraft: true, CreatedAt: now.Add(-7 * hour), Mergeable: "UNKNOWN"},
		{Number: 8, State: "OPEN", CreatedAt: now.Add(-8 * hour), ChecksState: "SOMETHING_NEW"},
		{Number: 9, State: "MERGED", CreatedAt: now.Add(-9 * hour), MergedAt: ptrTime(now.Add(-time.Minute)), ChecksState: "SUCCESS"},
	}
}

// Every checks state maps to its value, EXPECTED to pending, no rollup and
// an unknown state to none, each mergeable state to its value; points follow
// the state and label points of github.pr.count.
func TestPRCollector_Checks(t *testing.T) {
	now := time.Now()
	cfg := collector.PRCollectorConfig{LookbackDays: 30, PRChecks: true}
	rm := collectPRsWith(t, checksNodes(now), cfg, sinceAll(oneRepo, now.Add(-time.Hour)), now)

	assertSeries(t, rm, semconv.MetricGitHubPrChecks, map[string]int64{
		checksSeries("success", "mergeable", "", "open"):           1,
		checksSeries("success", "mergeable", "renovate", "open"):   1,
		checksSeries("failure", "conflicting", "", "open"):         1,
		checksSeries("failure", "conflicting", "renovate", "open"): 1,
		checksSeries("pending", "unknown", "", "open"):             1,
		checksSeries("error", "mergeable", "", "open"):             1,
		checksSeries("pending", "mergeable", "", "open"):           1,
		checksSeries("none", "mergeable", "", "open"):              1,
		checksSeries("none", "unknown", "", "draft"):               1,
		checksSeries("none", "unknown", "", "open"):                1,
	})
}

// The setting is independent of the author: github.pr.author does not split
// the gauge.
func TestPRCollector_ChecksIgnoresAuthor(t *testing.T) {
	now := time.Now()
	since := sinceAll(oneRepo, now.Add(-time.Hour))
	nodes := checksNodes(now)
	nodes[0].Author = "alice"
	base := collectPRsWith(t, nodes, collector.PRCollectorConfig{LookbackDays: 30, PRChecks: true}, since, now)
	withAuthor := collectPRsWith(t, nodes, collector.PRCollectorConfig{LookbackDays: 30, PRChecks: true, PRAuthor: true}, since, now)
	assertSeries(t, withAuthor, semconv.MetricGitHubPrChecks, intSeries(t, base, semconv.MetricGitHubPrChecks))
}

// The open scan with checks pages 25 PRs per request and the event scan keeps
// 100; every PR is counted.
func TestPRCollector_ChecksPageSize(t *testing.T) {
	now := time.Now()
	var nodes []collector.ExportedPRNode
	for i := range 60 {
		nodes = append(nodes, collector.ExportedPRNode{
			Number: i + 1, State: "OPEN", CreatedAt: now.Add(-time.Duration(i+1) * time.Minute),
			Mergeable: "MERGEABLE", ChecksState: "SUCCESS",
		})
	}
	gql := collector.NewFixturePRClient(nodes)
	mp, reader := newTestMeterProvider()
	coll, err := collector.NewPRCollector(gql, config.PRFilters{}, collector.PRCollectorConfig{LookbackDays: 30, PRChecks: true}, mp.Meter("test"), nil)
	if err != nil {
		t.Fatalf("NewPRCollector: %v", err)
	}
	result, err := coll.Collect(context.Background(), "tgt", oneRepo, sinceAll(oneRepo, now.Add(-time.Hour)), now)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, err := mp.Meter("test").RegisterCallback(coll.ObservableRegistration(result), coll.ObservableInstruments()...); err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}

	var open, events []string
	for _, r := range gql.Requests() {
		got := fmt.Sprintf("checks=%v first=%d", r.Checks, r.First)
		if r.OrderBy == "CREATED_AT" {
			open = append(open, got)
		} else {
			events = append(events, got)
		}
	}
	if fmt.Sprint(open) != "[checks=true first=25 checks=true first=25 checks=true first=25]" {
		t.Errorf("open scan requests = %v, want 3 of 25 with checks", open)
	}
	if fmt.Sprint(events) != "[checks=false first=100]" {
		t.Errorf("event scan requests = %v, want 1 of 100 without checks", events)
	}
	assertSeries(t, collectMetrics(t, reader), semconv.MetricGitHubPrChecks, map[string]int64{
		checksSeries("success", "mergeable", "", "open"): 60,
	})
}

// With collection.pr_checks off, the open scan sends the plain query and the
// series of every metric but github.pr.checks are those of the setting on.
func TestPRCollector_ChecksOffSeriesUnchanged(t *testing.T) {
	now := time.Now()
	since := sinceAll(oneRepo, now.Add(-time.Hour))
	nodes := checksNodes(now)

	gql := collector.NewFixturePRClient(nodes)
	mp, reader := newTestMeterProvider()
	coll, err := collector.NewPRCollector(gql, config.PRFilters{}, collector.PRCollectorConfig{LookbackDays: 30}, mp.Meter("test"), nil)
	if err != nil {
		t.Fatalf("NewPRCollector: %v", err)
	}
	result, err := coll.Collect(context.Background(), "tgt", oneRepo, since, now)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, err := mp.Meter("test").RegisterCallback(coll.ObservableRegistration(result), coll.ObservableInstruments()...); err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}
	for _, r := range gql.Requests() {
		if r.Checks || r.First != 100 {
			t.Errorf("request %+v, want the plain query of 100", r)
		}
	}
	off := collectMetrics(t, reader)
	on := collectPRsWith(t, nodes, collector.PRCollectorConfig{LookbackDays: 30, PRChecks: true}, since, now)

	assertSeries(t, off, semconv.MetricGitHubPrChecks, map[string]int64{})
	for _, name := range []string{
		semconv.MetricGitHubPrCount, semconv.MetricGitHubPrReviewStatus, semconv.MetricGitHubPrOpenByAge,
		semconv.MetricGitHubPrCreated, semconv.MetricGitHubPrMerged, semconv.MetricGitHubPrClosed, semconv.MetricGitHubPrAutomerged,
	} {
		assertSeries(t, off, name, intSeries(t, on, name))
	}
}
