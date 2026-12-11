package config_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gjed/github-activity-exporter/internal/config"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		envVars map[string]string
		check   func(t *testing.T, cfg *config.Config)
		wantErr bool
		// errContains, when set, must be a substring of the returned error.
		errContains string
	}{
		{
			name: "pat token from config",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if len(cfg.Targets) != 1 {
					t.Fatalf("expected 1 target, got %d", len(cfg.Targets))
				}
				if cfg.Targets[0].Auth.Token != "ghp_testtoken123" {
					t.Errorf("expected token ghp_testtoken123, got %q", cfg.Targets[0].Auth.Token)
				}
			},
		},
		{
			name: "export defaults",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.CollectionInterval != 5*time.Minute {
					t.Errorf("expected collection_interval 5m, got %s", cfg.CollectionInterval)
				}
				if cfg.Export.Interval != time.Minute {
					t.Errorf("expected export.interval 60s, got %s", cfg.Export.Interval)
				}
				otlp := cfg.Export.OTLP
				if otlp.Endpoint != "http://localhost:4318" {
					t.Errorf("expected endpoint http://localhost:4318, got %q", otlp.Endpoint)
				}
				if otlp.Protocol != "http" {
					t.Errorf("expected protocol http, got %q", otlp.Protocol)
				}
				if len(otlp.Headers) != 0 || otlp.TLS.Insecure {
					t.Errorf("expected no headers and secure TLS, got %+v", otlp)
				}
				prom := cfg.Export.Prometheus
				if prom.Enabled || prom.ListenAddress != ":9090" {
					t.Errorf("expected prometheus disabled on :9090, got %+v", prom)
				}
			},
		},
		{
			name: "pr author and branch filters off by default",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				prs := cfg.Targets[0].Filters.PRs
				if len(prs.Authors) != 0 || prs.HeadBranchPrefix != "" {
					t.Errorf("expected no author/branch filters, got %+v", prs)
				}
			},
		},
		{
			name: "pr author and branch filters",
			file: "testdata/pr_filters.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				prs := cfg.Targets[0].Filters.PRs
				if len(prs.Authors) != 2 || prs.Authors[0] != "renovate[bot]" || prs.Authors[1] != "renovate-bot" {
					t.Errorf("authors = %v, want [renovate[bot] renovate-bot]", prs.Authors)
				}
				if prs.HeadBranchPrefix != "renovate/" {
					t.Errorf("head_branch_prefix = %q, want renovate/", prs.HeadBranchPrefix)
				}
			},
		},
		{
			name: "renovate dashboard disabled by default",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].RenovateDashboard.Enabled {
					t.Error("expected renovate_dashboard disabled by default")
				}
			},
		},
		{
			name: "renovate dashboard enabled",
			file: "testdata/renovate_dashboard.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if !cfg.Targets[0].RenovateDashboard.Enabled {
					t.Error("expected renovate_dashboard enabled")
				}
			},
		},
		{
			name: "full export section",
			file: "testdata/export_full.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.CollectionInterval != 15*time.Minute {
					t.Errorf("expected collection_interval 15m, got %s", cfg.CollectionInterval)
				}
				if cfg.Export.Interval != 30*time.Second {
					t.Errorf("expected export.interval 30s, got %s", cfg.Export.Interval)
				}
				otlp := cfg.Export.OTLP
				if otlp.Endpoint != "otel-collector:4317" || otlp.Protocol != "grpc" || !otlp.TLS.Insecure {
					t.Errorf("unexpected otlp config: %+v", otlp)
				}
				// The config loader lower-cases map keys.
				want := map[string]string{"authorization": "Bearer secret", "x-scope-orgid": "tenant-a"}
				if len(otlp.Headers) != len(want) {
					t.Fatalf("expected %d headers, got %v", len(want), otlp.Headers)
				}
				for k, v := range want {
					if otlp.Headers[k] != v {
						t.Errorf("header %q: expected %q, got %q", k, v, otlp.Headers[k])
					}
				}
				prom := cfg.Export.Prometheus
				if !prom.Enabled || prom.ListenAddress != ":9464" {
					t.Errorf("expected prometheus enabled on :9464, got %+v", prom)
				}
			},
		},
		{
			name: "health defaults",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				h := cfg.Health
				if h.ListenAddress != ":10062" {
					t.Errorf("expected health.listen_address :10062, got %q", h.ListenAddress)
				}
				// 2 × 5m + 1h
				if h.StallTimeout != 70*time.Minute {
					t.Errorf("expected health.stall_timeout 1h10m, got %s", h.StallTimeout)
				}
				if h.UnauthorizedCycles != 3 {
					t.Errorf("expected health.unauthorized_cycles 3, got %d", h.UnauthorizedCycles)
				}
			},
		},
		{
			name: "custom health section",
			file: "testdata/health_custom.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := config.Health{ListenAddress: ":8081", StallTimeout: 30 * time.Minute, UnauthorizedCycles: 1}
				if cfg.Health != want {
					t.Errorf("expected %+v, got %+v", want, cfg.Health)
				}
			},
		},
		{
			name:    "health stall timeout from env var without a file key",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_HEALTH_STALL_TIMEOUT": "3h"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Health.StallTimeout != 3*time.Hour {
					t.Errorf("expected health.stall_timeout 3h from env, got %s", cfg.Health.StallTimeout)
				}
			},
		},
		{
			name:        "health address equal to enabled bridge address is fatal",
			file:        "testdata/health_addr_clash.yaml",
			wantErr:     true,
			errContains: "health.listen_address and export.prometheus.listen_address",
		},
		{
			name:        "negative health stall timeout is fatal",
			file:        "testdata/health_bad_stall.yaml",
			wantErr:     true,
			errContains: "health.stall_timeout",
		},
		{
			name:        "health stall timeout not longer than collection interval is fatal",
			file:        "testdata/health_short_stall.yaml",
			wantErr:     true,
			errContains: "health.stall_timeout must be longer than collection_interval",
		},
		{
			name:        "health unauthorized cycles below 1 is fatal",
			file:        "testdata/health_bad_cycles.yaml",
			wantErr:     true,
			errContains: "health.unauthorized_cycles",
		},
		{
			name:    "missing otlp endpoint is fatal",
			file:    "testdata/no_endpoint.yaml",
			wantErr: true,
		},
		{
			name:    "http endpoint without scheme is fatal",
			file:    "testdata/bad_endpoint_http.yaml",
			wantErr: true,
		},
		{
			name:    "grpc endpoint with scheme is fatal",
			file:    "testdata/bad_endpoint_grpc.yaml",
			wantErr: true,
		},
		{
			name:    "unknown otlp protocol is fatal",
			file:    "testdata/bad_protocol.yaml",
			wantErr: true,
		},
		{
			name:    "non-positive collection interval is fatal",
			file:    "testdata/bad_interval.yaml",
			wantErr: true,
		},
		{
			name:        "zero export interval is fatal",
			file:        "testdata/bad_export_interval_zero.yaml",
			wantErr:     true,
			errContains: "export.interval must be positive",
		},
		{
			name:        "negative export interval is fatal",
			file:        "testdata/bad_export_interval_negative.yaml",
			wantErr:     true,
			errContains: "export.interval must be positive",
		},
		{
			name: "export.cardinality_limit defaults to 2000",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Export.CardinalityLimit != config.DefaultCardinalityLimit {
					t.Errorf("export.cardinality_limit = %d, want %d", cfg.Export.CardinalityLimit, config.DefaultCardinalityLimit)
				}
			},
		},
		{
			name:    "export.cardinality_limit from env",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_EXPORT_CARDINALITY_LIMIT": "5000"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Export.CardinalityLimit != 5000 {
					t.Errorf("export.cardinality_limit = %d, want 5000", cfg.Export.CardinalityLimit)
				}
			},
		},
		{
			name:        "zero export.cardinality_limit is fatal",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_EXPORT_CARDINALITY_LIMIT": "0"},
			wantErr:     true,
			errContains: "export.cardinality_limit must be at least 1",
		},
		{
			name:        "negative export.cardinality_limit is fatal",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_EXPORT_CARDINALITY_LIMIT": "-1"},
			wantErr:     true,
			errContains: "export.cardinality_limit must be at least 1",
		},
		{
			name:    "pat token from env var",
			file:    "testdata/pat_env.yaml",
			envVars: map[string]string{"TEST_GITHUB_TOKEN": "ghp_from_env"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].Auth.Token != "ghp_from_env" {
					t.Errorf("expected token from env, got %q", cfg.Targets[0].Auth.Token)
				}
			},
		},
		{
			name:    "pat env var missing is fatal",
			file:    "testdata/pat_env.yaml",
			wantErr: true,
		},
		{
			name: "app auth with private key path",
			file: "testdata/app_auth.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				app := cfg.Targets[0].Auth.App
				if app.AppID != 12345 {
					t.Errorf("expected app_id 12345, got %d", app.AppID)
				}
				if app.InstallationID != 67890 {
					t.Errorf("expected installation_id 67890, got %d", app.InstallationID)
				}
				if app.PrivateKeyPath != "/tmp/key.pem" {
					t.Errorf("expected private_key_path, got %q", app.PrivateKeyPath)
				}
			},
		},
		{
			name:    "app auth with private key env",
			file:    "testdata/app_key_env.yaml",
			envVars: map[string]string{"TEST_GITHUB_APP_KEY": "base64pemcontent=="},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				app := cfg.Targets[0].Auth.App
				// PrivateKeyEnv retains the original env var name.
				if app.PrivateKeyEnv != "TEST_GITHUB_APP_KEY" {
					t.Errorf("expected PrivateKeyEnv to retain env var name, got %q", app.PrivateKeyEnv)
				}
				// PrivateKeyValue holds the resolved base64-encoded PEM.
				if app.PrivateKeyValue != "base64pemcontent==" {
					t.Errorf("expected PrivateKeyValue to hold resolved key, got %q", app.PrivateKeyValue)
				}
			},
		},
		{
			name:    "app key env missing is fatal",
			file:    "testdata/app_key_env.yaml",
			wantErr: true,
		},
		{
			name:    "both pat and app is error",
			file:    "testdata/both_auth.yaml",
			wantErr: true,
		},
		{
			name:        "empty auth without GITHUB_TOKEN is fatal",
			file:        "testdata/no_auth.yaml",
			envVars:     map[string]string{"GITHUB_TOKEN": ""},
			wantErr:     true,
			errContains: `target "myorg": no auth configured and GITHUB_TOKEN is not set`,
		},
		{
			name:    "empty auth falls back to GITHUB_TOKEN",
			file:    "testdata/no_auth.yaml",
			envVars: map[string]string{"GITHUB_TOKEN": "ghp_fallback"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].Auth.Token != "ghp_fallback" {
					t.Errorf("expected token from GITHUB_TOKEN, got %q", cfg.Targets[0].Auth.Token)
				}
			},
		},
		{
			name:    "omitted auth falls back to GITHUB_TOKEN",
			file:    "testdata/omitted_auth.yaml",
			envVars: map[string]string{"GITHUB_TOKEN": "ghp_fallback"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].Auth.Token != "ghp_fallback" {
					t.Errorf("expected token from GITHUB_TOKEN, got %q", cfg.Targets[0].Auth.Token)
				}
			},
		},
		{
			name:    "explicit token wins over GITHUB_TOKEN",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_TOKEN": "ghp_fallback"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].Auth.Token != "ghp_testtoken123" {
					t.Errorf("expected explicit token, got %q", cfg.Targets[0].Auth.Token)
				}
			},
		},
		{
			name:    "explicit token_env wins over GITHUB_TOKEN",
			file:    "testdata/pat_env.yaml",
			envVars: map[string]string{"TEST_GITHUB_TOKEN": "ghp_from_env", "GITHUB_TOKEN": "ghp_fallback"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].Auth.Token != "ghp_from_env" {
					t.Errorf("expected token from token_env, got %q", cfg.Targets[0].Auth.Token)
				}
			},
		},
		{
			name:    "explicit app wins over GITHUB_TOKEN",
			file:    "testdata/app_auth.yaml",
			envVars: map[string]string{"GITHUB_TOKEN": "ghp_fallback"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				a := cfg.Targets[0].Auth
				if a.Token != "" || a.App.AppID != 12345 {
					t.Errorf("expected app auth without token, got %+v", a)
				}
			},
		},
		{
			name:        "partial app auth does not fall back",
			file:        "testdata/partial_app.yaml",
			envVars:     map[string]string{"GITHUB_TOKEN": "ghp_fallback"},
			wantErr:     true,
			errContains: `target "myorg": must specify auth.token, auth.token_env, or auth.app`,
		},
		{
			name:    "no orgs and no repos is error",
			file:    "testdata/no_orgs_repos.yaml",
			wantErr: true,
		},
		{
			name: "explicit repos bypasses orgs",
			file: "testdata/explicit_repos.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				repos := cfg.Targets[0].Repos
				if len(repos) != 2 {
					t.Fatalf("expected 2 repos, got %d", len(repos))
				}
			},
		},
		{
			name: "base_url defaults to api.github.com",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if got := cfg.Targets[0].BaseURL; got != "https://api.github.com" {
					t.Errorf("expected default base_url, got %q", got)
				}
			},
		},
		{
			name: "base_url per target",
			file: "testdata/base_url.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := map[string]string{
					"dotcom": "https://api.github.com",
					"ghes":   "https://ghes.example.com/api/v3",
				}
				for _, tg := range cfg.Targets {
					if tg.BaseURL != want[tg.Name] {
						t.Errorf("target %q: expected base_url %q, got %q", tg.Name, want[tg.Name], tg.BaseURL)
					}
				}
			},
		},
		{
			name:        "invalid base_url is error",
			file:        "testdata/bad_base_url.yaml",
			wantErr:     true,
			errContains: `target "ghes": base_url must be an http(s) URL without query or fragment, got "ghes.example.com/api/v3"`,
		},
		{
			name:        "base_url with query is error",
			file:        "testdata/base_url_query.yaml",
			wantErr:     true,
			errContains: `target "ghes": base_url must be an http(s) URL without query or fragment, got "https://ghes.example.com/api/v3?x=1"`,
		},
		{
			name: "graphql_batch_size defaults to 20",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if got := cfg.Targets[0].BatchSize(); got != 20 {
					t.Errorf("BatchSize() = %d, want 20", got)
				}
			},
		},
		{
			name: "graphql_batch_size bounds accepted",
			file: "testdata/graphql_batch_size.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if a, b := cfg.Targets[0].BatchSize(), cfg.Targets[1].BatchSize(); a != 1 || b != 100 {
					t.Errorf("BatchSize() = %d, %d, want 1, 100", a, b)
				}
			},
		},
		{
			name:        "graphql_batch_size 0 is error",
			file:        "testdata/graphql_batch_size_zero.yaml",
			wantErr:     true,
			errContains: `target "t": graphql_batch_size must be between 1 and 100, got 0`,
		},
		{
			name:        "graphql_batch_size 101 is error",
			file:        "testdata/graphql_batch_size_101.yaml",
			wantErr:     true,
			errContains: `target "t": graphql_batch_size must be between 1 and 100, got 101`,
		},
		{
			name: "collection.concurrency defaults to 4",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if got := cfg.Targets[0].Concurrency(); got != 4 {
					t.Errorf("Concurrency() = %d, want 4", got)
				}
			},
		},
		{
			name: "collection.concurrency global default and target override",
			file: "testdata/concurrency.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := map[string]int{"inherits": 8, "override": 2, "max": 100}
				for _, tg := range cfg.Targets {
					if got := tg.Concurrency(); got != want[tg.Name] {
						t.Errorf("target %q: Concurrency() = %d, want %d", tg.Name, got, want[tg.Name])
					}
				}
			},
		},
		{
			name:        "collection.concurrency 0 on a target is error",
			file:        "testdata/concurrency_zero.yaml",
			wantErr:     true,
			errContains: `target "t": collection.concurrency must be between 1 and 100, got 0`,
		},
		{
			name:        "collection.concurrency 101 on a target is error",
			file:        "testdata/concurrency_101.yaml",
			wantErr:     true,
			errContains: `target "t": collection.concurrency must be between 1 and 100, got 101`,
		},
		{
			name:        "top-level collection.concurrency 0 is error",
			file:        "testdata/concurrency_global_zero.yaml",
			wantErr:     true,
			errContains: `collection.concurrency must be between 1 and 100, got 0`,
		},
		{
			name: "collection.pr_author defaults to false",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].PRAuthor() {
					t.Error("PRAuthor() = true, want false")
				}
			},
		},
		{
			name: "collection.pr_author global default and target override",
			file: "testdata/pr_author.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := map[string]bool{"inherits": true, "override": false}
				for _, tg := range cfg.Targets {
					if got := tg.PRAuthor(); got != want[tg.Name] {
						t.Errorf("target %q: PRAuthor() = %v, want %v", tg.Name, got, want[tg.Name])
					}
				}
			},
		},
		{
			name:    "collection.pr_author from env",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_PR_AUTHOR": "true"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if !cfg.Targets[0].PRAuthor() {
					t.Error("PRAuthor() = false, want true")
				}
			},
		},
		{
			name:        "collection.pr_author non-boolean is error",
			file:        "testdata/pr_author_bad.yaml",
			wantErr:     true,
			errContains: "pr_author",
		},
		{
			name:        "top-level collection.pr_author non-boolean in env is error",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_PR_AUTHOR": "maybe"},
			wantErr:     true,
			errContains: "collection.pr_author",
		},
		{
			name: "collection.pr_merged_by defaults to false",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].PRMergedBy() {
					t.Error("PRMergedBy() = true, want false")
				}
			},
		},
		{
			name: "collection.pr_merged_by global default and target override",
			file: "testdata/pr_merged_by.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := map[string]bool{"inherits": true, "override": false}
				for _, tg := range cfg.Targets {
					if got := tg.PRMergedBy(); got != want[tg.Name] {
						t.Errorf("target %q: PRMergedBy() = %v, want %v", tg.Name, got, want[tg.Name])
					}
					if tg.PRAuthor() {
						t.Errorf("target %q: PRAuthor() = true, want false", tg.Name)
					}
				}
			},
		},
		{
			name:    "collection.pr_merged_by from env",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_PR_MERGED_BY": "true"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if !cfg.Targets[0].PRMergedBy() {
					t.Error("PRMergedBy() = false, want true")
				}
			},
		},
		{
			name:        "collection.pr_merged_by non-boolean is error",
			file:        "testdata/pr_merged_by_bad.yaml",
			wantErr:     true,
			errContains: "pr_merged_by",
		},
		{
			name:        "top-level collection.pr_merged_by non-boolean in env is error",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_PR_MERGED_BY": "maybe"},
			wantErr:     true,
			errContains: "collection.pr_merged_by",
		},
		{
			name: "collection.pr_checks defaults to false",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].PRChecks() {
					t.Error("PRChecks() = true, want false")
				}
			},
		},
		{
			name: "collection.pr_checks global default and target override",
			file: "testdata/pr_checks.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := map[string]bool{"inherits": true, "override": false}
				for _, tg := range cfg.Targets {
					if got := tg.PRChecks(); got != want[tg.Name] {
						t.Errorf("target %q: PRChecks() = %v, want %v", tg.Name, got, want[tg.Name])
					}
					if tg.PRAuthor() || tg.PRMergedBy() {
						t.Errorf("target %q: PRAuthor() or PRMergedBy() = true, want false", tg.Name)
					}
				}
			},
		},
		{
			name:    "collection.pr_checks from env",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_PR_CHECKS": "true"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if !cfg.Targets[0].PRChecks() {
					t.Error("PRChecks() = false, want true")
				}
			},
		},
		{
			name:        "collection.pr_checks non-boolean is error",
			file:        "testdata/pr_checks_bad.yaml",
			wantErr:     true,
			errContains: "pr_checks",
		},
		{
			name:        "top-level collection.pr_checks non-boolean in env is error",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_PR_CHECKS": "maybe"},
			wantErr:     true,
			errContains: "collection.pr_checks",
		},
		{
			name: "collection.dependabot_alerts defaults to false",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].DependabotAlerts() {
					t.Error("DependabotAlerts() = true, want false")
				}
			},
		},
		{
			name: "collection.dependabot_alerts global default and target override",
			file: "testdata/dependabot_alerts.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := map[string]bool{"inherits": true, "override": false}
				for _, tg := range cfg.Targets {
					if got := tg.DependabotAlerts(); got != want[tg.Name] {
						t.Errorf("target %q: DependabotAlerts() = %v, want %v", tg.Name, got, want[tg.Name])
					}
					if tg.PRChecks() {
						t.Errorf("target %q: PRChecks() = true, want false", tg.Name)
					}
				}
			},
		},
		{
			name:    "collection.dependabot_alerts from env",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_DEPENDABOT_ALERTS": "true"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if !cfg.Targets[0].DependabotAlerts() {
					t.Error("DependabotAlerts() = false, want true")
				}
			},
		},
		{
			name:        "collection.dependabot_alerts non-boolean is error",
			file:        "testdata/dependabot_alerts_bad.yaml",
			wantErr:     true,
			errContains: "dependabot_alerts",
		},
		{
			name:        "top-level collection.dependabot_alerts non-boolean in env is error",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_DEPENDABOT_ALERTS": "maybe"},
			wantErr:     true,
			errContains: "collection.dependabot_alerts",
		},
		{
			name: "collection.repo_metadata defaults to false",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].RepoMetadata() {
					t.Error("RepoMetadata() = true, want false")
				}
			},
		},
		{
			name: "collection.repo_metadata global default and target override",
			file: "testdata/repo_metadata.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := map[string]bool{"inherits": true, "override": false}
				for _, tg := range cfg.Targets {
					if got := tg.RepoMetadata(); got != want[tg.Name] {
						t.Errorf("target %q: RepoMetadata() = %v, want %v", tg.Name, got, want[tg.Name])
					}
					if tg.DependabotAlerts() || tg.PRChecks() {
						t.Errorf("target %q: DependabotAlerts() or PRChecks() = true, want false", tg.Name)
					}
				}
			},
		},
		{
			name:    "collection.repo_metadata from env",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_REPO_METADATA": "true"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if !cfg.Targets[0].RepoMetadata() {
					t.Error("RepoMetadata() = false, want true")
				}
			},
		},
		{
			name:        "collection.repo_metadata non-boolean is error",
			file:        "testdata/repo_metadata_bad.yaml",
			wantErr:     true,
			errContains: "repo_metadata",
		},
		{
			name:        "top-level collection.repo_metadata non-boolean in env is error",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_REPO_METADATA": "maybe"},
			wantErr:     true,
			errContains: "collection.repo_metadata",
		},
		{
			name: "collection.milestones defaults to false",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].Milestones() {
					t.Error("Milestones() = true, want false")
				}
			},
		},
		{
			name: "collection.milestones global default and target override",
			file: "testdata/milestones.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := map[string]bool{"inherits": true, "override": false}
				for _, tg := range cfg.Targets {
					if got := tg.Milestones(); got != want[tg.Name] {
						t.Errorf("target %q: Milestones() = %v, want %v", tg.Name, got, want[tg.Name])
					}
					if tg.DependabotAlerts() || tg.RepoMetadata() || tg.PRChecks() {
						t.Errorf("target %q: DependabotAlerts(), RepoMetadata() or PRChecks() = true, want false", tg.Name)
					}
				}
			},
		},
		{
			name:    "collection.milestones from env",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_MILESTONES": "true"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if !cfg.Targets[0].Milestones() {
					t.Error("Milestones() = false, want true")
				}
			},
		},
		{
			name:        "collection.milestones non-boolean is error",
			file:        "testdata/milestones_bad.yaml",
			wantErr:     true,
			errContains: "milestones",
		},
		{
			name:        "top-level collection.milestones non-boolean in env is error",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_MILESTONES": "maybe"},
			wantErr:     true,
			errContains: "collection.milestones",
		},
		{
			name: "collection.pr_items and issue_items default to false",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if cfg.Targets[0].PRItems() || cfg.Targets[0].IssueItems() {
					t.Error("PRItems() or IssueItems() = true, want false")
				}
			},
		},
		{
			name: "collection.pr_items and issue_items global default and target override, independent",
			file: "testdata/items.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				wantPR := map[string]bool{"inherits": true, "override": false}
				wantIssue := map[string]bool{"inherits": false, "override": true}
				for _, tg := range cfg.Targets {
					if got := tg.PRItems(); got != wantPR[tg.Name] {
						t.Errorf("target %q: PRItems() = %v, want %v", tg.Name, got, wantPR[tg.Name])
					}
					if got := tg.IssueItems(); got != wantIssue[tg.Name] {
						t.Errorf("target %q: IssueItems() = %v, want %v", tg.Name, got, wantIssue[tg.Name])
					}
				}
			},
		},
		{
			name:    "collection.pr_items and issue_items from env",
			file:    "testdata/pat_token.yaml",
			envVars: map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_PR_ITEMS": "true", "GITHUB_ACTIVITY_EXPORTER_COLLECTION_ISSUE_ITEMS": "true"},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				if !cfg.Targets[0].PRItems() || !cfg.Targets[0].IssueItems() {
					t.Error("PRItems() or IssueItems() = false, want true")
				}
			},
		},
		{
			name:        "collection.pr_items non-boolean is error",
			file:        "testdata/pr_items_bad.yaml",
			wantErr:     true,
			errContains: "pr_items",
		},
		{
			name:        "collection.issue_items non-boolean is error",
			file:        "testdata/issue_items_bad.yaml",
			wantErr:     true,
			errContains: "issue_items",
		},
		{
			name:        "top-level collection.pr_items non-boolean in env is error",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_COLLECTION_PR_ITEMS": "maybe"},
			wantErr:     true,
			errContains: "collection.pr_items",
		},
		{
			name: "telemetry defaults",
			file: "testdata/pat_token.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := config.Telemetry{
					Metrics:  config.Signal{Enabled: true},
					Traces:   config.Signal{Enabled: true},
					Logs:     config.Signal{Enabled: true},
					Profiles: config.Profiles{Interval: time.Minute},
				}
				if cfg.Telemetry != want {
					t.Errorf("telemetry = %+v, want %+v", cfg.Telemetry, want)
				}
			},
		},
		{
			name: "telemetry from file",
			file: "testdata/telemetry.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				tel := cfg.Telemetry
				if !tel.Enabled || tel.Traces.Enabled || !tel.Metrics.Enabled || !tel.Logs.Enabled || tel.Profiles.Enabled {
					t.Errorf("telemetry = %+v, want enabled with traces off", tel)
				}
			},
		},
		{
			name: "telemetry env overrides",
			file: "testdata/telemetry.yaml",
			envVars: map[string]string{
				"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_ENABLED":          "false",
				"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_TRACES_ENABLED":   "true",
				"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_LOGS_ENABLED":     "false",
				"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_PROFILES_ENABLED": "true",
			},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				tel := cfg.Telemetry
				if tel.Enabled || !tel.Traces.Enabled || tel.Logs.Enabled || !tel.Profiles.Enabled || !tel.Metrics.Enabled {
					t.Errorf("telemetry = %+v, want env values", tel)
				}
			},
		},
		{
			name: "profiles from file",
			file: "testdata/telemetry_profiles.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := config.Profiles{Enabled: true, Endpoint: "http://otel-collector:4040", Interval: 30 * time.Second, MutexFraction: 100, BlockRate: 100000}
				if cfg.Telemetry.Profiles != want {
					t.Errorf("profiles = %+v, want %+v", cfg.Telemetry.Profiles, want)
				}
			},
		},
		{
			name: "profiles env overrides",
			file: "testdata/pat_token.yaml",
			envVars: map[string]string{
				"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_PROFILES_ENDPOINT":       "http://c:4040",
				"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_PROFILES_INTERVAL":       "10s",
				"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_PROFILES_MUTEX_FRACTION": "5",
				"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_PROFILES_BLOCK_RATE":     "7",
			},
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				want := config.Profiles{Endpoint: "http://c:4040", Interval: 10 * time.Second, MutexFraction: 5, BlockRate: 7}
				if cfg.Telemetry.Profiles != want {
					t.Errorf("profiles = %+v, want %+v", cfg.Telemetry.Profiles, want)
				}
			},
		},
		{
			name:        "telemetry non-boolean in file is error",
			file:        "testdata/telemetry_bad.yaml",
			wantErr:     true,
			errContains: "telemetry.metrics.enabled",
		},
		{
			name:        "telemetry non-boolean in env is error",
			file:        "testdata/pat_token.yaml",
			envVars:     map[string]string{"GITHUB_ACTIVITY_EXPORTER_TELEMETRY_ENABLED": "yes"},
			wantErr:     true,
			errContains: "telemetry.enabled",
		},
		{
			name: "multi-org config loads correctly",
			file: "testdata/multi_org.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				orgs := cfg.Targets[0].Orgs
				if len(orgs) != 2 {
					t.Fatalf("expected 2 orgs, got %d", len(orgs))
				}
				if orgs[0].Org != "orgA" || len(orgs[0].IncludeRepos) != 1 {
					t.Errorf("orgA config wrong: %+v", orgs[0])
				}
				if orgs[1].Org != "orgB" || len(orgs[1].ExcludeRepos) != 1 {
					t.Errorf("orgB config wrong: %+v", orgs[1])
				}
			},
		},
		{
			name: "topic selection keys load",
			file: "testdata/topics.yaml",
			check: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				orgs := cfg.Targets[0].Orgs
				if !slices.Equal(orgs[0].IncludeTopics, []string{"monitored", "Team-A"}) || !slices.Equal(orgs[0].ExcludeTopics, []string{"no-metrics"}) {
					t.Errorf("orgA topics wrong: %+v", orgs[0])
				}
				if len(orgs[1].IncludeTopics) != 0 || len(orgs[1].ExcludeTopics) != 0 {
					t.Errorf("orgB topics should be empty: %+v", orgs[1])
				}
			},
		},
		{
			name:        "empty include topic is error",
			file:        "testdata/topics_empty_include.yaml",
			wantErr:     true,
			errContains: `target "topics": org "orgA": include_topics must not contain an empty topic`,
		},
		{
			name:        "empty exclude topic is error",
			file:        "testdata/topics_empty_exclude.yaml",
			wantErr:     true,
			errContains: `target "topics": org "orgA": exclude_topics must not contain an empty topic`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Cannot use t.Parallel() with t.Setenv — env manipulation requires serial execution.

			// Set env vars for this test.
			for k, v := range tt.envVars {
				t.Setenv(k, v)
			}

			cfg, err := config.Load(tt.file)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("expected error containing %q, got %q", tt.errContains, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.check != nil {
				tt.check(t, cfg)
			}
		})
	}
}

func TestLoadHeadersEnv(t *testing.T) {
	const secret = "s3cret"
	tests := []struct {
		name string
		file string
		env  *string // nil leaves TEST_OTLP_HEADERS unset
		want map[string]string
		// errContains, when set, means Load must fail with this substring.
		errContains string
	}{
		{
			name: "env only",
			file: "testdata/headers_env_only.yaml",
			env:  ptr("Authorization=Bearer " + secret),
			want: map[string]string{"authorization": "Bearer " + secret},
		},
		{
			name: "merged with file, env wins",
			file: "testdata/headers_env.yaml",
			env:  ptr("authorization=Bearer " + secret + ", x-extra = one "),
			want: map[string]string{"x-scope-orgid": "tenant-a", "authorization": "Bearer " + secret, "x-extra": "one"},
		},
		{
			name: "file headers kept when env does not overlap",
			file: "testdata/headers_env.yaml",
			env:  ptr("x-extra=one"),
			want: map[string]string{"x-scope-orgid": "tenant-a", "authorization": "Bearer file", "x-extra": "one"},
		},
		{
			name: "percent-decoded value and = in value",
			file: "testdata/headers_env_only.yaml",
			env:  ptr("x-token=a%2Cb,authorization=Basic dXNlcjpwYXNz=="),
			want: map[string]string{"x-token": "a,b", "authorization": "Basic dXNlcjpwYXNz=="},
		},
		{
			name: "trailing newline trimmed",
			file: "testdata/headers_env_only.yaml",
			env:  ptr("authorization=Bearer " + secret + "\n"),
			want: map[string]string{"authorization": "Bearer " + secret},
		},
		{
			name:        "unset",
			file:        "testdata/headers_env_only.yaml",
			errContains: `export.otlp.headers_env: env var "TEST_OTLP_HEADERS" is not set or empty`,
		},
		{
			name:        "empty",
			file:        "testdata/headers_env_only.yaml",
			env:         ptr(" "),
			errContains: `export.otlp.headers_env: env var "TEST_OTLP_HEADERS" is not set or empty`,
		},
		{
			name:        "entry without =",
			file:        "testdata/headers_env_only.yaml",
			env:         ptr("authorization=Bearer " + secret + "," + secret),
			errContains: `env var "TEST_OTLP_HEADERS", entry 2: not a name=value pair`,
		},
		{
			name:        "trailing comma",
			file:        "testdata/headers_env_only.yaml",
			env:         ptr("authorization=Bearer " + secret + ","),
			errContains: `env var "TEST_OTLP_HEADERS", entry 2: not a name=value pair`,
		},
		{
			name:        "colon syntax",
			file:        "testdata/headers_env_only.yaml",
			env:         ptr("Authorization: Bearer " + secret + "=="),
			errContains: `env var "TEST_OTLP_HEADERS", entry 1: invalid header name`,
		},
		{
			name:        "empty name",
			file:        "testdata/headers_env_only.yaml",
			env:         ptr("=" + secret),
			errContains: `env var "TEST_OTLP_HEADERS", entry 1: invalid header name`,
		},
		{
			name:        "one header per line",
			file:        "testdata/headers_env_only.yaml",
			env:         ptr("authorization=Bearer " + secret + "\nx-scope-orgid=tenant-a"),
			errContains: `env var "TEST_OTLP_HEADERS", entry 1: control character in value`,
		},
		{
			name:        "percent-encoded newline",
			file:        "testdata/headers_env_only.yaml",
			env:         ptr("authorization=Bearer " + secret + "%0Ax"),
			errContains: `env var "TEST_OTLP_HEADERS", entry 1: control character in value`,
		},
		{
			name:        "bad percent-encoding",
			file:        "testdata/headers_env_only.yaml",
			env:         ptr("authorization=Bearer " + secret + "%zz"),
			errContains: `env var "TEST_OTLP_HEADERS", entry 1: invalid percent-encoding in value`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.env != nil {
				t.Setenv("TEST_OTLP_HEADERS", *tt.env)
			}
			cfg, err := config.Load(tt.file)
			if tt.errContains != "" {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("expected error containing %q, got %q", tt.errContains, err)
				}
				// Header values never appear in an error.
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks the header value: %q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got := cfg.Export.OTLP.Headers
			if len(got) != len(tt.want) {
				t.Fatalf("headers = %v, want %v", got, tt.want)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("header %q = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func ptr(s string) *string { return &s }
