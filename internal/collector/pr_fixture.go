package collector

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shurcooL/githubv4"
)

// ExportedPRNode is the public test-facing equivalent of prNode.
// It lets tests construct fixture PRs without depending on the internal type.
type ExportedPRNode struct {
	Number    int
	State     string // "OPEN", "CLOSED", "MERGED"
	IsDraft   bool
	CreatedAt time.Time
	// UpdatedAt defaults to the latest of CreatedAt, MergedAt and ClosedAt.
	UpdatedAt   time.Time
	MergedAt    *time.Time
	ClosedAt    *time.Time
	HeadRefName string
	Additions   int
	Deletions   int
	// Author is the GraphQL login: a GitHub App bot has no "[bot]" suffix.
	Author      string
	AuthorIsBot bool
	// MergedBy is the GraphQL login of the merger; empty means nil.
	MergedBy       string
	Labels         []string
	Reviews        []string // review states ("APPROVED", "COMMENTED", etc.)
	ReviewDecision *string
	// Mergeable is the GraphQL MergeableState, served only to the checks query.
	Mergeable string
	// ChecksState is the state of the head commit's status check rollup, e.g.
	// "SUCCESS"; empty means no rollup. Served only to the checks query.
	ChecksState string
	// Title is served only to the queries that ask for it (collection.pr_items).
	Title string
	// ApprovedAt is the submission time of the first approving review; nil
	// means none. Served only to the open scan query that asks for it.
	ApprovedAt *time.Time
}

// FixturePRClient is a GraphQLClient stub serving Nodes like the GitHub
// pullRequests connection: it honours the $states, $labels, $orderBy and
// $cursor variables and pages PageSize nodes at a time.
type FixturePRClient struct {
	Nodes []ExportedPRNode
	// PageSize defaults to the page size of the real query: 100, or 25 for
	// the checks query.
	PageSize int
	// WebURL is the web URL of the server, without a trailing slash, that
	// the repository url is built on. Defaults to https://github.com; set it
	// to a GitHub Enterprise host to serve that host's repository URLs.
	WebURL string
	// Err, when set, fails every query.
	Err error
	// FailEventScan fails queries ordered by UPDATED_AT.
	FailEventScan bool
	// BeforeQuery, when set, runs before each query is served with the
	// query's FixtureRequest and may change Nodes, e.g. to update a PR
	// between two pages.
	BeforeQuery func(req FixtureRequest)

	mu       sync.Mutex
	requests []FixtureRequest
}

// FixtureRequest records the variables of one query.
type FixtureRequest struct {
	States  []string
	Labels  []string
	OrderBy string // "CREATED_AT" or "UPDATED_AT"
	// Checks is true for the checks query, which also reads mergeable and
	// the status check rollup.
	Checks bool
	// Items is true for the queries of collection.pr_items, which also read
	// the title and, in the open scan, the first approving review.
	Items bool
	// First is the page size the query asks for.
	First int
	// Cursor is the query's $cursor, empty for the first page.
	Cursor string
}

// NewFixturePRClient creates a FixturePRClient serving the given nodes.
func NewFixturePRClient(nodes []ExportedPRNode) *FixturePRClient {
	return &FixturePRClient{Nodes: nodes}
}

// Requests returns the queries received so far.
func (f *FixturePRClient) Requests() []FixtureRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FixtureRequest(nil), f.requests...)
}

// RequestCount returns how many queries used the given order field.
func (f *FixturePRClient) RequestCount(orderBy string) int {
	n := 0
	for _, r := range f.Requests() {
		if r.OrderBy == orderBy {
			n++
		}
	}
	return n
}

// fixtureShape returns the shape of q, a PR query, and false for any other
// query.
func fixtureShape(q interface{}) (prShape, bool) {
	switch q.(type) {
	case *prQuery[prNode]:
		return shapePlain, true
	case *prHeavyQuery[prChecksNode]:
		return shapeChecks, true
	case *prQuery[prItemsNode]:
		return shapeItems, true
	case *prHeavyQuery[prScanNode]:
		return shapeChecksItems, true
	case *prQuery[prTitleNode]:
		return shapeTitle, true
	}
	return 0, false
}

// fillQuery sets the repository url and one page of nodes on q, a PR query.
func fillQuery(q interface{}, url string, nodes []prScanNode, hasNext bool, end githubv4.String) {
	switch q := q.(type) {
	case *prQuery[prNode]:
		q.Repository.URL = url
		fillConn(&q.Repository.PullRequests, nodes, func(n prScanNode) prNode { return n.prNode }, hasNext, end)
	case *prHeavyQuery[prChecksNode]:
		q.Repository.URL = url
		fillConn(&q.Repository.PullRequests, nodes, func(n prScanNode) prChecksNode {
			return prChecksNode{prNode: n.prNode, prChecksFields: n.prChecksFields}
		}, hasNext, end)
	case *prQuery[prItemsNode]:
		q.Repository.URL = url
		fillConn(&q.Repository.PullRequests, nodes, func(n prScanNode) prItemsNode {
			return prItemsNode{prNode: n.prNode, prTitleField: n.prTitleField, prApprovalField: n.prApprovalField}
		}, hasNext, end)
	case *prHeavyQuery[prScanNode]:
		q.Repository.URL = url
		fillConn(&q.Repository.PullRequests, nodes, func(n prScanNode) prScanNode { return n }, hasNext, end)
	case *prQuery[prTitleNode]:
		q.Repository.URL = url
		fillConn(&q.Repository.PullRequests, nodes, func(n prScanNode) prTitleNode {
			return prTitleNode{prNode: n.prNode, prTitleField: n.prTitleField}
		}, hasNext, end)
	}
}

func fillConn[N any](c *prConn[N], nodes []prScanNode, from func(prScanNode) N, hasNext bool, end githubv4.String) {
	c.Nodes = make([]N, len(nodes))
	for i, n := range nodes {
		c.Nodes[i] = from(n)
	}
	c.PageInfo = pageInfo{HasNextPage: hasNext, EndCursor: end}
}

// Query fills q, a PR query of any shape, with one page of matching fixture
// nodes.
func (f *FixturePRClient) Query(_ context.Context, q interface{}, vars map[string]interface{}) error {
	shape, ok := fixtureShape(q)
	if !ok {
		return nil
	}

	checks := shape == shapeChecks || shape == shapeChecksItems
	req := FixtureRequest{
		Checks: checks,
		Items:  shape == shapeItems || shape == shapeChecksItems || shape == shapeTitle,
		First:  prPageSize,
	}
	if checks {
		req.First = prChecksPageSize
	}
	if s, _ := vars["states"].(*[]githubv4.PullRequestState); s != nil {
		for _, st := range *s {
			req.States = append(req.States, string(st))
		}
	}
	if l, _ := vars["labels"].(*[]githubv4.String); l != nil {
		for _, name := range *l {
			req.Labels = append(req.Labels, string(name))
		}
	}
	order, _ := vars["orderBy"].(githubv4.IssueOrder)
	req.OrderBy = string(order.Field)
	if c, _ := vars["cursor"].(*githubv4.String); c != nil {
		req.Cursor = string(*c)
	}

	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()

	if f.BeforeQuery != nil {
		f.BeforeQuery(req)
	}

	if f.Err != nil {
		return f.Err
	}
	if f.FailEventScan && order.Field == githubv4.IssueOrderFieldUpdatedAt {
		return errFixtureEventScan
	}

	var matched []prScanNode
	for _, n := range f.Nodes {
		if len(req.States) > 0 && !containsFold(req.States, n.State) {
			continue
		}
		if len(req.Labels) > 0 && !anyFold(req.Labels, n.Labels) {
			continue
		}
		matched = append(matched, toScanNode(n))
	}

	sort.SliceStable(matched, func(i, j int) bool {
		a, b := matched[i].prNode, matched[j].prNode
		if order.Field == githubv4.IssueOrderFieldUpdatedAt {
			if order.Direction == githubv4.OrderDirectionAsc {
				return a.UpdatedAt.Before(b.UpdatedAt)
			}
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		if order.Direction == githubv4.OrderDirectionDesc {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.CreatedAt.Before(b.CreatedAt)
	})

	offset := 0
	if c, _ := vars["cursor"].(*githubv4.String); c != nil {
		offset, _ = strconv.Atoi(string(*c))
	}
	size := f.PageSize
	if size <= 0 {
		size = req.First
	}
	end := min(offset+size, len(matched))
	if offset > end {
		offset = end
	}

	hasNext := end < len(matched)
	endCursor := githubv4.String(strconv.Itoa(end))
	webURL := f.WebURL
	if webURL == "" {
		webURL = "https://github.com"
	}
	owner, _ := vars["owner"].(githubv4.String)
	name, _ := vars["name"].(githubv4.String)
	repoURL := webURL + "/" + string(owner) + "/" + string(name)
	fillQuery(q, repoURL, matched[offset:end], hasNext, endCursor)
	return nil
}

type fixtureError string

func (e fixtureError) Error() string { return string(e) }

const errFixtureEventScan = fixtureError("fixture: event scan failed")

// toScanNode returns the fields of every shape; fillQuery keeps those the
// query asks for.
func toScanNode(n ExportedPRNode) prScanNode {
	node := prScanNode{prNode: toPRNode(n), prChecksFields: prChecksFields{Mergeable: n.Mergeable}}
	node.Title = n.Title
	if n.ApprovedAt != nil {
		node.Approved.Nodes = append(node.Approved.Nodes, struct{ SubmittedAt time.Time }{*n.ApprovedAt})
	}
	if n.ChecksState != "" {
		node.Commits.Nodes = append(node.Commits.Nodes, struct {
			Commit struct {
				StatusCheckRollup *struct{ State string }
			}
		}{})
		node.Commits.Nodes[0].Commit.StatusCheckRollup = &struct{ State string }{State: n.ChecksState}
	}
	return node
}

func toPRNode(n ExportedPRNode) prNode {
	node := prNode{
		Number:         n.Number,
		State:          n.State,
		IsDraft:        n.IsDraft,
		CreatedAt:      n.CreatedAt,
		UpdatedAt:      n.UpdatedAt,
		MergedAt:       n.MergedAt,
		ClosedAt:       n.ClosedAt,
		HeadRefName:    n.HeadRefName,
		Additions:      n.Additions,
		Deletions:      n.Deletions,
		ReviewDecision: n.ReviewDecision,
	}
	if node.UpdatedAt.IsZero() {
		node.UpdatedAt = n.CreatedAt
		for _, t := range []*time.Time{n.MergedAt, n.ClosedAt} {
			if t != nil && t.After(node.UpdatedAt) {
				node.UpdatedAt = *t
			}
		}
	}
	if n.Author != "" {
		typename := "User"
		if n.AuthorIsBot {
			typename = "Bot"
		}
		node.Author = &struct {
			Typename string `graphql:"__typename"`
			Login    string
		}{Typename: typename, Login: n.Author}
	}
	if n.MergedBy != "" {
		node.MergedBy = &struct{ Login string }{Login: n.MergedBy}
	}
	for _, l := range n.Labels {
		node.Labels.Nodes = append(node.Labels.Nodes, struct{ Name string }{Name: l})
	}
	for _, r := range n.Reviews {
		node.Reviews.Nodes = append(node.Reviews.Nodes, struct{ State string }{State: r})
	}
	return node
}

func containsFold(items []string, s string) bool {
	for _, it := range items {
		if strings.EqualFold(it, s) {
			return true
		}
	}
	return false
}

func anyFold(want, have []string) bool {
	for _, h := range have {
		if containsFold(want, h) {
			return true
		}
	}
	return false
}
