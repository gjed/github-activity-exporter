package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gjed/github-activity-exporter/internal/discovery"
	ghclient "github.com/gjed/github-activity-exporter/internal/github"
	"github.com/gjed/github-activity-exporter/internal/semconv"
)

// bytesPerKB converts GraphQL's diskUsage, in kilobytes, to bytes.
const bytesPerKB = 1024

// repoMetadataRepo is the metadata of one repo. diskUsage and languages are
// pointers: GitHub answers null for the disk usage of an empty repo.
type repoMetadataRepo struct {
	StargazerCount int64
	ForkCount      int64
	Watchers       struct{ TotalCount int64 }
	DiskUsage      *int64 // kilobytes
	Visibility     string // PUBLIC, PRIVATE or INTERNAL
	IsArchived     bool
	IsTemplate     bool
	Languages      *struct {
		Edges []struct {
			Size int64
			Node struct{ Name string }
		}
	} `graphql:"languages(first: 10, orderBy: {field: SIZE, direction: DESC})"`
}

// repoMetadataBatch reads repoMetadataRepo for each repo of a batch.
var repoMetadataBatch = repoBatchQuery{
	name:      "RepoMetadataBatch",
	selection: selectionOf(reflect.TypeFor[repoMetadataRepo]()),
}

// repoStats is the metadata of one repo, as exported.
type repoStats struct {
	stars, forks, watchers int64
	// diskUsage is in bytes; nil when GitHub does not know it.
	diskUsage  *int64
	visibility string
	archived   bool
	template   bool
	// languages is the bytes of each of the repo's largest languages.
	languages map[string]int64
}

// RepoMetadataCollectResult holds the metadata of one repo after a Collect call.
type RepoMetadataCollectResult struct {
	target string
	org    string
	repo   string
	stats  repoStats
}

// RepoMetadataCollection holds results from one collection cycle.
type RepoMetadataCollection struct {
	results []RepoMetadataCollectResult

	// failed lists the FullName of repos whose collection failed this cycle.
	failed []string
	// errType is the error.type of the first failure, in repo order.
	errType string
}

// FailedRepos returns the FullName of every repo whose collection failed.
func (c *RepoMetadataCollection) FailedRepos() []string { return c.failed }

// RepoMetadataCollector reads the stars, forks, watchers, disk usage,
// languages and flags of repos via GraphQL and records them as the
// github.repo.* gauges. It reads every repo in every cycle: a batch costs 1
// point whatever the repos hold, so there is nothing worth caching.
type RepoMetadataCollector struct {
	gql       RawGraphQLClient
	logger    *slog.Logger
	batchSize int
	limiter   *Limiter
	tracer    trace.Tracer

	stars    metric.Int64ObservableGauge
	forks    metric.Int64ObservableGauge
	watchers metric.Int64ObservableGauge
	disk     metric.Int64ObservableGauge
	language metric.Int64ObservableGauge
	info     metric.Int64ObservableGauge
}

// NewRepoMetadataCollector creates a RepoMetadataCollector that records
// metrics on the given meter.
func NewRepoMetadataCollector(
	gql RawGraphQLClient,
	meter metric.Meter,
	logger *slog.Logger,
	opts ...Option,
) (*RepoMetadataCollector, error) {
	if logger == nil {
		logger = slog.Default()
	}
	o := applyOptions(opts)

	c := &RepoMetadataCollector{
		gql:       gql,
		logger:    logger,
		batchSize: o.batchSize,
		limiter:   o.limiter,
		tracer:    o.tracer,
	}

	gauge := func(dst *metric.Int64ObservableGauge, name, desc, unit string) error {
		g, err := meter.Int64ObservableGauge(name, metric.WithDescription(desc), metric.WithUnit(unit))
		if err != nil {
			return fmt.Errorf("register %s: %w", name, err)
		}
		*dst = g
		return nil
	}
	for _, g := range []struct {
		dst        *metric.Int64ObservableGauge
		name, desc string
		unit       string
	}{
		{&c.stars, semconv.MetricGitHubRepoStars, "Number of stars of the repository.", "{star}"},
		{&c.forks, semconv.MetricGitHubRepoForks, "Number of forks of the repository.", "{fork}"},
		{&c.watchers, semconv.MetricGitHubRepoWatchers, "Number of users watching the repository.", "{watcher}"},
		{&c.disk, semconv.MetricGitHubRepoDiskUsage, "Disk space the repository takes on GitHub, in bytes.", "By"},
		{&c.language, semconv.MetricGitHubRepoLanguageSize, "Bytes of code of one programming language in the repository.", "By"},
		{&c.info, semconv.MetricGitHubRepoInfo, "Always 1; its attributes describe the repository.", "1"},
	} {
		if err := gauge(g.dst, g.name, g.desc, g.unit); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// Collect reads the metadata of every repo, graphql_batch_size repos per
// request.
func (c *RepoMetadataCollector) Collect(ctx context.Context, target string, repos []discovery.Repo) (*RepoMetadataCollection, error) {
	coll := &RepoMetadataCollection{}

	bs, reads, errs, ctxs := eachBatch(ctx, c.limiter, c.tracer, repos, c.batchSize, c.readBatch)
	for b, batch := range bs {
		for i, repo := range batch {
			if err := errs[b][i]; err != nil {
				c.logger.ErrorContext(ctxs[b], "repo metadata collection failed for repo",
					semconv.AttrExporterTarget, target,
					semconv.AttrVCSOwnerName, repo.Owner,
					semconv.AttrVCSRepositoryName, repo.Name,
					"err", err)
				coll.failed = append(coll.failed, repo.FullName)
				if coll.errType == "" {
					coll.errType = ghclient.ErrorType(err)
				}
				continue
			}
			coll.results = append(coll.results, RepoMetadataCollectResult{
				target: target,
				org:    repo.Owner,
				repo:   repo.Name,
				stats:  reads[b][i],
			})
		}
	}
	return coll, nil
}

// readBatch reads the metadata of repos with one batched query. A repo
// GitHub answered with an error fails; one without a usable batched result
// is read again with a query of its own. It reads only fields set at
// construction, so batches can run concurrently.
func (c *RepoMetadataCollector) readBatch(ctx context.Context, repos []discovery.Repo) ([]repoStats, []error) {
	reads := make([]repoStats, len(repos))
	errs := make([]error, len(repos))
	out := runRepoBatch(ctx, c.gql, repoMetadataBatch, repos)

	for i, repo := range repos {
		switch {
		case out.failed[i] != nil:
			errs[i] = fmt.Errorf("graphql repo metadata query for %s: %w", repo.FullName, out.failed[i])
		case out.retry[i]:
			reads[i], errs[i] = c.readRepo(ctx, repo)
		default:
			reads[i], errs[i] = decodeRepoMetadata(repo, out.data[i])
		}
	}
	return reads, errs
}

// readRepo reads a repo with a query of its own.
func (c *RepoMetadataCollector) readRepo(ctx context.Context, repo discovery.Repo) (repoStats, error) {
	out := runRepoBatch(ctx, c.gql, repoMetadataBatch, []discovery.Repo{repo})
	var err error
	switch {
	case out.failed[0] != nil:
		err = out.failed[0]
	case out.reqErr != nil:
		err = out.reqErr
	case out.retry[0]:
		err = ghclient.GraphQLError{Type: errResourceLimits, Message: "no usable result for the repo"}
	}
	if err != nil {
		return repoStats{}, fmt.Errorf("graphql repo metadata query for %s: %w", repo.FullName, err)
	}
	return decodeRepoMetadata(repo, out.data[0])
}

// decodeRepoMetadata turns the JSON of one repo into its exported values.
func decodeRepoMetadata(repo discovery.Repo, raw json.RawMessage) (repoStats, error) {
	var r repoMetadataRepo
	if err := json.Unmarshal(raw, &r); err != nil {
		return repoStats{}, fmt.Errorf("decoding repo metadata query of %s: %w", repo.FullName, err)
	}
	s := repoStats{
		stars:      r.StargazerCount,
		forks:      r.ForkCount,
		watchers:   r.Watchers.TotalCount,
		visibility: repoVisibility(r.Visibility),
		archived:   r.IsArchived,
		template:   r.IsTemplate,
		languages:  map[string]int64{},
	}
	if r.DiskUsage != nil {
		b := *r.DiskUsage * bytesPerKB
		s.diskUsage = &b
	}
	if r.Languages != nil {
		for _, e := range r.Languages.Edges {
			if e.Node.Name != "" {
				s.languages[e.Node.Name] = e.Size
			}
		}
	}
	return s, nil
}

// repoVisibility maps GitHub's RepositoryVisibility to
// github.repo.visibility: the lower-case value when the registry lists it,
// private for any other, so a repo is never shown as public by mistake.
func repoVisibility(v string) string {
	v = strings.ToLower(v)
	if slices.Contains(semconv.AttrGitHubRepoVisibilityValues(), v) {
		return v
	}
	return semconv.AttrGitHubRepoVisibilityPrivate
}

// ObservableRegistration returns a metric.Callback for the repo metadata gauges.
func (c *RepoMetadataCollector) ObservableRegistration(coll *RepoMetadataCollection) metric.Callback {
	return func(_ context.Context, obs metric.Observer) error {
		if coll == nil {
			return nil
		}
		for _, r := range coll.results {
			base := []attribute.KeyValue{
				attribute.String(semconv.AttrExporterTarget, r.target),
				attribute.String(semconv.AttrVCSOwnerName, r.org),
				attribute.String(semconv.AttrVCSRepositoryName, r.repo),
			}
			withBase := metric.WithAttributes(base...)

			obs.ObserveInt64(c.stars, r.stats.stars, withBase)
			obs.ObserveInt64(c.forks, r.stats.forks, withBase)
			obs.ObserveInt64(c.watchers, r.stats.watchers, withBase)
			if r.stats.diskUsage != nil {
				obs.ObserveInt64(c.disk, *r.stats.diskUsage, withBase)
			}

			for lang, size := range r.stats.languages {
				attrs := append(slices.Clone(base), attribute.String(semconv.AttrGitHubRepoLanguage, lang))
				obs.ObserveInt64(c.language, size, metric.WithAttributes(attrs...))
			}

			info := append(slices.Clone(base),
				attribute.String(semconv.AttrGitHubRepoVisibility, r.stats.visibility),
				attribute.Bool(semconv.AttrGitHubRepoArchived, r.stats.archived),
				attribute.Bool(semconv.AttrGitHubRepoTemplate, r.stats.template))
			obs.ObserveInt64(c.info, 1, metric.WithAttributes(info...))
		}
		return nil
	}
}

// ObservableInstruments returns the observable instruments for batch RegisterCallback.
func (c *RepoMetadataCollector) ObservableInstruments() []metric.Observable {
	return []metric.Observable{c.stars, c.forks, c.watchers, c.disk, c.language, c.info}
}
