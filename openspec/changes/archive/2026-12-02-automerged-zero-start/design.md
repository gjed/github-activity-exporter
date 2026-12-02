## Context

`recordEvents` adds each repo's window events to the counters, always, even with zero, except `github.pr.automerged`, which is guarded by `n.automerged > 0`.

## Decisions

- **Drop the guard**: `github.pr.automerged` is added with `eventCounts.automerged` every cycle for the same keys as the other three counters. No new code path, no carried state: unlike `github.pr.merged_by`, its attributes are known before the first event.
- **Series unchanged otherwise**: `recordMergers` and the open scan are untouched; `github.pr.automerged` still never carries the merger.
- **Remaining loss**: with `collection.pr_author`, an author's first events in a repo with no open PR there still create its series at their own value. The totals note keeps that clause.
- **e2e bound**: with no batch lost, the automerged total in the summary check is bounded by what remains: events are added up to one collection interval after they happen, and `increase()` extrapolates to the range edges. The bound is stated in the test.

## Risks

- A series that exists at zero for repos with no automerges at all: one series per repo (and per author with an open PR or an event when `collection.pr_author` is on), as the other three counters already have.
