package collector

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"sync"

	ghclient "github.com/gjed/github-activity-exporter/internal/github"
)

// FixtureLanguage is a language of a FixtureRepoMetadata.
type FixtureLanguage struct {
	Name string
	// Size is the bytes of code GitHub counts for the language.
	Size int64
}

// FixtureRepoMetadata is a repo of FixtureRepoMetadataClient.
type FixtureRepoMetadata struct {
	Stars, Forks, Watchers int64
	// DiskUsageKB is GraphQL's diskUsage; NullDiskUsage serves null instead.
	DiskUsageKB   int64
	NullDiskUsage bool
	// Visibility is GitHub's RepositoryVisibility: PUBLIC, PRIVATE or INTERNAL.
	Visibility string
	Archived   bool
	Template   bool
	// Languages are all the repo's languages, in any order; the client
	// serves the 10 largest, as the query asks.
	Languages []FixtureLanguage
	// NullLanguages serves a null languages connection.
	NullLanguages bool
}

// FixtureRepoMetadataRequest is one batched query FixtureRepoMetadataClient received.
type FixtureRepoMetadataRequest struct {
	// Query is the query text.
	Query string
	// Repos are the names of the batch's repos, in alias order.
	Repos []string
}

// FixtureRepoMetadataClient is a RawGraphQLClient stub for the repo metadata
// query: every alias r<i> gets the repo named $n<i> of Repos.
type FixtureRepoMetadataClient struct {
	// Repos maps a repo name to its metadata. A repo not listed answers
	// NOT_FOUND.
	Repos map[string]FixtureRepoMetadata
	// AliasErrors maps a repo name to the GraphQL error type its alias gets.
	AliasErrors map[string]string
	// BatchResourceLimits names repos that exceed the query's resource limits
	// when read in a batch of more than one repo.
	BatchResourceLimits map[string]bool
	// Err, when set, fails every request as a whole.
	Err error

	mu       sync.Mutex
	requests []FixtureRepoMetadataRequest
}

// Requests returns the queries received so far.
func (f *FixtureRepoMetadataClient) Requests() []FixtureRepoMetadataRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FixtureRepoMetadataRequest(nil), f.requests...)
}

// QueryRaw serves one batched repo metadata query.
func (f *FixtureRepoMetadataClient) QueryRaw(_ context.Context, query string, vars map[string]any) (*ghclient.RawResponse, error) {
	var names []string
	for i := 0; vars["o"+strconv.Itoa(i)] != nil; i++ {
		name, _ := vars["n"+strconv.Itoa(i)].(string)
		names = append(names, name)
	}
	f.mu.Lock()
	f.requests = append(f.requests, FixtureRepoMetadataRequest{Query: query, Repos: names})
	f.mu.Unlock()
	if f.Err != nil {
		return nil, f.Err
	}

	resp := &ghclient.RawResponse{Data: map[string]json.RawMessage{}}
	for i, name := range names {
		alias := "r" + strconv.Itoa(i)
		repo, ok := f.Repos[name]
		var data any
		switch typ := f.AliasErrors[name]; {
		case !ok:
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: "NOT_FOUND", Path: []any{alias}, Message: "Could not resolve to a Repository with the name '" + name + "'."})
		case typ != "":
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: typ, Path: []any{alias}, Message: "fixture: " + typ})
		case f.BatchResourceLimits[name] && len(names) > 1:
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: errResourceLimits, Path: []any{alias, "languages"}, Message: "Resource limits for this query exceeded."})
		default:
			data = repo.serve()
		}
		b, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		resp.Data[alias] = b
	}
	return resp, nil
}

// serve is the repo as the query's selection returns it.
func (r FixtureRepoMetadata) serve() map[string]any {
	var disk any
	if !r.NullDiskUsage {
		disk = r.DiskUsageKB
	}
	langs := slices.Clone(r.Languages)
	slices.SortStableFunc(langs, func(a, b FixtureLanguage) int { return cmp.Compare(b.Size, a.Size) })
	edges := []map[string]any{}
	for _, l := range langs[:min(len(langs), 10)] {
		edges = append(edges, map[string]any{"size": l.Size, "node": map[string]any{"name": l.Name}})
	}
	var languages any
	if !r.NullLanguages {
		languages = map[string]any{"edges": edges}
	}
	return map[string]any{
		"stargazerCount": r.Stars,
		"forkCount":      r.Forks,
		"watchers":       map[string]any{"totalCount": r.Watchers},
		"diskUsage":      disk,
		"visibility":     r.Visibility,
		"isArchived":     r.Archived,
		"isTemplate":     r.Template,
		"languages":      languages,
	}
}
