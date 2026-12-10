package collector_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// The Runner drives the repo metadata collector with the others: it exports
// its gauges, counts a failed repo as a GraphQL error and marks the cycle
// partial, and records a collect span with the repo_metadata collector value.
func TestRunner_RepoMetadataCollector(t *testing.T) {
	ok := collector.FixtureRepoMetadata{Stars: 5, Visibility: "PUBLIC"}
	client := &collector.FixtureRepoMetadataClient{
		Repos:       map[string]collector.FixtureRepoMetadata{"a": ok, "broken": ok},
		AliasErrors: map[string]string{"broken": "INTERNAL"},
	}
	tp, rec := newRecorder(t)
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	coll, err := collector.NewRepoMetadataCollector(client, meter, nil, collector.WithTracer(tp.Tracer("test")))
	if err != nil {
		t.Fatalf("NewRepoMetadataCollector: %v", err)
	}
	self := &fakeSelfMetrics{}
	r, err := collector.NewRunner(config.Target{Name: "tgt"}, staticRepoSource{repos: alertRepos("a", "broken")},
		collector.RunnerCollectors{RepoMetadata: coll}, meter, nil,
		collector.WithSelfMetrics(self), collector.WithCycleTracer(tp.Tracer("test")))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r.RunOnce(context.Background())

	assertSeries(t, collectMetrics(t, reader), semconv.MetricGitHubRepoStars, map[string]int64{repoMetaBase("a"): 5})
	if want := fmt.Sprint([]string{semconv.AttrGitHubApiEndpointGraphQL}); fmt.Sprint(self.apiErrors) != want {
		t.Errorf("api errors = %v, want %v", self.apiErrors, want)
	}

	var collects, partial int
	for _, s := range rec.Ended() {
		switch s.Name() {
		case semconv.SpanGitHubExporterCollect:
			if attrsOf(s)[semconv.AttrGitHubExporterCollector].AsString() == semconv.AttrGitHubExporterCollectorRepoMetadata {
				collects++
			}
		case semconv.SpanGitHubExporterCycle:
			if attrsOf(s)[semconv.AttrGitHubExporterCycleOutcome].AsString() == semconv.AttrGitHubExporterCycleOutcomePartial {
				partial++
			}
		}
	}
	if collects != 1 || partial != 1 {
		t.Errorf("repo_metadata collect spans = %d, partial cycles = %d, want 1 and 1", collects, partial)
	}
}

// changingRepoSource lists the repos of the current cycle.
type changingRepoSource struct {
	mu    sync.Mutex
	repos []discovery.Repo
}

func (s *changingRepoSource) set(repos []discovery.Repo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repos = repos
}

func (s *changingRepoSource) Repos(context.Context) ([]discovery.Repo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repos, nil
}

// Every cycle reads every repo again, so a value that changed is exported at
// the next cycle, and a repo that leaves discovery has no series from then on.
func TestRunner_RepoMetadataRefreshesEveryCycle(t *testing.T) {
	client := &collector.FixtureRepoMetadataClient{Repos: map[string]collector.FixtureRepoMetadata{
		"a": {Stars: 1, Visibility: "PUBLIC"},
		"b": {Stars: 7, Visibility: "PUBLIC"},
	}}
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	coll, err := collector.NewRepoMetadataCollector(client, meter, nil)
	if err != nil {
		t.Fatal(err)
	}
	source := &changingRepoSource{}
	source.set(alertRepos("a", "b"))
	r, err := collector.NewRunner(config.Target{Name: "tgt"}, source, collector.RunnerCollectors{RepoMetadata: coll}, meter, nil)
	if err != nil {
		t.Fatal(err)
	}

	r.RunOnce(context.Background())
	assertSeries(t, collectMetrics(t, reader), semconv.MetricGitHubRepoStars,
		map[string]int64{repoMetaBase("a"): 1, repoMetaBase("b"): 7})

	client.Repos["a"] = collector.FixtureRepoMetadata{Stars: 2, Visibility: "PUBLIC"}
	source.set(alertRepos("a"))
	r.RunOnce(context.Background())

	rm := collectMetrics(t, reader)
	assertSeries(t, rm, semconv.MetricGitHubRepoStars, map[string]int64{repoMetaBase("a"): 2})
	assertSeries(t, rm, semconv.MetricGitHubRepoInfo, map[string]int64{repoInfoSeries("a", "public", false, false): 1})
	if got := len(client.Requests()); got != 2 {
		t.Errorf("requests = %d, want one batch per cycle", got)
	}
}
