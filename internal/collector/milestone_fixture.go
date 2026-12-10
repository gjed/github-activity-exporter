package collector

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	ghclient "github.com/gjed/github-activity-exporter/internal/github"
)

// FixtureMilestone is a milestone of FixtureMilestoneClient.
type FixtureMilestone struct {
	Number int64
	Title  string
	// DueOn is the due date; the zero time serves null.
	DueOn time.Time
	// ClosedAt is when the milestone closed; the zero time makes it open.
	ClosedAt time.Time
	// UpdatedAt is when the milestone last changed; the zero time serves
	// ClosedAt.
	UpdatedAt time.Time

	OpenIssues, ClosedIssues      int64
	OpenPRs, MergedPRs, ClosedPRs int64
}

// FixtureMilestoneRepo is a repo of FixtureMilestoneClient.
type FixtureMilestoneRepo struct {
	// Milestones are all the repo's milestones, open and closed, in any order.
	Milestones []FixtureMilestone
}

// FixtureMilestoneRequest is one batched query FixtureMilestoneClient received.
type FixtureMilestoneRequest struct {
	// Query is the query text.
	Query string
	// Repos are the names of the batch's repos, in alias order.
	Repos []string
	// Closed is true for the read of closed milestones, false for the read of
	// open ones.
	Closed bool
	// Cursor is the $cursor variable, empty for a first page.
	Cursor string
}

// FixtureMilestoneClient is a RawGraphQLClient stub for the milestone
// queries: every alias r<i> gets the repo named $n<i> of Repos. The open read
// serves its open milestones in number order and the update time of the most
// recently updated closed one; the closed read serves the closed milestones,
// the most recently updated first, as the real queries do.
type FixtureMilestoneClient struct {
	// Repos maps a repo name to its milestones. A repo not listed answers
	// NOT_FOUND.
	Repos map[string]FixtureMilestoneRepo
	// OpenPageSize and ClosedPageSize default to the page sizes of the real
	// queries.
	OpenPageSize, ClosedPageSize int
	// AliasErrors maps a repo name to the GraphQL error type its alias gets
	// in the open read, and ClosedAliasErrors in the closed read.
	AliasErrors, ClosedAliasErrors map[string]string
	// BatchResourceLimits names repos that exceed the query's resource limits
	// when read in a batch of more than one repo.
	BatchResourceLimits map[string]bool
	// Err, when set, fails every request as a whole.
	Err error

	mu       sync.Mutex
	requests []FixtureMilestoneRequest
}

// Requests returns the queries received so far.
func (f *FixtureMilestoneClient) Requests() []FixtureMilestoneRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FixtureMilestoneRequest(nil), f.requests...)
}

// QueryRaw serves one batched milestone query.
func (f *FixtureMilestoneClient) QueryRaw(_ context.Context, query string, vars map[string]any) (*ghclient.RawResponse, error) {
	var names []string
	for i := 0; vars["o"+strconv.Itoa(i)] != nil; i++ {
		name, _ := vars["n"+strconv.Itoa(i)].(string)
		names = append(names, name)
	}
	cursor, _ := vars["cursor"].(string)
	closed := strings.Contains(query, "query "+milestoneClosedBatch.name+"(")
	f.mu.Lock()
	f.requests = append(f.requests, FixtureMilestoneRequest{Query: query, Repos: names, Closed: closed, Cursor: cursor})
	f.mu.Unlock()
	if f.Err != nil {
		return nil, f.Err
	}

	errTypes := f.AliasErrors
	if closed {
		errTypes = f.ClosedAliasErrors
	}
	resp := &ghclient.RawResponse{Data: map[string]json.RawMessage{}}
	for i, name := range names {
		alias := "r" + strconv.Itoa(i)
		repo, ok := f.Repos[name]
		var data any
		switch typ := errTypes[name]; {
		case !ok:
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: "NOT_FOUND", Path: []any{alias}, Message: "Could not resolve to a Repository with the name '" + name + "'."})
		case typ != "":
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: typ, Path: []any{alias}, Message: "fixture: " + typ})
		case f.BatchResourceLimits[name] && len(names) > 1:
			resp.Errors = append(resp.Errors, ghclient.GraphQLError{Type: errResourceLimits, Path: []any{alias, "milestones"}, Message: "Resource limits for this query exceeded."})
		default:
			page, err := f.serve(repo, closed, cursor)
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

// serve is the repo as the open or closed query's selection returns it, one
// page after cursor ("c<offset>").
func (f *FixtureMilestoneClient) serve(repo FixtureMilestoneRepo, closed bool, cursor string) (map[string]any, error) {
	var open, done []FixtureMilestone
	for _, m := range repo.Milestones {
		if m.ClosedAt.IsZero() {
			open = append(open, m)
		} else {
			done = append(done, m)
		}
	}
	slices.SortStableFunc(open, func(a, b FixtureMilestone) int { return cmp.Compare(a.Number, b.Number) })
	slices.SortStableFunc(done, func(a, b FixtureMilestone) int { return b.updated().Compare(a.updated()) })

	list, size := open, cmp.Or(f.OpenPageSize, milestoneOpenPageSize)
	if closed {
		list, size = done, cmp.Or(f.ClosedPageSize, milestoneClosedPageSize)
	}
	start := 0
	if cursor != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(cursor, "c"))
		if err != nil || !strings.HasPrefix(cursor, "c") {
			return nil, fmt.Errorf("fixture: bad cursor %q", cursor)
		}
		start = n
	}
	end := min(start+size, len(list))
	nodes := make([]map[string]any, 0, end-start)
	for _, m := range list[min(start, end):end] {
		nodes = append(nodes, m.serve())
	}
	data := map[string]any{"milestones": map[string]any{
		"nodes":    nodes,
		"pageInfo": map[string]any{"hasNextPage": end < len(list), "endCursor": "c" + strconv.Itoa(end)},
	}}
	if !closed {
		latest := []map[string]any{}
		if len(done) > 0 {
			latest = append(latest, map[string]any{"updatedAt": done[0].updated().UTC().Format(time.RFC3339)})
		}
		data["latestClosed"] = map[string]any{"nodes": latest}
	}
	return data, nil
}

func (m FixtureMilestone) updated() time.Time {
	if m.UpdatedAt.IsZero() {
		return m.ClosedAt
	}
	return m.UpdatedAt
}

// serve is the milestone as the query's selection returns it.
func (m FixtureMilestone) serve() map[string]any {
	var due, closedAt any
	if !m.DueOn.IsZero() {
		due = m.DueOn.UTC().Format(time.RFC3339)
	}
	if !m.ClosedAt.IsZero() {
		closedAt = m.ClosedAt.UTC().Format(time.RFC3339)
	}
	updated := m.updated()
	if updated.IsZero() {
		updated = time.Now()
	}
	total := func(n int64) map[string]any { return map[string]any{"totalCount": n} }
	return map[string]any{
		"number":       m.Number,
		"title":        m.Title,
		"dueOn":        due,
		"closedAt":     closedAt,
		"updatedAt":    updated.UTC().Format(time.RFC3339),
		"openIssues":   total(m.OpenIssues),
		"closedIssues": total(m.ClosedIssues),
		"openPRs":      total(m.OpenPRs),
		"mergedPRs":    total(m.MergedPRs),
		"closedPRs":    total(m.ClosedPRs),
	}
}
