package collector_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// repoMetaBase is the attributes every github.repo.* point of repo has.
func repoMetaBase(repo string) string {
	return "exporter.target=tgt,vcs.owner.name=org,vcs.repository.name=" + repo
}

// repoInfoSeries is the key of a github.repo.info point.
func repoInfoSeries(repo, visibility string, archived, template bool) string {
	return fmt.Sprintf("exporter.target=tgt,github.repo.archived=%v,github.repo.template=%v,github.repo.visibility=%s,vcs.owner.name=org,vcs.repository.name=%s",
		archived, template, visibility, repo)
}

// repoLanguageSeries is the key of a github.repo.language.size point.
func repoLanguageSeries(repo, language string) string {
	return "exporter.target=tgt,github.repo.language=" + language + ",vcs.owner.name=org,vcs.repository.name=" + repo
}

type repoMetaRun struct {
	coll *collector.RepoMetadataCollection
	// series maps each github.repo.* gauge to its points by encoded attributes.
	series map[string]map[string]int64
}

// collectRepoMetadata runs one Collect of a RepoMetadataCollector over repos
// with the observable callback registered, and returns the series of every
// github.repo.* gauge by metric name.
func collectRepoMetadata(t *testing.T, client *collector.FixtureRepoMetadataClient, repos []discovery.Repo, opts ...collector.Option) repoMetaRun {
	t.Helper()
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	coll, err := collector.NewRepoMetadataCollector(client, meter, nil, opts...)
	if err != nil {
		t.Fatalf("NewRepoMetadataCollector: %v", err)
	}
	result, err := coll.Collect(context.Background(), "tgt", repos)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, err := meter.RegisterCallback(coll.ObservableRegistration(result), coll.ObservableInstruments()...); err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}
	rm := collectMetrics(t, reader)
	series := map[string]map[string]int64{}
	for _, name := range []string{
		semconv.MetricGitHubRepoStars, semconv.MetricGitHubRepoForks, semconv.MetricGitHubRepoWatchers,
		semconv.MetricGitHubRepoDiskUsage, semconv.MetricGitHubRepoLanguageSize, semconv.MetricGitHubRepoInfo,
	} {
		series[name] = intSeries(t, rm, name)
	}
	return repoMetaRun{coll: result, series: series}
}

func assertRepoSeries(t *testing.T, run repoMetaRun, name string, want map[string]int64) {
	t.Helper()
	got := run.series[name]
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

// Every gauge takes its value from the query: watchers is the subscriber
// count, not the star count, and diskUsage is converted from KB to bytes.
func TestRepoMetadataCollector_Values(t *testing.T) {
	client := &collector.FixtureRepoMetadataClient{Repos: map[string]collector.FixtureRepoMetadata{
		"a": {Stars: 40, Forks: 3, Watchers: 2, DiskUsageKB: 2048, Visibility: "PUBLIC",
			Languages: []collector.FixtureLanguage{{Name: "Go", Size: 9000}, {Name: "Shell", Size: 120}}},
		"b": {Stars: 0, Forks: 0, Watchers: 0, DiskUsageKB: 0, Visibility: "PRIVATE", Archived: true, Template: true},
	}}
	run := collectRepoMetadata(t, client, alertRepos("a", "b"))

	assertRepoSeries(t, run, semconv.MetricGitHubRepoStars, map[string]int64{repoMetaBase("a"): 40, repoMetaBase("b"): 0})
	assertRepoSeries(t, run, semconv.MetricGitHubRepoForks, map[string]int64{repoMetaBase("a"): 3, repoMetaBase("b"): 0})
	assertRepoSeries(t, run, semconv.MetricGitHubRepoWatchers, map[string]int64{repoMetaBase("a"): 2, repoMetaBase("b"): 0})
	assertRepoSeries(t, run, semconv.MetricGitHubRepoDiskUsage, map[string]int64{repoMetaBase("a"): 2048 * 1024, repoMetaBase("b"): 0})
	assertRepoSeries(t, run, semconv.MetricGitHubRepoLanguageSize, map[string]int64{
		repoLanguageSeries("a", "Go"):    9000,
		repoLanguageSeries("a", "Shell"): 120,
	})
	assertRepoSeries(t, run, semconv.MetricGitHubRepoInfo, map[string]int64{
		repoInfoSeries("a", "public", false, false): 1,
		repoInfoSeries("b", "private", true, true):  1,
	})
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}
}

// GitHub's visibility is lower-cased; a value outside the registry's enum is
// private, never public.
func TestRepoMetadataCollector_Visibility(t *testing.T) {
	client := &collector.FixtureRepoMetadataClient{Repos: map[string]collector.FixtureRepoMetadata{
		"pub":    {Visibility: "PUBLIC"},
		"priv":   {Visibility: "PRIVATE"},
		"int":    {Visibility: "INTERNAL"},
		"future": {Visibility: "SOMETHING_NEW"},
		"empty":  {},
	}}
	run := collectRepoMetadata(t, client, alertRepos("pub", "priv", "int", "future", "empty"))

	assertRepoSeries(t, run, semconv.MetricGitHubRepoInfo, map[string]int64{
		repoInfoSeries("pub", "public", false, false):     1,
		repoInfoSeries("priv", "private", false, false):   1,
		repoInfoSeries("int", "internal", false, false):   1,
		repoInfoSeries("future", "private", false, false): 1,
		repoInfoSeries("empty", "private", false, false):  1,
	})
}

// A repo with 12 languages exports the 10 largest; a repo with none, or a
// null connection, exports no language point; a null diskUsage exports no
// disk usage point and nothing else is lost.
func TestRepoMetadataCollector_Languages(t *testing.T) {
	var langs []collector.FixtureLanguage
	for i := range 12 {
		langs = append(langs, collector.FixtureLanguage{Name: fmt.Sprintf("L%02d", i), Size: int64(1000 - i*10)})
	}
	client := &collector.FixtureRepoMetadataClient{Repos: map[string]collector.FixtureRepoMetadata{
		"many":      {Stars: 1, Visibility: "PUBLIC", DiskUsageKB: 1, Languages: langs},
		"none":      {Stars: 2, Visibility: "PUBLIC", DiskUsageKB: 1},
		"null":      {Stars: 3, Visibility: "PUBLIC", DiskUsageKB: 1, NullLanguages: true},
		"emptyrepo": {Stars: 4, Visibility: "PUBLIC", NullDiskUsage: true, NullLanguages: true},
	}}
	run := collectRepoMetadata(t, client, alertRepos("many", "none", "null", "emptyrepo"))

	langSeries := run.series[semconv.MetricGitHubRepoLanguageSize]
	if len(langSeries) != 10 {
		t.Fatalf("language series = %d (%v), want 10", len(langSeries), langSeries)
	}
	for i := range 12 {
		_, got := langSeries[repoLanguageSeries("many", fmt.Sprintf("L%02d", i))]
		if want := i < 10; got != want {
			t.Errorf("L%02d exported = %v, want %v", i, got, want)
		}
	}
	assertRepoSeries(t, run, semconv.MetricGitHubRepoStars, map[string]int64{
		repoMetaBase("many"): 1, repoMetaBase("none"): 2, repoMetaBase("null"): 3, repoMetaBase("emptyrepo"): 4,
	})
	assertRepoSeries(t, run, semconv.MetricGitHubRepoDiskUsage, map[string]int64{
		repoMetaBase("many"): 1024, repoMetaBase("none"): 1024, repoMetaBase("null"): 1024,
	})
}

// The query reads the fragment of the issue and no repo name reaches the text.
func TestRepoMetadataCollector_QueryText(t *testing.T) {
	client := &collector.FixtureRepoMetadataClient{Repos: map[string]collector.FixtureRepoMetadata{"repo": {}}}
	collectRepoMetadata(t, client, alertRepos("repo"))
	reqs := client.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	q := reqs[0].Query
	for _, want := range []string{
		"query RepoMetadataBatch(",
		"r0: repository(owner: $o0, name: $n0)",
		"{stargazerCount,forkCount,watchers{totalCount},diskUsage,visibility,isArchived,isTemplate,",
		"languages(first: 10, orderBy: {field: SIZE, direction: DESC}){edges{size,node{name}}}}",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %q:\n%s", want, q)
		}
	}
	if strings.Contains(q, "repo\"") || strings.Contains(q, "owner: \"") {
		t.Errorf("query holds a repo name: %s", q)
	}
}

// Any error fails that repo only, as the other collectors do.
func TestRepoMetadataCollector_OtherErrorFailsRepoOnly(t *testing.T) {
	ok := collector.FixtureRepoMetadata{Stars: 1, Visibility: "PUBLIC"}
	client := &collector.FixtureRepoMetadataClient{
		Repos:       map[string]collector.FixtureRepoMetadata{"a": ok, "broken": ok, "b": ok},
		AliasErrors: map[string]string{"broken": "INTERNAL"},
	}
	run := collectRepoMetadata(t, client, alertRepos("a", "broken", "b"))

	if got := run.coll.FailedRepos(); len(got) != 1 || got[0] != "org/broken" {
		t.Errorf("FailedRepos = %v, want [org/broken]", got)
	}
	assertRepoSeries(t, run, semconv.MetricGitHubRepoStars, map[string]int64{repoMetaBase("a"): 1, repoMetaBase("b"): 1})
	if got := len(run.series[semconv.MetricGitHubRepoInfo]); got != 2 {
		t.Errorf("info series = %d, want 2", got)
	}
}

// A repo that exceeds the query's resource limits in a batch is read again
// with a query of its own.
func TestRepoMetadataCollector_ResourceLimitFallback(t *testing.T) {
	ok := collector.FixtureRepoMetadata{Stars: 1, Visibility: "PUBLIC"}
	client := &collector.FixtureRepoMetadataClient{
		Repos:               map[string]collector.FixtureRepoMetadata{"a": ok, "heavy": ok},
		BatchResourceLimits: map[string]bool{"heavy": true},
	}
	run := collectRepoMetadata(t, client, alertRepos("a", "heavy"))

	var batches []string
	for _, r := range client.Requests() {
		batches = append(batches, fmt.Sprint(r.Repos))
	}
	if got := strings.Join(batches, " "); got != "[a heavy] [heavy]" {
		t.Errorf("requests = %s, want the batch, then heavy alone", got)
	}
	assertRepoSeries(t, run, semconv.MetricGitHubRepoStars, map[string]int64{repoMetaBase("a"): 1, repoMetaBase("heavy"): 1})
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}
}

// A request that fails as a whole retries each repo with a query of its own;
// when those fail too, every repo is failed and exports nothing.
func TestRepoMetadataCollector_RequestError(t *testing.T) {
	client := &collector.FixtureRepoMetadataClient{
		Repos: map[string]collector.FixtureRepoMetadata{"a": {}, "b": {}},
		Err:   ghclient.GraphQLError{Type: "502", Message: "bad gateway"},
	}
	run := collectRepoMetadata(t, client, alertRepos("a", "b"))
	if got := run.coll.FailedRepos(); len(got) != 2 {
		t.Errorf("FailedRepos = %v, want both", got)
	}
	if got := len(client.Requests()); got != 3 {
		t.Errorf("requests = %d, want the batch and one per repo", got)
	}
	for name, s := range run.series {
		if len(s) != 0 {
			t.Errorf("%s = %v, want no series", name, s)
		}
	}
}

// With a limiter of 2, no more than 2 batches run at once and every repo is
// read, in batches of graphql_batch_size.
func TestRepoMetadataCollector_UsesTheLimiterAndBatchSize(t *testing.T) {
	repos := map[string]collector.FixtureRepoMetadata{}
	var names []string
	for i := range 12 {
		n := fmt.Sprintf("r%02d", i)
		repos[n] = collector.FixtureRepoMetadata{}
		names = append(names, n)
	}
	track := &inFlight{}
	client := &trackedRepoMetaClient{FixtureRepoMetadataClient: &collector.FixtureRepoMetadataClient{Repos: repos}, track: track}
	mp, _ := newTestMeterProvider()
	coll, err := collector.NewRepoMetadataCollector(client, mp.Meter("test"), nil,
		collector.WithGraphQLBatchSize(2), collector.WithLimiter(collector.NewLimiter(2)))
	if err != nil {
		t.Fatal(err)
	}
	result, err := coll.Collect(context.Background(), "tgt", alertRepos(names...))
	if err != nil {
		t.Fatal(err)
	}
	if peak := track.peak.Load(); peak != 2 {
		t.Errorf("peak in-flight batches = %d, want 2", peak)
	}
	if got := client.batches.Load(); got != 6 {
		t.Errorf("batches = %d, want 6 of 2 repos", got)
	}
	if len(result.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", result.FailedRepos())
	}
}

type trackedRepoMetaClient struct {
	*collector.FixtureRepoMetadataClient
	track   *inFlight
	batches atomic.Int64
}

func (c *trackedRepoMetaClient) QueryRaw(ctx context.Context, query string, vars map[string]any) (*ghclient.RawResponse, error) {
	c.track.enter()
	defer c.track.leave()
	c.batches.Add(1)
	return c.FixtureRepoMetadataClient.QueryRaw(ctx, query, vars)
}
