package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	ghclient "github.com/gjed/github-activity-exporter/internal/github"
)

// ExportedAlert is a fixture open Dependabot alert for FixtureAlertClient.
type ExportedAlert struct {
	// Severity is GitHub's SecurityAdvisorySeverity (CRITICAL, HIGH,
	// MODERATE, LOW, UNKNOWN); empty serves a null securityVulnerability.
	Severity string
	// Ecosystem is GitHub's SecurityAdvisoryEcosystem (NPM, GO, ...); empty
	// serves a null package.
	Ecosystem string
	// Scope is RUNTIME or DEVELOPMENT; empty serves a null dependencyScope.
	Scope     string
	CreatedAt time.Time
}

// FixtureAlertRepo is a repo of FixtureAlertClient.
type FixtureAlertRepo struct {
	// Disabled serves hasVulnerabilityAlertsEnabled false.
	Disabled bool
	// Alerts are the repo's open alerts.
	Alerts []ExportedAlert
}

// FixtureAlertRequest is one batched query FixtureAlertClient received.
type FixtureAlertRequest struct {
	// Query is the query text.
	Query string
	// Repos are the names of the batch's repos, in alias order.
	Repos []string
	// Cursor is the $cursor variable, empty for a first page.
	Cursor string
}

// FixtureAlertClient is a RawGraphQLClient stub for the Dependabot alert
// query: every alias r<i> gets the repo named $n<i> of Repos, with its open
// alerts PageSize at a time after $cursor.
type FixtureAlertClient struct {
	// Repos maps a repo name to its alerts. A repo not listed answers
	// NOT_FOUND.
	Repos map[string]FixtureAlertRepo
	// PageSize defaults to 100, the page size of the real query.
	PageSize int
	// AliasErrors maps a repo name to the GraphQL error type its alias gets:
	// FORBIDDEN, as GitHub answers a field the credential cannot read, nulls
	// the alias and names vulnerabilityAlerts in the error path; any other
	// type nulls the alias.
	AliasErrors map[string]string
	// NullAlerts names repos whose vulnerabilityAlerts is null with no error.
	NullAlerts map[string]bool
	// BatchResourceLimits names repos that exceed the query's resource limits
	// when read in a batch of more than one repo.
	BatchResourceLimits map[string]bool
	// PathlessErrorAtCursor, when set, answers the query for that $cursor
	// with a GraphQL error that has no path and no data, as GitHub does for a
	// timeout.
	PathlessErrorAtCursor string
	// Err, when set, fails every request as a whole.
	Err error

	mu       sync.Mutex
	requests []FixtureAlertRequest
}

// Requests returns the queries received so far.
func (f *FixtureAlertClient) Requests() []FixtureAlertRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FixtureAlertRequest(nil), f.requests...)
}

// QueryRaw serves one batched Dependabot alert query.
func (f *FixtureAlertClient) QueryRaw(_ context.Context, query string, vars map[string]any) (*ghclient.RawResponse, error) {
	var names []string
	for i := 0; vars["o"+strconv.Itoa(i)] != nil; i++ {
		name, _ := vars["n"+strconv.Itoa(i)].(string)
		names = append(names, name)
	}
	cursor, _ := vars["cursor"].(string)
	f.mu.Lock()
	f.requests = append(f.requests, FixtureAlertRequest{Query: query, Repos: names, Cursor: cursor})
	f.mu.Unlock()
	if f.Err != nil {
		return nil, f.Err
	}

	resp := &ghclient.RawResponse{Data: map[string]json.RawMessage{}}
	if f.PathlessErrorAtCursor != "" && cursor == f.PathlessErrorAtCursor {
		resp.Errors = append(resp.Errors, ghclient.GraphQLError{Message: "Something went wrong while executing your query. This may be the result of a timeout"})
		return resp, nil
	}
	for i, name := range names {
		alias := "r" + strconv.Itoa(i)
		repo, ok := f.Repos[name]
		var data any
		switch typ := f.AliasErrors[name]; {
		case !ok:
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: "NOT_FOUND", Path: []any{alias}, Message: "Could not resolve to a Repository with the name '" + name + "'."})
		case typ == errTypeForbidden:
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: typ, Path: []any{alias, "vulnerabilityAlerts"}, Message: "Resource not accessible by personal access token"})
		case typ != "":
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: typ, Path: []any{alias}, Message: "fixture: " + typ})
		case f.BatchResourceLimits[name] && len(names) > 1:
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: errResourceLimits, Path: []any{alias, "vulnerabilityAlerts"}, Message: "Resource limits for this query exceeded."})
			data = map[string]any{"hasVulnerabilityAlertsEnabled": !repo.Disabled, "vulnerabilityAlerts": nil}
		default:
			page, err := f.page(repo, name, cursor)
			if err != nil {
				return nil, err
			}
			data = page
		}
		b, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		resp.Data[alias] = b
	}
	return resp, nil
}

// page serves one page of repo's alerts after cursor ("c<offset>").
func (f *FixtureAlertClient) page(repo FixtureAlertRepo, name, cursor string) (map[string]any, error) {
	size := f.PageSize
	if size <= 0 {
		size = dependabotPageSize
	}
	start := 0
	if cursor != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(cursor, "c"))
		if err != nil || !strings.HasPrefix(cursor, "c") {
			return nil, fmt.Errorf("fixture: bad cursor %q", cursor)
		}
		start = n
	}
	end := min(start+size, len(repo.Alerts))
	nodes := make([]map[string]any, 0, end-start)
	for _, a := range repo.Alerts[min(start, end):end] {
		node := map[string]any{"createdAt": a.CreatedAt.UTC().Format(time.RFC3339), "dependencyScope": nil, "securityVulnerability": nil}
		if a.Scope != "" {
			node["dependencyScope"] = a.Scope
		}
		if a.Severity != "" {
			var pkg any
			if a.Ecosystem != "" {
				pkg = map[string]any{"ecosystem": a.Ecosystem}
			}
			node["securityVulnerability"] = map[string]any{"severity": a.Severity, "package": pkg}
		}
		nodes = append(nodes, node)
	}
	var alerts any
	if !f.NullAlerts[name] {
		alerts = map[string]any{
			"nodes":    nodes,
			"pageInfo": map[string]any{"hasNextPage": end < len(repo.Alerts), "endCursor": "c" + strconv.Itoa(end)},
		}
	}
	return map[string]any{"hasVulnerabilityAlertsEnabled": !repo.Disabled, "vulnerabilityAlerts": alerts}, nil
}
