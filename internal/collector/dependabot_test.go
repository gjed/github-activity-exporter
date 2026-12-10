package collector_test

import (
	"context"
	"fmt"
	"maps"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/gjed/github-activity-exporter/internal/collector"
	"github.com/gjed/github-activity-exporter/internal/discovery"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

func alertRepos(names ...string) []discovery.Repo {
	repos := make([]discovery.Repo, len(names))
	for i, n := range names {
		repos[i] = discovery.Repo{Owner: "org", Name: n, FullName: "org/" + n}
	}
	return repos
}

// alertCountSeries is the key of a github.dependabot.alert.count point.
func alertCountSeries(repo, severity, ecosystem, scope string) string {
	return "exporter.target=tgt,github.dependabot.alert.ecosystem=" + ecosystem +
		",github.dependabot.alert.scope=" + scope +
		",github.dependabot.alert.severity=" + severity + ",vcs.owner.name=org,vcs.repository.name=" + repo
}

// alertAgeSeries is the key of a github.dependabot.alert.age point.
func alertAgeSeries(repo, severity string) string {
	return "exporter.target=tgt,github.dependabot.alert.severity=" + severity + ",vcs.owner.name=org,vcs.repository.name=" + repo
}

// alertEnabledSeries is the key of a github.dependabot.alerts.enabled point.
func alertEnabledSeries(repo string) string {
	return "exporter.target=tgt,vcs.owner.name=org,vcs.repository.name=" + repo
}

type alertRun struct {
	rm     metricdata.ResourceMetrics
	coll   *collector.DependabotCollection
	logs   func() []logRecord
	client *collector.FixtureAlertClient
}

// collectAlerts runs one Collect of a DependabotCollector over repos with the
// observable callback registered, and returns what it exported.
func collectAlerts(t *testing.T, client *collector.FixtureAlertClient, repos []discovery.Repo, opts ...collector.Option) alertRun {
	t.Helper()
	mp, reader := newTestMeterProvider()
	meter := mp.Meter("test")
	logger, logs := newCaptureLogger()
	coll, err := collector.NewDependabotCollector(client, meter, logger, opts...)
	if err != nil {
		t.Fatalf("NewDependabotCollector: %v", err)
	}
	result, err := coll.Collect(context.Background(), "tgt", repos)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if _, err := meter.RegisterCallback(coll.ObservableRegistration(result), coll.ObservableInstruments()...); err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}
	return alertRun{rm: collectMetrics(t, reader), coll: result, logs: logs, client: client}
}

func alertAges(t *testing.T, rm metricdata.ResourceMetrics) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, dp := range findGaugeFloat(t, rm, semconv.MetricGitHubDependabotAlertAge) {
		out[dp.Attributes.Encoded(attribute.DefaultEncoder())] = dp.Value
	}
	return out
}

func assertAlertAge(t *testing.T, got map[string]float64, key string, createdAt time.Time) {
	t.Helper()
	v, ok := got[key]
	if !ok {
		t.Errorf("age series %q missing in %v", key, got)
		return
	}
	if want := time.Since(createdAt).Seconds(); math.Abs(v-want) > 60 {
		t.Errorf("age %q = %v, want about %v", key, v, want)
	}
}

// Alerts count per severity, ecosystem and scope; GitHub's MODERATE is
// medium; a combination with no alert has no point; the age is the oldest
// alert of each severity.
func TestDependabotCollector_CountsAndAge(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour
	client := &collector.FixtureAlertClient{Repos: map[string]collector.FixtureAlertRepo{
		"repo": {Alerts: []collector.ExportedAlert{
			{Severity: "CRITICAL", Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now.Add(-2 * day)},
			{Severity: "CRITICAL", Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now.Add(-9 * day)},
			{Severity: "HIGH", Ecosystem: "MAVEN", Scope: "DEVELOPMENT", CreatedAt: now.Add(-40 * day)},
			{Severity: "HIGH", Ecosystem: "MAVEN", Scope: "DEVELOPMENT", CreatedAt: now.Add(-3 * day)},
			{Severity: "MODERATE", Ecosystem: "GO", Scope: "RUNTIME", CreatedAt: now.Add(-day)},
			{Severity: "LOW", Ecosystem: "PIP", Scope: "DEVELOPMENT", CreatedAt: now.Add(-5 * day)},
		}},
		"clean": {},
	}}
	run := collectAlerts(t, client, alertRepos("repo", "clean"))

	assertSeries(t, run.rm, semconv.MetricGitHubDependabotAlertCount, map[string]int64{
		alertCountSeries("repo", "critical", "npm", "runtime"):   2,
		alertCountSeries("repo", "high", "maven", "development"): 2,
		alertCountSeries("repo", "medium", "go", "runtime"):      1,
		alertCountSeries("repo", "low", "pip", "development"):    1,
	})
	assertSeries(t, run.rm, semconv.MetricGitHubDependabotAlertsEnabled, map[string]int64{
		alertEnabledSeries("repo"):  1,
		alertEnabledSeries("clean"): 1,
	})
	age := alertAges(t, run.rm)
	if len(age) != 4 {
		t.Errorf("age series = %v, want one per severity of repo", age)
	}
	assertAlertAge(t, age, alertAgeSeries("repo", "critical"), now.Add(-9*day))
	assertAlertAge(t, age, alertAgeSeries("repo", "high"), now.Add(-40*day))
	assertAlertAge(t, age, alertAgeSeries("repo", "medium"), now.Add(-day))
	assertAlertAge(t, age, alertAgeSeries("repo", "low"), now.Add(-5*day))
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}
}

// Every ecosystem of the registry maps to itself; one GitHub adds later, or
// none, is other. UNKNOWN and a missing severity are low, a missing scope is
// runtime.
func TestDependabotCollector_ValueMappings(t *testing.T) {
	now := time.Now()
	var alerts []collector.ExportedAlert
	for _, eco := range semconv.AttrGitHubDependabotAlertEcosystemValues() {
		if eco != semconv.AttrGitHubDependabotAlertEcosystemOther {
			alerts = append(alerts, collector.ExportedAlert{Severity: "HIGH", Ecosystem: strings.ToUpper(eco), Scope: "RUNTIME", CreatedAt: now})
		}
	}
	alerts = append(alerts,
		collector.ExportedAlert{Severity: "HIGH", Ecosystem: "COBOL", Scope: "RUNTIME", CreatedAt: now},
		collector.ExportedAlert{Severity: "HIGH", Ecosystem: "OTHER", Scope: "RUNTIME", CreatedAt: now},
		collector.ExportedAlert{Severity: "HIGH", Scope: "RUNTIME", CreatedAt: now},
		collector.ExportedAlert{Severity: "UNKNOWN", Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now},
		collector.ExportedAlert{Severity: "SEVERE", Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now},
		collector.ExportedAlert{Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now},
		collector.ExportedAlert{Severity: "CRITICAL", Ecosystem: "NPM", CreatedAt: now},
	)
	run := collectAlerts(t, &collector.FixtureAlertClient{Repos: map[string]collector.FixtureAlertRepo{"repo": {Alerts: alerts}}}, alertRepos("repo"))

	want := map[string]int64{
		alertCountSeries("repo", "high", "other", "runtime"):   3,
		alertCountSeries("repo", "low", "npm", "runtime"):      2,
		alertCountSeries("repo", "low", "other", "runtime"):    1,
		alertCountSeries("repo", "critical", "npm", "runtime"): 1,
	}
	for _, eco := range semconv.AttrGitHubDependabotAlertEcosystemValues() {
		if eco != semconv.AttrGitHubDependabotAlertEcosystemOther {
			want[alertCountSeries("repo", "high", eco, "runtime")] = 1
		}
	}
	// The critical alert has no scope: it is runtime.
	got := intSeries(t, run.rm, semconv.MetricGitHubDependabotAlertCount)
	if !maps.Equal(got, want) {
		t.Errorf("count = %v, want %v", got, want)
	}
	for k := range got {
		for _, attr := range []struct {
			key    string
			values []string
		}{
			{semconv.AttrGitHubDependabotAlertSeverity, semconv.AttrGitHubDependabotAlertSeverityValues()},
			{semconv.AttrGitHubDependabotAlertEcosystem, semconv.AttrGitHubDependabotAlertEcosystemValues()},
			{semconv.AttrGitHubDependabotAlertScope, semconv.AttrGitHubDependabotAlertScopeValues()},
		} {
			ok := false
			for _, v := range attr.values {
				ok = ok || strings.Contains(k, attr.key+"="+v+",") || strings.HasSuffix(k, attr.key+"="+v)
			}
			if !ok {
				t.Errorf("series %q has a %s outside the registry enum %v", k, attr.key, attr.values)
			}
		}
	}
}

// The query reads the enabled flag and the first 100 open alerts with their
// severity, ecosystem, scope and creation time, and no repo name reaches the
// text.
func TestDependabotCollector_QueryText(t *testing.T) {
	client := &collector.FixtureAlertClient{Repos: map[string]collector.FixtureAlertRepo{"repo": {}}}
	collectAlerts(t, client, alertRepos("repo"))
	reqs := client.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	q := reqs[0].Query
	for _, want := range []string{
		"query DependabotBatch(",
		"$cursor: String",
		"r0: repository(owner: $o0, name: $n0)",
		"hasVulnerabilityAlerts" + "Enabled",
		"vulnerabilityAlerts(first: 100, states: OPEN, after: $cursor)",
		"{nodes{createdAt,dependencyScope,securityVulnerability{severity,package{ecosystem}}},pageInfo{hasNextPage,endCursor}}",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %q:\n%s", want, q)
		}
	}
	if strings.Contains(q, "repo\"") || strings.Contains(q, "owner: \"") {
		t.Errorf("query holds a repo name: %s", q)
	}
}

// A repo with more than 100 open alerts is read to the end: 250 alerts are
// 3 pages, the first with the batch and the others one repo at a time after
// the cursor of the page before.
func TestDependabotCollector_PagesMoreThan100Alerts(t *testing.T) {
	now := time.Now()
	alerts := make([]collector.ExportedAlert, 0, 250)
	for i := range 250 {
		sev, eco := "HIGH", "NPM"
		if i%5 == 0 {
			sev, eco = "CRITICAL", "GO"
		}
		// The oldest alert is the last one, on the third page.
		alerts = append(alerts, collector.ExportedAlert{Severity: sev, Ecosystem: eco, Scope: "RUNTIME", CreatedAt: now.Add(-time.Duration(i+1) * time.Hour)})
	}
	client := &collector.FixtureAlertClient{Repos: map[string]collector.FixtureAlertRepo{
		"big":   {Alerts: alerts},
		"small": {Alerts: alerts[:3]},
	}}
	run := collectAlerts(t, client, alertRepos("big", "small"))

	var pages []string
	for _, r := range client.Requests() {
		pages = append(pages, fmt.Sprintf("%v@%q", r.Repos, r.Cursor))
	}
	if want := `[big small]@"" [big]@"c100" [big]@"c200"`; strings.Join(pages, " ") != want {
		t.Errorf("requests = %s, want %s", strings.Join(pages, " "), want)
	}
	got := intSeries(t, run.rm, semconv.MetricGitHubDependabotAlertCount)
	var total int64
	for k, n := range got {
		if strings.Contains(k, "vcs.repository.name=big") {
			total += n
		}
	}
	if total != 250 {
		t.Errorf("counts of big add up to %d, want 250: %v", total, got)
	}
	if n := got[alertCountSeries("big", "critical", "go", "runtime")]; n != 50 {
		t.Errorf("critical go = %d, want 50", n)
	}
	// 250 alerts, every 5th starting with the first critical: the oldest
	// critical is index 245 and the oldest high index 249.
	age := alertAges(t, run.rm)
	assertAlertAge(t, age, alertAgeSeries("big", "critical"), now.Add(-246*time.Hour))
	assertAlertAge(t, age, alertAgeSeries("big", "high"), now.Add(-250*time.Hour))
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}
}

// A repo with alerts disabled records enabled 0 and no counts, and neither
// fails nor disturbs the repos of its batch.
func TestDependabotCollector_DisabledRepo(t *testing.T) {
	now := time.Now()
	client := &collector.FixtureAlertClient{Repos: map[string]collector.FixtureAlertRepo{
		"off": {Disabled: true, Alerts: []collector.ExportedAlert{{Severity: "HIGH", Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now}}},
		"on":  {Alerts: []collector.ExportedAlert{{Severity: "HIGH", Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now}}},
	}}
	run := collectAlerts(t, client, alertRepos("off", "on"))

	assertSeries(t, run.rm, semconv.MetricGitHubDependabotAlertsEnabled, map[string]int64{
		alertEnabledSeries("off"): 0,
		alertEnabledSeries("on"):  1,
	})
	assertSeries(t, run.rm, semconv.MetricGitHubDependabotAlertCount, map[string]int64{
		alertCountSeries("on", "high", "npm", "runtime"): 1,
	})
	if age := alertAges(t, run.rm); len(age) != 1 {
		t.Errorf("age series = %v, want the one of repo on", age)
	}
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}
	for _, r := range run.logs() {
		if r.msg != "" && strings.Contains(r.msg, "not readable") {
			t.Errorf("disabled repo logged as not readable: %q", r.msg)
		}
	}
}

// A repo GitHub answers FORBIDDEN for, or with a null connection, records
// enabled 0 and no counts, is not a failure, is logged once and leaves the
// other repos of the batch alone; no credential reaches the log.
func TestDependabotCollector_ForbiddenRepo(t *testing.T) {
	now := time.Now()
	ok := collector.FixtureAlertRepo{Alerts: []collector.ExportedAlert{{Severity: "CRITICAL", Ecosystem: "GO", Scope: "RUNTIME", CreatedAt: now}}}
	client := &collector.FixtureAlertClient{
		Repos:       map[string]collector.FixtureAlertRepo{"denied": ok, "null": ok, "a": ok, "b": ok},
		AliasErrors: map[string]string{"denied": "FORBIDDEN"},
		NullAlerts:  map[string]bool{"null": true},
	}
	tp, rec := newRecorder(t)
	run := collectAlerts(t, client, alertRepos("a", "denied", "null", "b"), collector.WithTracer(tp.Tracer("test")))

	assertSeries(t, run.rm, semconv.MetricGitHubDependabotAlertsEnabled, map[string]int64{
		alertEnabledSeries("a"):      1,
		alertEnabledSeries("b"):      1,
		alertEnabledSeries("denied"): 0,
		alertEnabledSeries("null"):   0,
	})
	assertSeries(t, run.rm, semconv.MetricGitHubDependabotAlertCount, map[string]int64{
		alertCountSeries("a", "critical", "go", "runtime"): 1,
		alertCountSeries("b", "critical", "go", "runtime"): 1,
	})
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}

	spans := map[trace.SpanID]sdktrace.ReadOnlySpan{}
	for _, s := range rec.Ended() {
		spans[s.SpanContext().SpanID()] = s
	}
	seen := map[string]int{}
	for _, r := range run.logs() {
		if !strings.Contains(r.msg, "not readable") {
			continue
		}
		seen[r.attrs[semconv.AttrVCSRepositoryName]]++
		if s, ok := spans[r.span.SpanID()]; !ok || s.Name() != semconv.SpanGitHubExporterBatch {
			t.Errorf("%q logged outside its batch span", r.msg)
		}
		if r.attrs[semconv.AttrExporterTarget] != "tgt" || r.attrs[semconv.AttrVCSOwnerName] != "org" {
			t.Errorf("attributes %v, want exporter.target and vcs.owner.name", r.attrs)
		}
	}
	if seen["denied"] != 1 || seen["null"] != 1 || len(seen) != 2 {
		t.Errorf("not-readable records per repo = %v, want one each for denied and null", seen)
	}
}

// Any other error fails that repo only, as the other collectors do.
func TestDependabotCollector_OtherErrorFailsRepoOnly(t *testing.T) {
	now := time.Now()
	ok := collector.FixtureAlertRepo{Alerts: []collector.ExportedAlert{{Severity: "HIGH", Ecosystem: "GO", Scope: "RUNTIME", CreatedAt: now}}}
	client := &collector.FixtureAlertClient{
		Repos:       map[string]collector.FixtureAlertRepo{"a": ok, "broken": ok, "b": ok},
		AliasErrors: map[string]string{"broken": "INTERNAL"},
	}
	run := collectAlerts(t, client, alertRepos("a", "broken", "b"))

	if got := run.coll.FailedRepos(); len(got) != 1 || got[0] != "org/broken" {
		t.Errorf("FailedRepos = %v, want [org/broken]", got)
	}
	assertSeries(t, run.rm, semconv.MetricGitHubDependabotAlertsEnabled, map[string]int64{
		alertEnabledSeries("a"): 1,
		alertEnabledSeries("b"): 1,
	})
}

// A repo that exceeds the query's resource limits in a batch is read again
// with a query of its own.
func TestDependabotCollector_ResourceLimitFallback(t *testing.T) {
	now := time.Now()
	ok := collector.FixtureAlertRepo{Alerts: []collector.ExportedAlert{{Severity: "HIGH", Ecosystem: "GO", Scope: "RUNTIME", CreatedAt: now}}}
	client := &collector.FixtureAlertClient{
		Repos:               map[string]collector.FixtureAlertRepo{"a": ok, "heavy": ok},
		BatchResourceLimits: map[string]bool{"heavy": true},
	}
	run := collectAlerts(t, client, alertRepos("a", "heavy"))

	var batches []string
	for _, r := range client.Requests() {
		batches = append(batches, fmt.Sprint(r.Repos))
	}
	if got := strings.Join(batches, " "); got != "[a heavy] [heavy]" {
		t.Errorf("requests = %s, want the batch, then heavy alone", got)
	}
	assertSeries(t, run.rm, semconv.MetricGitHubDependabotAlertCount, map[string]int64{
		alertCountSeries("a", "high", "go", "runtime"):     1,
		alertCountSeries("heavy", "high", "go", "runtime"): 1,
	})
	if len(run.coll.FailedRepos()) != 0 {
		t.Errorf("FailedRepos = %v, want none", run.coll.FailedRepos())
	}
}

// A request that fails as a whole retries each repo with a query of its own;
// when those fail too, every repo is failed with the request's error.
func TestDependabotCollector_RequestError(t *testing.T) {
	client := &collector.FixtureAlertClient{
		Repos: map[string]collector.FixtureAlertRepo{"a": {}, "b": {}},
		Err:   ghclient.GraphQLError{Type: "502", Message: "bad gateway"},
	}
	run := collectAlerts(t, client, alertRepos("a", "b"))
	if got := run.coll.FailedRepos(); len(got) != 2 {
		t.Errorf("FailedRepos = %v, want both", got)
	}
	if got := len(client.Requests()); got != 3 {
		t.Errorf("requests = %d, want the batch and one per repo", got)
	}
	if len(intSeries(t, run.rm, semconv.MetricGitHubDependabotAlertsEnabled)) != 0 {
		t.Error("failed repos export enabled, want no series")
	}
}

// With a limiter of 2, no more than 2 batches run at once and every repo is
// read, in batches of graphql_batch_size.
func TestDependabotCollector_UsesTheLimiterAndBatchSize(t *testing.T) {
	repos := map[string]collector.FixtureAlertRepo{}
	var names []string
	for i := range 12 {
		n := fmt.Sprintf("r%02d", i)
		repos[n] = collector.FixtureAlertRepo{}
		names = append(names, n)
	}
	track := &inFlight{}
	client := &trackedAlertClient{FixtureAlertClient: &collector.FixtureAlertClient{Repos: repos}, track: track}
	mp, _ := newTestMeterProvider()
	coll, err := collector.NewDependabotCollector(client, mp.Meter("test"), nil,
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

type trackedAlertClient struct {
	*collector.FixtureAlertClient
	track   *inFlight
	batches atomic.Int64
}

func (c *trackedAlertClient) QueryRaw(ctx context.Context, query string, vars map[string]any) (*ghclient.RawResponse, error) {
	c.track.enter()
	defer c.track.leave()
	c.batches.Add(1)
	return c.FixtureAlertClient.QueryRaw(ctx, query, vars)
}

// A GraphQL error with no path on a page after the first fails the repo with
// GitHub's own error, not a made-up resource limit.
func TestDependabotCollector_PathlessErrorKeepsGitHubMessage(t *testing.T) {
	now := time.Now()
	alerts := make([]collector.ExportedAlert, 150)
	for i := range alerts {
		alerts[i] = collector.ExportedAlert{Severity: "HIGH", Ecosystem: "NPM", Scope: "RUNTIME", CreatedAt: now}
	}
	client := &collector.FixtureAlertClient{
		Repos:                 map[string]collector.FixtureAlertRepo{"big": {Alerts: alerts}},
		PathlessErrorAtCursor: "c100",
	}
	run := collectAlerts(t, client, alertRepos("big"))

	if got := run.coll.FailedRepos(); len(got) != 1 || got[0] != "org/big" {
		t.Fatalf("FailedRepos = %v, want [org/big]", got)
	}
	var msg string
	for _, r := range run.logs() {
		if strings.Contains(r.msg, "collection failed") {
			msg = r.attrs["err"]
		}
	}
	if !strings.Contains(msg, "Something went wrong while executing your query") || strings.Contains(msg, "RESOURCE_LIMITS_EXCEEDED") {
		t.Errorf("failure logged as %q, want GitHub's message", msg)
	}
}
