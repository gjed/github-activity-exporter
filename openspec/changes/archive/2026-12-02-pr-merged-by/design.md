## Context

`collection.pr_author` (#132) adds `github.pr.author` to the PR counters, the open PR gauge and the histograms. `prEvents.byAuthor` counts the events of one repo and window per author; `recordEvents` adds them to the counters, always, even with zero.

## Decisions

- **Own switch, not `pr_author`**: the merger is a second unbounded dimension, and multiplying every merged series by it is a cardinality decision of its own. `collection.pr_merged_by` mirrors `collection.pr_author` (top-level default `false`, per-target override, same validation and env handling).
- **Only `github.pr.merged`**: the issue asks for the merger on `merged` and "possibly" `automerged`. `automerged` is not given it: it is a proxy (merged with no approving review), and for an automerge GitHub reports as merger the user who enabled it, or a bot, which does not answer who merges. The merger is available on `github.pr.merged`, and a second broken-down counter would double the series. `created` and `closed` have no merger; the histograms are unaffected.
- **The label is not added**: a PR can carry several labels, and one `github.pr.merged` increment per label would make `sum()` over the counter count a PR several times. `github.pr.author` already separates Renovate PRs from the rest.
- **Login verbatim**: `github.pr.merged_by` is the GraphQL login, like `github.pr.author`, so the two attributes compare with each other (a Renovate app is `renovate` in both; a bot merger such as `github-actions` has no `[bot]` suffix). The `authors` filter and its `[bot]` normalisation concern the PR author only, so no `__typename` is fetched for the merger.
- **Null merger**: `mergedBy` is null for a deleted account. That PR is recorded on the series without the attribute, as a deleted author is.
- **Data shape**: `prEvents` gains a `mergers` count keyed by (author, merger) for the merges that have a merger. `eventCounts.merged` keeps counting the merges with none, so with the setting off (merger always empty) the series and values are those of before. Created, closed and automerged stay per author.
- **Zero guarantee**: `github.pr.merged` is still added to at every successful cycle for the series that exist today: without `merged_by`, for the series without the author and each author with an open PR or an event. With the setting on, a series with `merged_by` cannot be created before its first merge, and one that starts at 1 is invisible to `rate()`, so merges would be lost from the existing `sum(rate(...))` panels after every restart (review of the PR). `recordEvents` therefore creates the series at zero in the cycle that reads the merger's first merge in a repo and carries that merge to the next cycle: totals are exact, the first merge of each merger is a cycle late and keeps its attribution. The collector keeps the known series and the carried counts per repo. The series without `merged_by` then only grows for deleted merger accounts.
- **Overflow**: the per-instrument limit of 2,000 attribute sets already documented for `github.pr.author` applies to `github.pr.merged`; the docs say so.

## Risks

- Cardinality: one series per merger per repo, times the authors with `collection.pr_author`; opt-in, documented.
- A merge carried to the next cycle is lost if the exporter stops in between.
- A query that selects one repo series of `github.pr.merged` must aggregate with the setting on; documented like the author case.
