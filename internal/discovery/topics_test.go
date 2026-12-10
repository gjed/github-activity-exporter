package discovery_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	gogithub "github.com/google/go-github/v93/github"

	"github.com/gjed/github-activity-exporter/internal/config"
	"github.com/gjed/github-activity-exporter/internal/discovery"
)

// topicRepo is makeRepo with topics set.
func topicRepo(fullName string, archived bool, topics ...string) *gogithub.Repository {
	r := makeRepo(fullName, archived, false)
	r.Topics = topics
	return r
}

func topicRepos() []*gogithub.Repository {
	return []*gogithub.Repository{
		topicRepo("acme/svc-a", false, "monitored", "go"),
		topicRepo("acme/svc-b", false, "monitored", "no-metrics"),
		topicRepo("acme/svc-c", false, "go"),
		topicRepo("acme/lib-d", false),
		topicRepo("acme/svc-old", true, "monitored"),
	}
}

func TestTopics_Org(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.OrgConfig
		want []string
	}{
		{
			name: "no topic filter keeps every non-archived repo",
			cfg:  config.OrgConfig{},
			want: []string{"acme/lib-d", "acme/svc-a", "acme/svc-b", "acme/svc-c"},
		},
		{
			name: "include only",
			cfg:  config.OrgConfig{IncludeTopics: []string{"monitored"}},
			want: []string{"acme/svc-a", "acme/svc-b"},
		},
		{
			name: "any include topic is enough",
			cfg:  config.OrgConfig{IncludeTopics: []string{"monitored", "go"}},
			want: []string{"acme/svc-a", "acme/svc-b", "acme/svc-c"},
		},
		{
			name: "exclude only",
			cfg:  config.OrgConfig{ExcludeTopics: []string{"no-metrics"}},
			want: []string{"acme/lib-d", "acme/svc-a", "acme/svc-c"},
		},
		{
			name: "include and exclude, exclude wins",
			cfg:  config.OrgConfig{IncludeTopics: []string{"monitored"}, ExcludeTopics: []string{"no-metrics"}},
			want: []string{"acme/svc-a"},
		},
		{
			name: "match is case-insensitive",
			cfg:  config.OrgConfig{IncludeTopics: []string{"MONITORED"}, ExcludeTopics: []string{"No-Metrics"}},
			want: []string{"acme/svc-a"},
		},
		{
			name: "match is exact, not a prefix or glob",
			cfg:  config.OrgConfig{IncludeTopics: []string{"monitor", "mon*"}},
			want: nil,
		},
		{
			name: "repo without topics is dropped by include topics",
			cfg:  config.OrgConfig{IncludeTopics: []string{"go"}},
			want: []string{"acme/svc-a", "acme/svc-c"},
		},
		{
			name: "combined with include_repos",
			cfg:  config.OrgConfig{IncludeRepos: []string{"svc-*"}, IncludeTopics: []string{"go"}},
			want: []string{"acme/svc-a", "acme/svc-c"},
		},
		{
			name: "combined with exclude_repos",
			cfg:  config.OrgConfig{ExcludeRepos: []string{"svc-a"}, IncludeTopics: []string{"monitored"}},
			want: []string{"acme/svc-b"},
		},
		{
			name: "archived repo with a matching topic stays excluded",
			cfg:  config.OrgConfig{IncludeTopics: []string{"monitored"}},
			want: []string{"acme/svc-a", "acme/svc-b"},
		},
		{
			name: "archived repo with a matching topic is kept by include_archived",
			cfg:  config.OrgConfig{IncludeTopics: []string{"monitored"}, ExcludeTopics: []string{"no-metrics"}, IncludeArchived: true},
			want: []string{"acme/svc-a", "acme/svc-old"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &ownerServer{
				t:        t,
				types:    map[string]string{"acme": "Organization"},
				orgRepos: map[string][]*gogithub.Repository{"acme": topicRepos()},
			}
			target := patTarget("acme")
			tt.cfg.Org = "acme"
			target.Orgs = []config.OrgConfig{tt.cfg}

			got, err := discover(t, s.start(), target)
			if err != nil {
				t.Fatalf("Repos(): %v", err)
			}
			if !equalSlices(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTopics_UserAccountWithPAT(t *testing.T) {
	s := &ownerServer{
		t:         t,
		types:     map[string]string{"gjed": "User"},
		self:      "gjed",
		selfRepos: []*gogithub.Repository{topicRepo("gjed/one", false, "monitored"), topicRepo("gjed/two", false, "other")},
	}
	target := patTarget("gjed")
	target.Orgs[0].IncludeTopics = []string{"monitored"}

	got, err := discover(t, s.start(), target)
	if err != nil {
		t.Fatalf("Repos(): %v", err)
	}
	if want := []string{"gjed/one"}; !equalSlices(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestTopics_UserAccountPublicList(t *testing.T) {
	s := &ownerServer{
		t:         t,
		types:     map[string]string{"gjed": "User"},
		self:      "bot",
		userRepos: map[string][]*gogithub.Repository{"gjed": {topicRepo("gjed/one", false, "monitored"), topicRepo("gjed/two", false, "no-metrics")}},
	}
	target := patTarget("gjed")
	target.Orgs[0].ExcludeTopics = []string{"no-metrics"}

	got, err := discover(t, s.start(), target)
	if err != nil {
		t.Fatalf("Repos(): %v", err)
	}
	if want := []string{"gjed/one"}; !equalSlices(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The installation list carries topics like the org list does.
func TestTopics_InstallationList(t *testing.T) {
	s := &ownerServer{
		t:     t,
		types: map[string]string{"gjed": "User"},
		installRepos: []*gogithub.Repository{
			topicRepo("gjed/one", false, "monitored", "go"),
			topicRepo("gjed/two", false, "go"),
			topicRepo("gjed/three", false),
			topicRepo("other/four", false, "monitored"),
		},
	}
	target := config.Target{
		Name: "app",
		Auth: config.Auth{App: config.AppAuth{AppID: 1, InstallationID: 2}},
		Orgs: []config.OrgConfig{{Org: "gjed", IncludeTopics: []string{"Monitored"}}},
	}

	got, err := discover(t, s.start(), target)
	if err != nil {
		t.Fatalf("Repos(): %v", err)
	}
	if want := []string{"gjed/one"}; !equalSlices(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Naming a repo under repos is already a selection: topics never filter it,
// and no API call is made.
func TestTopics_ExplicitReposUnfiltered(t *testing.T) {
	s := &ownerServer{t: t}
	target := config.Target{
		Name:  "explicit",
		Auth:  config.Auth{Token: "tok"},
		Orgs:  []config.OrgConfig{{Org: "acme", IncludeTopics: []string{"monitored"}, ExcludeTopics: []string{"no-metrics"}}},
		Repos: []string{"acme/untagged", "acme/svc-b"},
	}

	got, err := discover(t, s.start(), target)
	if err != nil {
		t.Fatalf("Repos(): %v", err)
	}
	if want := []string{"acme/svc-b", "acme/untagged"}; !equalSlices(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if n := len(s.reqs); n != 0 {
		t.Errorf("explicit repos made %d API calls, want 0", n)
	}
}

func TestTopics_ExclusionsLogged(t *testing.T) {
	s := &ownerServer{
		t:        t,
		types:    map[string]string{"acme": "Organization"},
		orgRepos: map[string][]*gogithub.Repository{"acme": topicRepos()},
	}
	target := patTarget("acme")
	target.Orgs[0].IncludeTopics = []string{"monitored"}
	target.Orgs[0].ExcludeTopics = []string{"no-metrics"}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d := discovery.New(target, newTestClient(t, s.start().URL), discovery.WithLogger(logger))
	if _, err := d.Repos(context.Background()); err != nil {
		t.Fatalf("Repos(): %v", err)
	}

	out := logs.String()
	for _, want := range []string{
		`msg="excluding repo (no include topic)" vcs.owner.name=acme vcs.repository.name=svc-c`,
		`msg="excluding repo (no include topic)" vcs.owner.name=acme vcs.repository.name=lib-d`,
		`msg="excluding repo (has exclude topic)" vcs.owner.name=acme vcs.repository.name=svc-b topic=no-metrics`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "vcs.repository.name=svc-a") {
		t.Errorf("kept repo svc-a was logged as excluded:\n%s", out)
	}
}
