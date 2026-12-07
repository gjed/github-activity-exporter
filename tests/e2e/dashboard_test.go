//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// timeScale maps production durations to e2e durations: every interval
	// and window of the e2e is the production one divided by timeScale.
	timeScale = 60
	// defaultExportInterval and defaultCollectionInterval are the exporter's
	// defaults (internal/config), the cadence the dashboard is sized for.
	defaultExportInterval     = time.Minute
	defaultCollectionInterval = 5 * time.Minute
	// testExportInterval and testCollectionInterval are the defaults scaled.
	testExportInterval     = defaultExportInterval / timeScale
	testCollectionInterval = defaultCollectionInterval / timeScale
	// grafanaScrapeInterval is the Grafana Prometheus data source's default
	// scrape interval, an input of $__rate_interval.
	grafanaScrapeInterval = 15 * time.Second
	// dashboardRange is the dashboards' default time range (now-24h) scaled,
	// the value of $__range in the stat targets. Prometheus starts empty, so
	// it covers every sample of a run.
	dashboardRange = 24 * time.Hour / timeScale
)

// rangeRE matches a PromQL range selector [<window>].
var rangeRE = regexp.MustCompile(`\[([^\]]+)\]`)

// dashboardJSON holds the parts of a Grafana dashboard the runner reads.
type dashboardJSON struct {
	Tags       []string   `json:"tags"`
	Links      []dashLink `json:"links"`
	Templating struct {
		List []dashVariable `json:"list"`
	} `json:"templating"`
	Panels []dashPanel `json:"panels"`
}

// dashLink is an entry of a dashboard's links bar.
type dashLink struct {
	Type        string   `json:"type"`
	Tags        []string `json:"tags"`
	KeepTime    bool     `json:"keepTime"`
	IncludeVars bool     `json:"includeVars"`
}

type dashVariable struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Definition string `json:"definition"`
	Query      any    `json:"query"`
}

type dashPanel struct {
	Title    string       `json:"title"`
	Type     string       `json:"type"`
	Interval string       `json:"interval"` // Min interval
	Panels   []dashPanel  `json:"panels"`   // rows nest panels
	Targets  []dashTarget `json:"targets"`
}

type dashTarget struct {
	RefID   string `json:"refId"`
	Expr    string `json:"expr"`
	Instant bool   `json:"instant"`
	Range   bool   `json:"range"`
}

// panelTarget is one query of the dashboard, with its panel title. stat is
// set for a target of a stat panel, instant for one Grafana sends as an
// instant query (instant true, range false).
type panelTarget struct {
	panel, refID, expr, interval string
	stat, instant                bool
}

var (
	// labelValuesRE matches a query variable definition label_values(<selector>, <label>).
	labelValuesRE = regexp.MustCompile(`^label_values\((.*),\s*"?([^",()]+)"?\)$`)
	// varRefRE matches $name, ${name} and ${name:format}.
	varRefRE = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::[^}]*)?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
)

// rateInterval returns the window Grafana gives $__rate_interval for a panel
// with the given Min interval, max($__interval + scrape, 4 × scrape) with
// $__interval at its floor, scaled by timeScale. The e2e window then holds as
// many pushes and cycles as a production one. It fails unless the Min
// interval spans two default export intervals (two pushes, for rate()) and
// two default collection intervals (a cycle, for histogram_quantile()).
func rateInterval(minInterval string) (time.Duration, error) {
	d, err := time.ParseDuration(minInterval)
	if err != nil {
		return 0, fmt.Errorf("panel Min interval %q: %v", minInterval, err)
	}
	if d < 2*defaultExportInterval {
		return 0, fmt.Errorf("panel Min interval %s is shorter than 2 × export.interval (%s): rate() gets fewer than 2 samples", d, defaultExportInterval)
	}
	if d < 2*defaultCollectionInterval {
		return 0, fmt.Errorf("panel Min interval %s is shorter than 2 × collection_interval (%s): histogram_quantile() gets windows without a cycle", d, defaultCollectionInterval)
	}
	return max(d+grafanaScrapeInterval, 4*grafanaScrapeInterval) / timeScale, nil
}

// promDuration formats d for PromQL, in milliseconds.
func promDuration(d time.Duration) string {
	return fmt.Sprintf("%dms", d.Milliseconds())
}

// kpiDashboard is the GitHub Activity dashboard, which must not query a
// self-telemetry metric.
const kpiDashboard = "github-activity.json"

// dependabotDashboard is the Dependabot alerts dashboard.
const dependabotDashboard = "github-activity-dependabot.json"

// errEmptyResult is checkResult's error for a result with no series.
var errEmptyResult = errors.New("empty result: 0 series")

// dashboardFiles returns the file names of every generated dashboard in dashboards/.
func dashboardFiles(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(repoRoot(), "dashboards", "*.json"))
	if err != nil {
		t.Fatalf("list dashboards: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no dashboards/*.json")
	}
	files := make([]string, 0, len(paths))
	for _, p := range paths {
		files = append(files, filepath.Base(p))
	}
	return files
}

// loadDashboard reads dashboards/<file> and returns it with the values of its
// constant and text box variables (min_step, bot), the latter at their default.
func loadDashboard(t *testing.T, file string) (dashboardJSON, map[string]string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(), "dashboards", file))
	if err != nil {
		t.Fatalf("read dashboard: %v", err)
	}
	var d dashboardJSON
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("parse dashboard %s: %v", file, err)
	}
	vars := make(map[string]string)
	for _, v := range d.Templating.List {
		if q, ok := v.Query.(string); ok && (v.Type == "constant" || v.Type == "textbox") {
			vars[v.Name] = q
		}
	}
	if vars["min_step"] == "" {
		t.Fatalf("dashboard %s has no min_step constant variable", file)
	}
	return d, vars
}

// runDashboardQueries runs every panel target of every generated dashboard
// against Prometheus, after resolving the dashboard variables, in one subtest
// per dashboard file. A target that reads a self-telemetry metric must return
// data when selfTelemetry is true and nothing when it is false; every other
// target must return data. The KPI dashboard must not read one at all.
func runDashboardQueries(t *testing.T, promURL string, selfTelemetry bool) {
	t.Helper()
	_, self := registrySeriesNames(t)
	for _, file := range dashboardFiles(t) {
		t.Run(file, func(t *testing.T) {
			d, vars := loadDashboard(t, file)
			for _, v := range d.Templating.List {
				if v.Type != "query" {
					continue
				}
				if err := resolveVariable(promURL, v, vars); err != nil {
					t.Errorf("variable %q: %v", v.Name, err)
				}
			}

			targets := collectTargets(d.Panels)
			if len(targets) == 0 {
				t.Fatal("dashboard has no panel targets")
			}
			if file == kpiDashboard && !slices.ContainsFunc(targets, func(pt panelTarget) bool { return pt.stat }) {
				t.Error("KPI dashboard has no stat panel target")
			}
			for _, pt := range targets {
				readsSelf := readsAny(pt.expr, self)
				if readsSelf && file == kpiDashboard {
					t.Errorf("panel %q refId %s reads a self-telemetry metric\nexpr: %s", pt.panel, pt.refID, pt.expr)
				}
				t.Run(fmt.Sprintf("%s/%s", pt.panel, pt.refID), func(t *testing.T) {
					checkPanelTarget(t, promURL, pt, vars, readsSelf && !selfTelemetry)
				})
			}
		})
	}
}

// readsAny reports whether expr selects one of the series names, as the
// generated queries do: {"<name>", ...}.
func readsAny(expr string, names []string) bool {
	for _, n := range names {
		if strings.Contains(expr, `{"`+n+`"`) {
			return true
		}
	}
	return false
}

// resolveVariable runs a query variable's label_values() against Prometheus,
// after substituting the variables resolved before it, and stores the values
// as one regex: each value regexp-escaped, joined with "|".
func resolveVariable(promURL string, v dashVariable, vars map[string]string) error {
	m := labelValuesRE.FindStringSubmatch(strings.TrimSpace(v.Definition))
	if m == nil {
		return fmt.Errorf("definition %q is not label_values(<selector>, <label>)", v.Definition)
	}
	selector, err := expandVars(m[1], vars)
	if err != nil {
		return fmt.Errorf("selector %q: %w", m[1], err)
	}
	values, err := labelValues(promURL, m[2], selector)
	if err != nil {
		return fmt.Errorf("label_values(%s, %s): %w", selector, m[2], err)
	}
	if len(values) == 0 {
		return fmt.Errorf("label_values(%s, %s) returned no values", selector, m[2])
	}
	escaped := make([]string, 0, len(values))
	for _, val := range values {
		escaped = append(escaped, regexp.QuoteMeta(val))
	}
	vars[v.Name] = strings.Join(escaped, "|")
	return nil
}

// labelValues calls /api/v1/label/<label>/values with match[]=<selector>.
func labelValues(promURL, label, selector string) ([]string, error) {
	q := url.Values{}
	if selector != "" {
		q.Set("match[]", selector)
	}
	// Prometheus 3.16 takes a dotted label name in the path as is; the U__-escaped
	// form (U__exporter_2e_target) returns the same values.
	u := promURL + "/api/v1/label/" + url.PathEscape(label) + "/values?" + q.Encode()
	body, err := promGet(u)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Status string   `json:"status"`
		Data   []string `json:"data"`
		Error  string   `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if resp.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s", resp.Error)
	}
	return resp.Data, nil
}

// expandVars replaces $name, ${name} and ${name:format} with the variable's
// value. An unknown name is an error.
func expandVars(expr string, vars map[string]string) (string, error) {
	var missing []string
	out := varRefRE.ReplaceAllStringFunc(expr, func(ref string) string {
		m := varRefRE.FindStringSubmatch(ref)
		name := m[1]
		if name == "" {
			name = m[2]
		}
		if v, ok := vars[name]; ok {
			return v
		}
		missing = append(missing, name)
		return ref
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("unresolved variable(s) %v", missing)
	}
	return out, nil
}

// collectTargets walks panels recursively (rows nest panels) and returns every target.
func collectTargets(panels []dashPanel) []panelTarget {
	var out []panelTarget
	for _, p := range panels {
		for _, tg := range p.Targets {
			out = append(out, panelTarget{
				panel: p.Title, refID: tg.RefID, expr: tg.Expr, interval: p.Interval,
				stat: p.Type == "stat", instant: tg.Instant && !tg.Range,
			})
		}
		out = append(out, collectTargets(p.Panels)...)
	}
	return out
}

// checkPanelTarget runs one target as an instant query and fails the subtest
// on a query error, an empty result, or only NaN values; with wantEmpty, on a
// query error or any series. A range selector must be [$__rate_interval], or
// [$__range] in an instant target, and a stat panel's targets must be instant
// as Grafana sends them. The message names the panel, refId, expanded
// expression and Prometheus response.
func checkPanelTarget(t *testing.T, promURL string, pt panelTarget, vars map[string]string, wantEmpty bool) {
	t.Helper()
	if pt.stat && !pt.instant {
		t.Errorf("panel %q refId %s: stat panel target is not an instant query (instant true, range false)\nexpr: %s", pt.panel, pt.refID, pt.expr)
		return
	}
	for _, r := range rangeRE.FindAllStringSubmatch(pt.expr, -1) {
		if r[1] != "$__rate_interval" && (r[1] != "$__range" || !pt.instant) {
			t.Errorf("panel %q refId %s: range [%s] is not [$__rate_interval], or [$__range] in an instant target\nexpr: %s", pt.panel, pt.refID, r[1], pt.expr)
			return
		}
	}
	minStep, err := expandVars(pt.interval, vars)
	if err != nil {
		t.Errorf("panel %q refId %s: Min interval: %v", pt.panel, pt.refID, err)
		return
	}
	d, err := rateInterval(minStep)
	if err != nil {
		t.Errorf("panel %q refId %s: %v", pt.panel, pt.refID, err)
		return
	}
	window := promDuration(d)
	withTime := map[string]string{"__rate_interval": window, "__interval": window, "__range": promDuration(dashboardRange)}
	for k, v := range vars {
		withTime[k] = v
	}
	expr, err := expandVars(pt.expr, withTime)
	if err != nil {
		t.Errorf("panel %q refId %s: %v\nexpr: %s", pt.panel, pt.refID, err, pt.expr)
		return
	}
	body, err := promGet(promURL + "/api/v1/query?" + url.Values{"query": {expr}}.Encode())
	if err == nil {
		var n int
		n, err = checkResult(body)
		switch {
		case wantEmpty && errors.Is(err, errEmptyResult):
			t.Logf("OK panel %q refId %s: no series, self-telemetry metrics off", pt.panel, pt.refID)
			return
		case wantEmpty && err == nil:
			err = fmt.Errorf("%d series with self-telemetry metrics off, want none", n)
		case err == nil:
			t.Logf("OK panel %q refId %s: %d series", pt.panel, pt.refID, n)
			return
		}
	}
	t.Errorf("panel %q refId %s: %v\nexpr: %s\nresponse: %s", pt.panel, pt.refID, err, expr, truncate(body, 800))
}

// checkResult decodes an instant query response and returns its series count.
// It fails on an error status, a result with no series, or only NaN values.
func checkResult(body []byte) (int, error) {
	var resp struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return 0, fmt.Errorf("decode response: %w", err)
	}
	if resp.Status != "success" {
		return 0, fmt.Errorf("prometheus error: %s", resp.Error)
	}

	// One sample string per series: the value for vector and scalar, the last value for matrix.
	var values []string
	switch resp.Data.ResultType {
	case "vector", "matrix":
		var series []struct {
			Value  []any   `json:"value"`
			Values [][]any `json:"values"`
		}
		if err := json.Unmarshal(resp.Data.Result, &series); err != nil {
			return 0, fmt.Errorf("decode %s result: %w", resp.Data.ResultType, err)
		}
		for _, s := range series {
			if s.Value != nil {
				values = append(values, fmt.Sprint(s.Value[1]))
			} else if len(s.Values) > 0 {
				values = append(values, fmt.Sprint(s.Values[len(s.Values)-1][1]))
			}
		}
	case "scalar":
		var v []any
		if err := json.Unmarshal(resp.Data.Result, &v); err != nil || len(v) != 2 {
			return 0, fmt.Errorf("decode scalar result: %v", err)
		}
		values = []string{fmt.Sprint(v[1])}
	default:
		return 0, fmt.Errorf("unexpected resultType %q", resp.Data.ResultType)
	}

	if len(values) == 0 {
		return 0, errEmptyResult
	}
	allNaN := true
	for _, v := range values {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || !math.IsNaN(f) {
			allNaN = false
			break
		}
	}
	if allNaN {
		return 0, fmt.Errorf("all %d series are NaN", len(values))
	}
	return len(values), nil
}

// promGet returns the body of a GET to a Prometheus API URL. A non-200 status
// is an error, and the body is still returned so the caller can report it.
func promGet(u string) ([]byte, error) {
	resp, err := http.Get(u)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return body, err
	}
	if resp.StatusCode != http.StatusOK {
		return body, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func truncate(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[:n]) + "...(truncated)"
}

// TestDashboardLinks checks that every generated dashboard carries a links bar
// of type dashboards that keeps the time range and the variables, selecting
// dashboards by a tag all of them have.
func TestDashboardLinks(t *testing.T) {
	files := dashboardFiles(t)
	if len(files) < 2 {
		t.Fatalf("%d dashboards, want at least 2 to link", len(files))
	}
	for _, file := range files {
		t.Run(file, func(t *testing.T) {
			d, _ := loadDashboard(t, file)
			var link *dashLink
			for i := range d.Links {
				if d.Links[i].Type == "dashboards" {
					link = &d.Links[i]
				}
			}
			if link == nil {
				t.Fatal("no link of type dashboards")
			}
			if !link.KeepTime || !link.IncludeVars {
				t.Errorf("link keepTime %t includeVars %t, want both true", link.KeepTime, link.IncludeVars)
			}
			if len(link.Tags) == 0 {
				t.Fatal("link selects no tag")
			}
			for _, tag := range link.Tags {
				if !slices.Contains(d.Tags, tag) {
					t.Errorf("dashboard does not carry its link tag %q: tags %v", tag, d.Tags)
				}
			}
		})
	}
}

// eventTotals is the number of PR events the mock recorded, and the number of
// event scans that recorded them.
type eventTotals struct {
	created, merged, closed, automerged float64
	scans                               int
}

// recordedEvents counts the events of the PRs the mock recorded in answer to
// event scans: every recorded PR is created, a merged one is merged, and
// automerged when no review approved it, a closed one is closed. The PRs of
// one scan of one repo share their creation time.
func recordedEvents(m *mockGitHub) eventTotals {
	m.mu.Lock()
	defer m.mu.Unlock()
	var e eventTotals
	for _, prs := range m.eventPRs {
		scans := make(map[time.Time]bool)
		for _, pr := range prs {
			scans[pr.CreatedAt] = true
			e.created++
			switch {
			case pr.MergedAt != nil:
				e.merged++
				if !slices.ContainsFunc(pr.Reviews.Nodes, func(r gqlReviewState) bool { return r.State == "APPROVED" }) {
					e.automerged++
				}
			case pr.State == "CLOSED":
				e.closed++
			}
		}
		e.scans = max(e.scans, len(scans))
	}
	return e
}

// checkSummaryTotals runs the counter stats of the KPI dashboard's Summary row
// and compares each total with the events the mock recorded. An event is
// counted one cycle after the mock records it, so the total may trail the
// recorded events by up to two scans' worth; increase() extrapolates to the
// range edges by a fraction of an interval's events. Anything beyond that
// (doubled series, a missing author, a wrong window) fails.
//
// The automerged total is held to one scan's worth: its series start at zero,
// so no batch is lost to the first sample of a series, which increase() does
// not count, and only the cycle still pending trails. The slack of 2 covers
// the one automerge that is still lost: with collection.pr_author, renovate
// has no open PR in repo-b, so its first batch there creates its series at 1.
// Without the zero start every series would lose its first batch, which
// fails this bound.
func checkSummaryTotals(t *testing.T, promURL string, mock *mockGitHub) {
	t.Helper()
	d, vars := loadDashboard(t, kpiDashboard)
	for _, v := range d.Templating.List {
		if v.Type == "query" {
			if err := resolveVariable(promURL, v, vars); err != nil {
				t.Fatalf("variable %q: %v", v.Name, err)
			}
		}
	}
	vars["__range"] = promDuration(dashboardRange)

	const minScans = 6
	deadline := time.Now().Add(pollDeadline)
	for recordedEvents(mock).scans < minScans {
		if time.Now().After(deadline) {
			t.Fatalf("after %s, the mock recorded %d event scans, want %d", pollDeadline, recordedEvents(mock).scans, minScans)
		}
		time.Sleep(time.Second)
	}

	targets := collectTargets(d.Panels)
	for _, c := range []struct {
		metric string
		count  func(eventTotals) float64
	}{
		{"github.pr.created", func(e eventTotals) float64 { return e.created }},
		{"github.pr.merged", func(e eventTotals) float64 { return e.merged }},
		{"github.pr.closed", func(e eventTotals) float64 { return e.closed }},
		{"github.pr.automerged", func(e eventTotals) float64 { return e.automerged }},
	} {
		t.Run(c.metric, func(t *testing.T) {
			i := slices.IndexFunc(targets, func(pt panelTarget) bool {
				return pt.stat && strings.Contains(pt.expr, `increase({"`+c.metric+`"`)
			})
			if i < 0 {
				t.Fatalf("no stat target increases %s", c.metric)
			}
			expr, err := expandVars(targets[i].expr, vars)
			if err != nil {
				t.Fatal(err)
			}
			before := recordedEvents(mock)
			got := instantValue(t, promURL, expr)
			after := recordedEvents(mock)

			perScan := c.count(before) / float64(before.scans)
			lagScans, slack := 2.0, 1.0
			if c.metric == "github.pr.automerged" {
				lagScans, slack = 1, 2
			}
			low, high := c.count(before)-lagScans*perScan-slack, c.count(after)*1.1+1
			t.Logf("panel %q: total %.2f, mock recorded %v..%v events in %d..%d scans, accept %.2f..%.2f", targets[i].panel, got, c.count(before), c.count(after), before.scans, after.scans, low, high)
			if got < low || got > high {
				t.Errorf("total %.2f outside %.2f..%.2f\nexpr: %s", got, low, high, expr)
			}
		})
	}
}

// alertSeverity is the github.dependabot.alert.severity the exporter records
// for a severity of the GraphQL API, which calls medium MODERATE.
func alertSeverity(graphQL string) string {
	switch graphQL {
	case "CRITICAL":
		return "critical"
	case "HIGH":
		return "high"
	case "MODERATE":
		return "medium"
	default:
		return "low"
	}
}

// expectedAlertStats are the values of the Dependabot dashboard's Summary
// stats, by panel title, for the open alerts of the mock's repos: a repo with
// alerts disabled has none and counts under the disabled stat.
func expectedAlertStats(repos map[string]gqlAlertRepo) map[string]float64 {
	want := map[string]float64{"Repos with a critical alert": 0, "Repos with alerts disabled": 0}
	for _, sev := range []string{"critical", "high", "medium", "low"} {
		want["Open "+sev+" alerts"] = 0
	}
	for _, repo := range repos {
		if repo.Disabled {
			want["Repos with alerts disabled"]++
			continue
		}
		critical := false
		for _, a := range repo.Alerts {
			sev := alertSeverity(a.SecurityVulnerability.Severity)
			want["Open "+sev+" alerts"]++
			critical = critical || sev == "critical"
		}
		if critical {
			want["Repos with a critical alert"]++
		}
	}
	return want
}

// checkDependabotSummary runs the stats of the Dependabot dashboard's Summary
// row as the instant queries Grafana sends and compares each with the alerts
// the mock serves: the open alerts of each severity, the repos with a critical
// alert and the repos with alerts disabled. The values do not change while the
// exporter runs, so the comparison is exact.
func checkDependabotSummary(t *testing.T, promURL string, mock *mockGitHub) {
	t.Helper()
	d, vars := loadDashboard(t, dependabotDashboard)
	for _, v := range d.Templating.List {
		if v.Type == "query" {
			if err := resolveVariable(promURL, v, vars); err != nil {
				t.Fatalf("variable %q: %v", v.Name, err)
			}
		}
	}
	window, err := rateInterval(vars["min_step"])
	if err != nil {
		t.Fatal(err)
	}
	vars["__rate_interval"] = promDuration(window)

	targets := collectTargets(d.Panels)
	want := expectedAlertStats(mock.fixtureAlerts)
	for title, wantValue := range want {
		t.Run(title, func(t *testing.T) {
			i := slices.IndexFunc(targets, func(pt panelTarget) bool { return pt.stat && pt.panel == title })
			if i < 0 {
				t.Fatalf("no stat panel %q", title)
			}
			expr, err := expandVars(targets[i].expr, vars)
			if err != nil {
				t.Fatal(err)
			}
			got := instantValue(t, promURL, expr)
			t.Logf("panel %q: %v, want %v", title, got, wantValue)
			if got != wantValue {
				t.Errorf("panel %q: %v, want %v\nexpr: %s", title, got, wantValue, expr)
			}
		})
	}
}
