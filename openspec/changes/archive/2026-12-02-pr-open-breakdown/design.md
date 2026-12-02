# Design: open PR breakdown

## Context

`scanOpen` reads every open PR of a repo through `prQuery` and fills `prStats`, which the observable callback turns into `github.pr.count` (state × label, plus author with `collection.pr_author`), `github.pr.age` (oldest) and `github.pr.review_status`. `prQuery` is shared with `scanEvents` and has `first: 100` in its struct tag.

## Decisions

- **New gauges, not attributes on `github.pr.count`.** With N labels and A authors, `github.pr.count` has at most 2 × (N+1) series per repo (state open or draft, the label or none), times A with `collection.pr_author`. An age bucket (5) and a checks and mergeable pair (5 × 3) as attributes would multiply that by 5 and by 15: for N = 20 and A = 10 that is 420 series per repo today, 2,100 with the age bucket and 6,300 with the checks, so one repo alone passes the 2,000 attribute sets the SDK allows per instrument, and past it every new set, of every repo and target, goes to one overflow series and `github.pr.count` undercounts without an error. Separate gauges are additive (`sum` over a breakdown is the open PR count of its group), do not multiply the author, and have their own limit, so a large breakdown cannot push `github.pr.count` into overflow. Worst cases per repo, independent of A:

  - `github.pr.open.by_age`: 5 buckets × 2 states × (N+1) = 10 × (N+1), 210 for N = 20.
  - `github.pr.checks`: 5 × 3 × 2 × (N+1) = 30 × (N+1), 630 for N = 20.

  Only the combinations that occur are observed, so a repo has at most one series per (open PR, label) pair of each state, and a repo with no open PR has none. A missing series means zero.

- **Names.** `github.pr.open.by_age` counts open PRs by `github.pr.age_bucket`. It is not named after its attribute like `github.pr.review_status`: a name ending in `_bucket` is reserved by Prometheus for histogram buckets (promtool flags it, Grafana offers `histogram_quantile` on it), and it must not read as `github.pr.age`, the age in seconds of the oldest PR. `github.pr.checks` is a `{pr}` gauge with the two attributes it breaks down by. Neither needs a suffix; the registry name is the stored name.

- **One checks gauge for both attributes.** Checks state and mergeability are one question, "why is this PR not merged" (red CI, a conflict, or neither): a joint gauge answers "conflicting and green" and costs 15 series per group instead of 8, and either attribute alone is a `sum by`.

- **State and label on both**, as the issues ask; the gauges are bounded by them. `github.pr.author` is not carried: it is unbounded and the two gauges are bounded and cheap by design. `collection.pr_author` is for `github.pr.count`.

- **Drafts are counted**, under `github.pr.state="draft"`, as in `github.pr.count`: both gauges carry the state, so a query can leave them out.

- **Age buckets**: `<1d`, `1-7d`, `7-30d`, `30-90d`, `90d+`, each lower bound included and upper bound excluded (a PR of exactly 7 days is `7-30d`). `90d+` instead of `>90d` so that the label matches the half-open rule. Fixed in code: the issue allows config, but a configurable list would let a target change the cardinality and the series' meaning, and no use case needs it. The age is computed from `createdAt` when the open scan reads the PR, like `github.pr.age`; between two cycles it can be one collection interval stale, small against the 1 day of the smallest bucket.

- **`collection.pr_checks` mirrors `pr_author` and `pr_merged_by`**: top-level default `false`, per-target override, same validation and env handling. With it off, `scanOpen` and `scanEvents` use `prQuery` exactly as before, and the new gauge is never observed.

- **Own query shape and page size for the open scan with checks on.** `statusCheckRollup` makes a page much heavier, and GitHub answers a heavy page with HTTP 502 or 504. Measured against `kubernetes/kubernetes` (open PRs, oldest first, the open-scan fields plus the checks fields, three to ten pages each):

  | page size | result                                                                                                                  |
  | --------- | ----------------------------------------------------------------------------------------------------------------------- |
  | 100       | HTTP 502 after 10 to 11 s in 3 of 3 runs, on the first page twice and on the second once (the one good page took 5.9 s) |
  | 50        | 4 pages of 4 in one run took 3.7 to 9.9 s; HTTP 502 on page 2 in another run                                            |
  | 25        | 19 pages of 19 returned 200, 1.7 to 6.2 s each (typical 2 s)                                                            |

  Page size 25 is the largest tried that never failed, so the open scan with checks on pages 25 at a time. The open scan reads the same fields as today, plus the checks fields: a leaner node (no reviews, sizes or merger) passed at 100 in 4 of 4 pages, but needs a second node type and a conversion to `prNode`, which is not worth it for an opt-in setting. `scanEvents` keeps `prQuery` and its 100: it never fetches the checks fields.

- **Query construction**: `prChecksNode` embeds `prNode` and adds `mergeable` and `commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }`; `prChecksQuery` is `prQuery` with `first: 25` and that node. `paginate` takes the query by a flag and hands the visitor the node and its checks.

- **Value mapping.** `StatusState` `SUCCESS`, `FAILURE`, `PENDING`, `ERROR` map to `success`, `failure`, `pending`, `error`; `EXPECTED` (a required check that has not reported yet) maps to `pending`; no rollup (no checks on the head commit) and any value GitHub adds later map to `none`. `MergeableState` `MERGEABLE`, `CONFLICTING`, `UNKNOWN` map to `mergeable`, `conflicting`, `unknown`; any other value maps to `unknown`. `mergeable` is computed lazily by GitHub and often `UNKNOWN` on the first read; it settles on later cycles, which the docs say.

- **Permissions.** `statusCheckRollup` needs read access to commit statuses and checks; without it GitHub answers FORBIDDEN on the field and nulls the PR node, and the open scan would silently drop every PR. With `collection.pr_checks` on, `CheckPermissions` adds two requirements, `statuses: read` and `checks: read`, probed with one field under its own alias on the private repo already used, as in #118: `defaultBranchRef { target { ... on Commit { statusCheckRollup { state } } } }`, the same field on the default branch's head commit, which needs no open PR. GitHub does not document which of the two a token needs for `statusCheckRollup`, and one field cannot tell them apart, so a forbidden probe names both: the pair to grant. A GitHub App is checked against both. A classic PAT needs no change: `repo` covers them.
  As for the other fields, the probe runs on a private repo the token can see; with none, or a repo with no commits, there is nothing to check and the check passes.

- **Mocks.** The mock GitHub of the e2e and integration tests serves `mergeable` and the rollup when the query asks for them, and answers the probe.

## Risks

- Cardinality: bounded per repo as above, but a large org can still reach 2,000 attribute sets on `github.pr.checks`; documented, opt-in.
- A PR whose `mergeable` is still `UNKNOWN` is counted as `unknown` for a cycle or two.
- A page size of 25 makes the open scan of a repo with 1,000 open PRs 40 requests instead of 10 when the setting is on.
