# Metrics

All metric names and attributes are defined in the OTel registry at [`registry/`](../registry/).

| Metric                                      | Instrument    | Description                                          |
| ------------------------------------------- | ------------- | ---------------------------------------------------- |
| `vcs.change.count`                          | UpDownCounter | Open PR count by repo, state (open, wip) and label   |
| `github.pr.age`                             | Gauge         | Age in seconds of the oldest open PR per repo        |
| `github.pr.created`                         | Counter       | PRs created                                          |
| `github.pr.merged`                          | Counter       | PRs merged                                           |
| `github.pr.closed`                          | Counter       | PRs closed without merge                             |
| `github.pr.close.duration`                  | Histogram     | Time from open to close/merge                        |
| `github.pr.lines.added`                     | Histogram     | Lines added per merged or closed PR                  |
| `github.pr.lines.removed`                   | Histogram     | Lines removed per merged or closed PR                |
| `github.pr.automerged`                      | Counter       | PRs merged with no human approval                    |
| `github.pr.review_status`                   | Gauge         | Open PR count by review decision state               |
| `github.pr.open.by_age`                     | Gauge         | Open PR count by age bucket, state and label         |
| `github.pr.checks`                          | Gauge         | Open PR count by checks state and mergeability       |
| `github.dependabot.alert.count`             | Gauge         | Open Dependabot alerts by severity, ecosystem, scope |
| `github.dependabot.alert.age`               | Gauge         | Age in seconds of the oldest open alert per severity |
| `github.dependabot.alerts.enabled`          | Gauge         | 1 if the repo has Dependabot alerts on and readable  |
| `github.issue.count`                        | UpDownCounter | Issue count by repo, state, and label                |
| `github.issue.age`                          | Gauge         | Age in seconds of the oldest open issue per repo     |
| `github.repo.stars`                         | Gauge         | Stars per repo                                       |
| `github.repo.forks`                         | Gauge         | Forks per repo                                       |
| `github.repo.watchers`                      | Gauge         | Watchers (subscribers) per repo                      |
| `github.repo.disk.usage`                    | Gauge         | Disk space per repo in bytes                         |
| `github.repo.language.size`                 | Gauge         | Bytes per language, the 10 largest of each repo      |
| `github.repo.info`                          | Gauge         | 1 per repo, by visibility, archived and template     |
| `github.milestone.items`                    | Gauge         | Issues and PRs per milestone, by kind and state      |
| `github.milestone.due`                      | Gauge         | Due date of a milestone, Unix seconds                |
| `renovate.dashboard.queue`                  | Gauge         | Renovate dashboard PRs by queue state                |
| `github_exporter.scrape.duration`           | Histogram     | Collection cycle duration in seconds                 |
| `github_exporter.scrape.overruns`           | Counter       | Cycles longer than `collection_interval`             |
| `github_exporter.api.errors`                | Counter       | GitHub API errors by target and endpoint             |
| `github_exporter.api.secondary_rate_limits` | Counter       | GitHub secondary rate limit responses by target      |
| `github_exporter.otlp.errors`               | Counter       | OTLP push failures                                   |

## PR events

Each cycle the exporter reads every open PR of a repo, with no limit, for `vcs.change.count`, `github.pr.age`, `github.pr.review_status`, `github.pr.open.by_age` and, with `collection.pr_checks`, `github.pr.checks`. It then reads PRs by last update, newest first, back to the start of the previous cycle's window, and counts the events of the selected PRs that it has not counted yet:

- `github.pr.created`, `github.pr.merged`, `github.pr.closed` (closed without merge; merged PRs count only in `github.pr.merged`), `github.pr.close.duration`, `github.pr.lines.added`, `github.pr.lines.removed` and `github.pr.automerged`.
- The window runs from the start of the repo's previous successful cycle, capped at 30 days back, to the start of the current cycle. Each event is counted once; a PR updated while the scan pages, and so missed, is counted by the next cycle.
- A repo's first cycle records no events, but `github.pr.created`, `github.pr.merged`, `github.pr.closed` and `github.pr.automerged` are added to at zero every cycle, so their series exist from that cycle and `rate()` and `increase()` count every later event. With `collection.pr_author`, an author's series is created in the first cycle where the author has an open PR or an event in the repo; when an event creates it, `increase()` does not count that event. A failed cycle records none and the next successful cycle covers the gap.
- Counters reset when the exporter restarts. Events that happen while it is down are not counted.

Rates, globally and per repo:

```promql
sum(rate({"github.pr.merged"}[1h]))
sum by ("vcs.owner.name", "vcs.repository.name") (increase({"github.pr.created"}[1d]))
```

Closed and merged totals are not exported as gauges. Use `increase({"github.pr.merged"}[30d])` instead of `{"vcs.change.count", "vcs.change.state"="merged"}`.

## PR size and author

`github.pr.lines.added` and `github.pr.lines.removed` record the additions and deletions GitHub reports for each merged or closed PR, on the same event as `github.pr.close.duration`, so each PR is recorded once. The values come with the event scan's query: no extra request, no extra GraphQL points. Bucket boundaries, shared by both: 0, 10, 50, 100, 250, 500, 1000, 2500, 5000, 10000 lines.

```promql
histogram_quantile(0.9, sum by (le, "vcs.repository.name") (rate({"github.pr.lines.added_bucket"}[1d])))
```

`collection.pr_author: true` (top level for every target, or per target under `targets[].collection`) adds `github.pr.author` to `vcs.change.count`, `github.pr.created`, `github.pr.merged`, `github.pr.closed`, `github.pr.automerged`, `github.pr.lines.added`, `github.pr.lines.removed` and `github.pr.close.duration`. It is off by default; with it off no PR metric carries the attribute and the series are the same as without the setting. `github.pr.age` and `github.pr.review_status` never carry it.

The value is the login the GraphQL API returns. For a GitHub App bot that is the app name without the `[bot]` suffix of its REST login: the Renovate app is recorded as `github.pr.author="renovate"`, though the `authors` filter selects it as `renovate[bot]`. A self-hosted bot that runs as a user account (for example `renovate-bot`) has the same login in both. A PR whose author account was deleted is recorded without the attribute.

On `vcs.change.count` every series of a repo (each state and label) is split by author, so `sum by ("vcs.change.state")` over it is unchanged. The counters are added to at zero every cycle, so a series exists before its first event: with the setting on, that holds for the series without the attribute and for each author with an open PR in the repo or an event in the window. An author whose first event comes with no open PR creates the series at its own value, which `rate()` and `increase()` do not count.

**Upgrade note.** Before this setting covered counters and the gauge, a target that already set `collection.pr_author` recorded `vcs.change.count` and the `github.pr.created`, `github.pr.merged`, `github.pr.closed` and `github.pr.automerged` counters without the author. They are now split by `github.pr.author`, and the series without it only grow for deleted accounts. A query or alert that selects one repo series must aggregate, for example `sum by ("vcs.owner.name", "vcs.repository.name") (increase({"github.pr.merged"}[7d]))`; `increase({"github.pr.merged", "vcs.repository.name"="x"}[7d]) == 0` no longer matches the repo's total.

Each author splits every repo's histogram series. A histogram is 13 series per attribute set (11 buckets, `_sum`, `_count`; 12 for `github.pr.close.duration`), so the setting adds 38 histogram series per author and repo pair that merges or closes a PR, up to 4 counter series (created, merged, closed, automerged) per author and repo pair, each created at zero for an author with an open PR in the repo, and one `vcs.change.count` series per state and label for each author with open PRs in a repo. On one org of 392 repos, the 511 pairs seen in 30 days took the three histograms from 6,422 series to 19,418. Pairs are kept until the exporter restarts, not only for 30 days. Past 2,000 attribute sets on one instrument, counted across all targets of the process (the default of `export.cardinality_limit`, which raises it for every instrument), the OpenTelemetry SDK records every new set in a single `otel.metric.overflow="true"` series with no other attribute: no author, target, org, repo or state. The limit applies to every instrument, so it covers `vcs.change.count` and the four PR counters as well as the histograms. A new author's counter increments and open PR counts then go to that series, and the by-repo and by-state PR panels undercount without an error. `vcs.change.count` has an attribute set per repo, state, label and author, so on a large org it can reach the limit before the histograms do. A target with the setting on can push the other targets' PR metrics into that series.

## PR merger

`collection.pr_merged_by: true` (top level for every target, or per target under `targets[].collection`) adds `github.pr.merged_by`, the login of the user who merged the PR, to `github.pr.merged`. It is off by default, and independent of `collection.pr_author`; with it off no metric carries the attribute and the series are the same as without the setting. No other metric carries it: `github.pr.automerged` does not, because for an automerge GitHub reports the user who enabled it or a bot, and `github.pr.merged` already answers who merges. The PR's label is not on `github.pr.merged` either: a PR can have several labels, and one increment per label would make `sum()` over the counter count a PR more than once. With `collection.pr_author` on, `github.pr.author` separates the PRs of a bot such as Renovate from the rest.

The value is the login the GraphQL API returns, in the same form as `github.pr.author`, so the two compare: a bot that merges, such as `github-actions`, has no `[bot]` suffix. A PR whose merger account was deleted is recorded without the attribute.

```promql
sum by ("github.pr.merged_by") (increase({"github.pr.merged", "github.pr.author"="renovate"}[30d]))
```

With the setting on, `github.pr.merged` is split by merger. The series without the attribute are added to at zero every cycle, as before, and only grow for deleted merger accounts. A merger's series cannot be created before its first merge, and a series that starts at 1 is invisible to `rate()` and `increase()`. So the cycle that reads a merger's first merge in a repo creates the series at zero and adds the merge in the next cycle: every merge is counted and keeps its merger, a cycle late for the first one. Totals over `github.pr.merged` are exact apart from that delay, and a merge held back when the exporter stops is lost, as every count is on a restart. A query or alert that selects one repo series must aggregate, for example `sum by ("vcs.owner.name", "vcs.repository.name") (increase({"github.pr.merged"}[7d]))`.

The setting adds one `github.pr.merged` series per merger and repo pair, multiplied by the authors of the merged PRs when `collection.pr_author` is on. Pairs are kept until the exporter restarts. The 2,000 attribute set limit per instrument described under [PR size and author](#pr-size-and-author) applies to `github.pr.merged`: past it, new sets go to a single `otel.metric.overflow="true"` series with no target, org, repo, author or merger, and the by-repo merge panels undercount without an error. Watch the active series of your backend after enabling it on a large org.

## Open PR age

`github.pr.age` is the age in seconds of the oldest open PR of a repo. `github.pr.open.by_age` counts the open PRs per age bucket, so a repo with one PR from 2018 and 39 fresh ones differs from a repo whose 40 PRs are all five months old. The buckets are fixed: `<1d`, `1-7d`, `7-30d`, `30-90d` and `90d+`, each including its lower bound (a PR of exactly 7 days is in `7-30d`). The age is the time since `createdAt` when the open scan reads the PR, from data the scan already reads: no extra request, and always on.

It has the `github.pr.label` dimension of `vcs.change.count` and, for the state, `github.pr.state` (`open` or `draft`), where `vcs.change.count` has `vcs.change.state` (`open` or `wip`): a point per state and bucket, and one per label of each PR, so a PR with two labels is in two label points, and the points with no label (`"github.pr.label"=""`) count each PR once. A bucket with no PR has no point, so read a missing series as 0. It does not carry `github.pr.author`, with or without `collection.pr_author`.

```promql
sum by ("github.pr.age_bucket") (last_over_time({"github.pr.open.by_age", "github.pr.label"="renovate"}[10m]))
```

The gauge counts PRs and `github.pr.age` is seconds: the bucket is a separate metric so that neither can be mistaken for the other.

## PR checks and mergeability

`collection.pr_checks: true` (top level for every target, or per target under `targets[].collection`) records why open PRs are not merged: `github.pr.checks` counts them by the state of the head commit's status check rollup and by whether GitHub can merge them. It is off by default; with it off no metric carries `github.pr.checks_state` or `github.pr.mergeable`, the gauge does not exist and every other series is the same as without the setting.

- `github.pr.checks_state`: `success`, `failure`, `pending`, `error` for the rollup states of the same name, `pending` also for `EXPECTED` (a required check that has not reported), and `none` for a PR whose head commit has no checks.
- `github.pr.mergeable`: `mergeable`, `conflicting`, or `unknown`, the state GitHub reports. GitHub computes it lazily, so a PR often reads `unknown` the first time and settles within a few cycles.
- `github.pr.state` (`open` or `draft`) and `github.pr.label`, as on `vcs.change.count`, which names the state `vcs.change.state` and calls a draft `wip`. Not `github.pr.author`.

```promql
sum by ("github.pr.checks_state", "github.pr.mergeable") (last_over_time({"github.pr.checks", "github.pr.label"="renovate", "github.pr.state"="open"}[10m]))
```

The setting needs more of GitHub than the rest: the rollup needs read access to commit statuses and checks (see [GitHub permissions](github-permissions.md)), and the open scan reads 25 PRs per request instead of 100 (see [Collection](collection.md)), because GitHub answers a heavier page of 100 with HTTP 502.

**Cardinality.** Both gauges are separate metrics, not attributes on `vcs.change.count`, because attributes multiply. With N labels and A authors (`collection.pr_author`), `vcs.change.count` has up to 2 × (N + 1) series per repo (two states, the state alone and each label), times A with the author. As attributes, the age bucket would multiply that by 5 and checks and mergeability by 15: for N = 20 and A = 10, 420 series per repo become 2,100 and 6,300, and one repo would pass the 2,000 attribute sets per instrument that the OpenTelemetry SDK allows, past which every new set, of every repo and target, goes to one `otel.metric.overflow="true"` series and `vcs.change.count` undercounts with no error. The gauges have their own limit and do not carry the author, so their worst case per repo does not depend on A:

| Metric                  | Worst case per repo | N = 20 |
| ----------------------- | ------------------- | ------ |
| `github.pr.open.by_age` | 5 × 2 × (N + 1)     | 210    |
| `github.pr.checks`      | 5 × 3 × 2 × (N + 1) | 630    |

Only combinations that occur are exported, so a repo has at most one series per open PR and label of each state, and none without open PRs. The 2,000 sets are counted across all targets of the process: on a large org, where the worst cases add up, past it the by-bucket and by-checks panels undercount without an error, and `vcs.change.count` is not affected. `github.pr.open.by_age` is always on, with no setting to turn it off, so this applies from the upgrade that adds it, with no config change: an org whose open PRs, states and labels add up to more than 2,000 combinations across its repos undercounts on the by-age panels without an error. Watch the active series of your backend after upgrading and after enabling `collection.pr_checks`.

## Dependabot alerts

`collection.dependabot_alerts: true` (top level for every target, or per target under `targets[].collection`) records the open Dependabot alerts of every repo of the target. It is off by default; with it off no `github.dependabot.*` metric or attribute exists, the exporter reads no alert and needs no extra permission (see [GitHub permissions](github-permissions.md)).

| Metric                             | Series                                                                                                                                       |
| ---------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `github.dependabot.alert.count`    | One per repo, `github.dependabot.alert.severity`, `github.dependabot.alert.ecosystem` and `github.dependabot.alert.scope` with an open alert |
| `github.dependabot.alert.age`      | One per repo and severity with an open alert: seconds since the oldest of them was created                                                   |
| `github.dependabot.alerts.enabled` | One per repo collected: 1 when alerts are enabled and the credential can read them, 0 otherwise                                              |

- `github.dependabot.alert.severity`: `critical`, `high`, `medium`, `low`. GitHub's GraphQL API calls medium `MODERATE`. An alert GitHub reports as `UNKNOWN`, or with no severity, is counted as `low`, so that the counts add up to the Security tab's open alerts without raising `critical` or `high`.
- `github.dependabot.alert.ecosystem`: `actions`, `composer`, `erlang`, `go`, `maven`, `npm`, `nuget`, `pip`, `pub`, `rubygems`, `rust`, `swift`, the ecosystems of GitHub's GraphQL schema, and `other` for any value it adds later.
- `github.dependabot.alert.scope`: `runtime` or `development`, the dependency's scope. An alert with no scope is `runtime`, so that it is never hidden as a development-only alert.

```promql
sum by ("github.dependabot.alert.severity") (last_over_time({"github.dependabot.alert.count", "github.dependabot.alert.scope"="runtime"}[10m]))
```

**Repos without readable alerts.** A repo with Dependabot alerts disabled, or one that GitHub refuses to the credential, exports `github.dependabot.alerts.enabled` 0, no count and no age, and does not fail the cycle. Without the gauge such a repo would look like a clean one. The exporter logs a refused read once per repo and cycle at warn level, with the repo and GitHub's error, and a disabled repo at debug level. Any other error on a repo fails that repo only, as for the other collectors: it exports no `github.dependabot.*` series that cycle and counts in `github_exporter.api.errors`.

**Series that drop out.** Each cycle replaces the previous one, as for `github.pr.open.by_age` and `github.pr.checks`: a combination with no open alert has no point, so the series stops being reported the cycle after its last alert is fixed or dismissed, and a missing series means 0. A repo with no open alert has only its `github.dependabot.alerts.enabled` series. Use `last_over_time(...[10m])` as in the other examples, so a series is read until the backend marks it stale.

**Cardinality.** A repo has at most 4 × E × 2 `github.dependabot.alert.count` series for the E ecosystems of its open alerts, at most 4 `github.dependabot.alert.age` series and one `github.dependabot.alerts.enabled` series, and the last exists for every repo, with or without alerts. The OpenTelemetry SDK allows 2,000 attribute sets per instrument, counted across all targets of the process, past which every new set goes to one `otel.metric.overflow="true"` series with no target, org, repo, severity or ecosystem, and the panels undercount without an error.

| Metric                             | Worst case per repo | Org of 68 repos with alerts, 399 repos in all (measured) |
| ---------------------------------- | ------------------- | -------------------------------------------------------- |
| `github.dependabot.alert.count`    | 4 × E × 2           | 280 (bound 1,088: E = 2 at most in any repo)             |
| `github.dependabot.alert.age`      | 4                   | 205 (bound 272)                                          |
| `github.dependabot.alerts.enabled` | 1                   | 399                                                      |

The measurement is the `zextras` org's 3,097 open alerts: 136 critical, 1,198 high, 1,383 medium and 380 low, in six ecosystems with at most two in a repo. The count gauge passes 2,000 sets only when more than 250 / E repos each have open alerts in every severity and scope of E ecosystems: more than 125 repos for E = 2, more than 62 for E = 4. `github.dependabot.alerts.enabled` passes it at 2,000 repos collected by all targets together. Watch the active series of your backend after enabling the setting.

The exporter reads the alerts through the same batched GraphQL query as the issue counts, `graphql_batch_size` repos per request, and a repo with more than 100 open alerts continues on its own with 100 per request (see [Collection](collection.md)).

## Repository metadata

`collection.repo_metadata: true` (top level for every target, or per target under `targets[].collection`) records the stars, forks, watchers, disk usage, languages and flags of every repo of the target. It is off by default; with it off no `github.repo.*` metric or attribute exists and the exporter reads none of these fields. It needs no permission beyond the Metadata read every target requires (see [GitHub permissions](github-permissions.md)).

| Metric                      | Series                                                                                                  |
| --------------------------- | ------------------------------------------------------------------------------------------------------- |
| `github.repo.stars`         | One per repo: the stars (`{star}`)                                                                      |
| `github.repo.forks`         | One per repo: the forks (`{fork}`)                                                                      |
| `github.repo.watchers`      | One per repo: the users watching it (`{watcher}`)                                                       |
| `github.repo.disk.usage`    | One per repo: bytes (`By`), GitHub's `diskUsage` in KB × 1024; none for a repo GitHub reports null for  |
| `github.repo.language.size` | One per repo and language among its 10 largest by size: bytes (`By`)                                    |
| `github.repo.info`          | One per repo, value 1, with `github.repo.visibility`, `github.repo.archived` and `github.repo.template` |

- `github.repo.watchers` is GraphQL's `watchers.totalCount`, the subscribers of the repo. The REST `watchers_count` is a copy of the star count, so it is not used: on a private repo with no star and one subscriber, REST says 0 and the gauge 1.
- `github.repo.language` is the language name as GitHub's language list shows it (`Go`, `Go Template`, `Open Policy Agent`). A repo with no detected language has no `github.repo.language.size` series.
- `github.repo.visibility`: `public`, `private` or `internal`. A value GitHub adds later is reported as `private`.
- `github.repo.archived` and `github.repo.template` are booleans (`"true"` or `"false"` as labels). Discovery skips forks, and archived repos unless `include_archived` is set, so the other flags xrstf/github_exporter exports (fork, mirror, locked, disabled) would be constant and are left out.

```promql
sum by ("vcs.repository.name") (last_over_time({"github.repo.language.size", "github.repo.language"="Go"}[10m]))
```

The info gauge filters the others by joining on the repo, for example the stars of the public repos:

```promql
last_over_time({"github.repo.stars"}[10m]) * on ("exporter.target", "vcs.owner.name", "vcs.repository.name") group_left () last_over_time({"github.repo.info", "github.repo.visibility"="public"}[10m])
```

**Refresh.** Every cycle reads every repo again and exports the values of the latest cycle: a star count is at most one `collection_interval` old. The values change slowly, but reading them costs 1 GraphQL point per batch of repos, so the exporter keeps no cache (see [Collection](collection.md)). A repo that leaves discovery has no `github.repo.*` series from the next cycle, and so has a repo whose read fails, which counts in `github_exporter.api.errors` as for the other collectors. A language that leaves a repo's 10 largest stops being reported the same way.

**Cardinality.** A repo has up to 5 series (`stars`, `forks`, `watchers`, `disk.usage`, `info`) and up to 10 `github.repo.language.size` series. A repo whose visibility, archived or template flag changes starts a new `github.repo.info` series and the old one ages out in the backend. The OpenTelemetry SDK allows 2,000 attribute sets per instrument, counted across all targets of the process, past which every new set goes to one `otel.metric.overflow="true"` series with no target, org or repo: the five per-repo gauges pass it at 2,000 repos collected by all targets together, and `github.repo.language.size` at 200 repos with 10 languages each. Measured on the user account `gjed` (31 repos): 31 series of each per-repo gauge and 75 language series, 230 in all, at most 8 languages in a repo. Watch the active series of your backend after enabling the setting.

## Milestones

`collection.milestones: true` (top level for every target, or per target under `targets[].collection`) records the progress of the open milestones of every repo of the target, and of the milestones closed in the last 30 days. It is off by default; with it off no `github.milestone.*` metric or attribute exists and the exporter reads no milestone. It needs no permission beyond the Issues read and Pull requests read every target requires (see [GitHub permissions](github-permissions.md)).

| Metric                   | Series                                                                                                                                                                          |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `github.milestone.items` | Five per milestone (`{item}`): issues `open` and `closed`, and pull requests `open`, `closed` and `merged`, with `github.milestone.item.kind` and `github.milestone.item.state` |
| `github.milestone.due`   | One per milestone that has a due date: Unix seconds (`s`), the milestone's `dueOn`; none for a milestone without one                                                            |

Both carry `exporter.target`, `vcs.owner.name`, `vcs.repository.name`, `github.milestone.number` and `github.milestone.title`.

- `github.milestone.item.kind` is `issue` or `pull_request`; `github.milestone.item.state` is `open`, `closed` or, for pull requests only, `merged`. A pull request closed without merging is `closed`. A state with no item is exported as 0, so a series does not appear and vanish as items move.
- `github.milestone.number` is the number in the milestone's URL and identifies it within its repo; `github.milestone.title` is its title.
- Progress is the items that are not open over all items. Overdue is `time() - due > 0`; filter it to milestones that still have open items, or a milestone that was closed late is listed for 30 days:

```promql
(time() - max by ("vcs.owner.name", "vcs.repository.name", "github.milestone.number", "github.milestone.title") (last_over_time({"github.milestone.due"}[10m]))) > 0
and on ("vcs.owner.name", "vcs.repository.name", "github.milestone.number", "github.milestone.title")
(sum by ("vcs.owner.name", "vcs.repository.name", "github.milestone.number", "github.milestone.title") (last_over_time({"github.milestone.items", "github.milestone.item.state"="open"}[10m])) > 0)
```

**Window.** A milestone has series while it is open, and for 30 days after it closes, so the dashboard shows what was finished recently; its series end then. The exporter keeps no state, so a deleted milestone, and every milestone of a repo that leaves discovery, have no series from the next cycle. A repo whose read fails has no `github.milestone.*` series that cycle, and counts in `github_exporter.api.errors` as for the other collectors.

**Cardinality.** A milestone has 5 `github.milestone.items` series and at most 1 `github.milestone.due` series, bounded by the open and recently closed milestones of the repos. Renaming a milestone starts new series under the new title, and the old ones age out in the backend. The OpenTelemetry SDK allows 2,000 attribute sets per instrument, counted across all targets of the process, past which every new set goes to one `otel.metric.overflow="true"` series with no target, org or repo: `github.milestone.items` passes it at 400 milestones in all. Measured on 5 public repos (`microsoft/vscode`, `moby/moby`, `rust-lang/rust`, `helm/helm`, `prometheus/prometheus`): 32 open or recently closed milestones, 160 `items` and 14 `due` series, from 2 milestones in `prometheus/prometheus` to 14 in `microsoft/vscode`, equal to a `gh api graphql` read of the same milestones. Watch the active series of your backend after enabling the setting.

## Per-item series

`collection.pr_items: true` and `collection.issue_items: true` (top level for every target, or per target under `targets[].collection`) record one series per open PR and per open issue, so a dashboard can list which item is old or stuck and not only how many there are. Both are off by default and independent: either can be on without the other. With one off, none of its metrics or attributes exists and the exporter sends the same requests as without the setting.

| Metric                        | Setting       | Series                                                                                                        |
| ----------------------------- | ------------- | ------------------------------------------------------------------------------------------------------------- |
| `vcs.change.duration`         | `pr_items`    | One per open PR (`s`): the seconds since it was created, with `vcs.change.state` `open`, or `wip` for a draft |
| `vcs.change.time_to_approval` | `pr_items`    | One per open PR that has an approving review (`s`): creation to the first approval; none for a PR without one |
| `vcs.change.time_to_merge`    | `pr_items`    | One per PR merged in the last 30 days (`s`): creation to merge                                                |
| `github.issue.open.duration`  | `issue_items` | One per open issue (`s`): the seconds since it was created                                                    |

The three `vcs.change.*` gauges are the [semantic conventions](#semantic-conventions) v1.45.0 per-change metrics. Each carries `exporter.target`, `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full`, `vcs.change.id` (the PR number), `vcs.change.title` and `vcs.ref.head.name`, and with `collection.pr_author` also `github.pr.author`. `github.issue.open.duration` carries `exporter.target`, `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full`, `github.issue.number` and `github.issue.title`. The repository URL is the one GitHub returns, on the server's own host, so a table can link to `<url>/pull/<id>` and `<url>/issues/<number>`; the PR dashboard's "Oldest open PRs" and the KPI dashboard's "Oldest open issues" tables do. Labels are not recorded on these series: an item with several labels would need one series per label; use `vcs.change.count` and `github.issue.count` for the label breakdown.

```promql
topk(10, max by ("vcs.repository.name", "vcs.change.id", "vcs.change.title") (last_over_time({"vcs.change.duration"}[10m])))
```

**Titles.** Titles are exported with the switch, without a switch of their own. The title of a PR or issue in a private repo reaches your metrics backend, and everyone who can read the backend can read it. Leave the switches off for a target whose titles must not leave GitHub.

**Values.** The durations are computed when a repo is scanned, so a value is up to one `collection_interval` old, as for `github.pr.age`. `vcs.change.time_to_approval` is the time of the first approving review, which GitHub lists oldest first; a PR approved and later dismissed keeps its first approval's time while that review is listed as approved.

**Lifecycle.** An item has series while it is open, and `vcs.change.time_to_merge` has one for 30 days after the merge; they end then. A PR or issue that is closed or merged has no `vcs.change.duration` or `github.issue.open.duration` series from the next cycle, and a repo whose collection fails has none for that cycle. Editing a title starts a new series, and the old one ages out in the backend. `vcs.change.time_to_approval` has stability `development` in the semantic conventions, like the `github.*` metrics.

**Merged PRs and restarts.** `vcs.change.time_to_merge` comes from the event scan, which already reads merged PRs, with no second scan, but that scan reads only the PRs updated since the previous cycle. The exporter keeps each merged PR it sees, in memory, until 30 days after its merge. After a start the series are empty; they fill with the PRs merged from the second cycle on. A PR merged while the exporter was down, or before its first cycle, never gets a series, and a restart empties them again, so the metric holds at most the 30 days since the last start. A repo's first cycle after discovery adds no merged PR for the same reason. Like the event counters, it follows the PR filters.

**Cost.** `pr_items` adds no request: the open scan reads each PR's `title` and first approving review, and the event scan its `title`, in the queries they already send. The approving review costs one more point per 100 PRs of the open scan (3 instead of 2 on a page of 100). With `collection.pr_checks` also on the open scan still pages 25 PRs, with the items fields too. `issue_items` pages every open issue of every repo each cycle, 100 per request, with `number`, `title` and `createdAt`, so it adds one request per 100 open issues per repo per cycle, and at least one per repo: see [Collection](collection.md#graphql-cost). A repo whose listing fails is reported as failed and exports no issue series that cycle.

**Cardinality.** One series per open item per metric, and one per merged PR in the last 30 days: with both switches on, an open PR has up to 2 series and a merged PR 1. The OpenTelemetry SDK allows 2,000 attribute sets per instrument, counted across all targets of the process, and each of these metrics is its own instrument. Past the limit every new set goes to one `otel.metric.overflow="true"` series with no other attribute, and the items beyond it are missing from the tables without an error. `export.cardinality_limit` raises the limit of every instrument (default 2000, the SDK default): set it above the number of open PRs or issues of all targets together, plus the merged PRs of 30 days. The limit is per instrument, not per metric name, and not per target, so a target with many open issues can push another target's `github.issue.open.duration` series into the overflow. The SDK's per-instrument View limit is not available in the version the exporter uses, so there is no limit for these instruments only. Measured on the user account `gjed` (31 repos), with both switches on: 56 `vcs.change.duration` and 82 `github.issue.open.duration` series, one per open PR and issue, equal to a `gh api graphql` read of the same repos. Watch the active series of your backend after enabling the switches.

## Semantic conventions

The registry follows the [OpenTelemetry semantic conventions](https://github.com/open-telemetry/semantic-conventions/tree/v1.45.0/model/vcs) v1.45.0, pinned in [`registry/manifest.yaml`](../registry/manifest.yaml), where they cover what the exporter records, and keeps project names where they do not. The `vcs.*` conventions are `release_candidate` in that version, except `vcs.change.time_to_approval` and `vcs.change.time_to_merge`, which are `development`, so weaver live-check reports them as not stable.

| Name                          | Kind                   | Used on                                                                          |
| ----------------------------- | ---------------------- | -------------------------------------------------------------------------------- |
| `vcs.change.count`            | metric (UpDownCounter) | the open PR count, unit `{change}`                                               |
| `vcs.change.duration`         | metric (Gauge)         | with `collection.pr_items`: seconds each open PR has been open, `s`              |
| `vcs.change.time_to_approval` | metric (Gauge)         | with `collection.pr_items`: creation to first approval of an open PR, `s`        |
| `vcs.change.time_to_merge`    | metric (Gauge)         | with `collection.pr_items`: creation to merge of a PR merged in 30 days, `s`     |
| `vcs.change.id`               | attribute              | the per-PR gauges: the PR number                                                 |
| `vcs.change.title`            | attribute              | the per-PR gauges: the PR title                                                  |
| `vcs.ref.head.name`           | attribute              | the per-PR gauges: the PR's head branch                                          |
| `vcs.owner.name`              | attribute              | every metric of a repo and the `github_exporter.repo` span: the owner            |
| `vcs.repository.name`         | attribute              | the same: the repository name without the owner                                  |
| `vcs.repository.url.full`     | attribute              | `vcs.change.count` and the per-PR and per-issue gauges: the repository's web URL |
| `vcs.change.state`            | attribute              | `vcs.change.count` and `vcs.change.duration`: `open`, or `wip` for a draft PR    |

- `vcs.repository.url.full` comes from the repository URL GitHub returns in the open PR query, without the `.git` extension, so a GitHub Enterprise Server target reports its own host, not `github.com`. It is one value per repo: no new series.
- `vcs.change.count` also carries `exporter.target`, `github.pr.label` and, with `collection.pr_author`, `github.pr.author`. The conventions do not list them; the label and author breakdown is what the PR, Renovate and KPI dashboards filter on. `vcs.provider.name` is not set.
- A query written for the `githubreceiver`'s `vcs.change.count` must select the points with no label, `"github.pr.label"=""`: a PR is counted in the point with no label and again in one point per label, so `sum by ("vcs.repository.name") ({"vcs.change.count", "vcs.change.state"="open"})` counts a repo with two open PRs, each labelled `renovate` and `dependencies`, as 6, not 2, and returns no error.
- `github.pr.open.by_age` and `github.pr.checks` keep `github.pr.state` (`open` or `draft`): the other open PR gauges are not counts of changes by state.
- `vcs.change.count` is declared in `registry/signals.yaml` with the semantic convention's name, instrument and unit rather than imported from it. A weaver live-check of an imported metric uses the upstream definition, which has no place for `exporter.target` or the PR label and author, and associates the metric with a `vcs.repository` entity whose `vcs.repository.url.full` the live-check expects on the resource, where this exporter has one process for many repos.

These stay project names, because v1.45.0 has no equivalent:

| Metric                                                                              | Why                                                                                        |
| ----------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| `github.pr.age`                                                                     | `vcs.change.duration` is per PR; there is no oldest-per-repo metric                        |
| `github.pr.created`, `github.pr.merged`, `github.pr.closed`, `github.pr.automerged` | no change event counters                                                                   |
| `github.pr.close.duration`                                                          | `vcs.change.time_to_merge` is a per-PR gauge, not a histogram                              |
| `github.pr.lines.added`, `github.pr.lines.removed`                                  | `vcs.ref.lines_delta` is per open branch against trunk, not per merged PR                  |
| `github.pr.review_status`, `github.pr.open.by_age`, `github.pr.checks`              | no equivalent                                                                              |
| `github.issue.*`, `github.dependabot.*`, `renovate.*`, `github_exporter.*`          | no issue, alert, Renovate or exporter conventions (including `github.issue.open.duration`) |
| `github.repo.*`                                                                     | v1.45.0 has no stars, forks, watchers, disk usage, language or visibility                  |
| `github.milestone.*`                                                                | v1.45.0 has no milestone or planning conventions                                           |

The per-PR gauges are one series per PR, so they are opt-in: see [Per-item series](#per-item-series). They add `vcs.change.id` and `vcs.change.title` to the attributes the conventions list, and `vcs.ref.base.name` is not recorded. They are declared in `registry/signals.yaml` like `vcs.change.count`, for the same reason.

### Renamed from earlier versions

Queries, alerts and dashboards that use the old names stop matching. The generated dashboards and the chart's copies use the new ones.

| Kind                   | Old                                                   | New                                                |
| ---------------------- | ----------------------------------------------------- | -------------------------------------------------- |
| Metric                 | `github.pr.count`                                     | `vcs.change.count` (unit `{pr}` is now `{change}`) |
| Metric attribute       | `github.org`                                          | `vcs.owner.name`                                   |
| Metric attribute       | `github.repo`                                         | `vcs.repository.name`                              |
| Attribute on the count | `github.pr.state`                                     | `vcs.change.state`                                 |
| Attribute value        | `github.pr.state="draft"` on the count                | `vcs.change.state="wip"`                           |
| Attribute value        | `github.pr.state="open"` on the count                 | `vcs.change.state="open"`                          |
| Attribute added        |                                                       | `vcs.repository.url.full` on `vcs.change.count`    |
| Span attribute         | `github.org`, `github.repo` on `github_exporter.repo` | `vcs.owner.name`, `vcs.repository.name`            |
| Prometheus name        | `github_pr_count` (escaped)                           | `vcs_change_count` (escaped)                       |
| Log key                | `github.org`                                          | `vcs.owner.name`                                   |
| Log key                | `github.repo`                                         | `vcs.repository.name`                              |

The two attribute renames apply to every metric of a repo: all `github.*`, `github.dependabot.*` and `renovate.*` metrics, with the same values. Every other attribute, metric and value keeps its name.

## Metric naming

The registry name is the stored name ([#14](https://github.com/gjed/github-activity-exporter/issues/14)). OTLP and the Prometheus bridge expose `vcs.change.count` as `vcs.change.count`: no `_total` or unit suffix (`_seconds`), no underscore escaping. Histograms add only the classic sample series `<name>_bucket`, `<name>_sum` and `<name>_count`, for example `github_exporter.scrape.duration_bucket`. CI checks both outputs against the registry.

Your backend must keep the names as sent (OTLP translation strategy `NoTranslation`); the settings per backend are in [Backend requirements](../README.md#backend-requirements). With any other setting the backend stores escaped or suffixed names (for example `vcs_change_count`), which do not match the registry.

`/metrics` does not serve the OpenMetrics text format, because OpenMetrics requires counter names to end in `_total`. Scrapers that ask for OpenMetrics first, as Prometheus 3.x and Alloy do by default, get the Prometheus text format, which keeps the `counter` type. The name escaping comes from the `Accept` clause that matches: Prometheus 3.x also offers `text/plain;version=1.0.0;escaping=allow-utf-8` and gets `vcs.change.count`. A scraper that offers only OpenMetrics, or an old text format, gets underscore-escaped names such as `vcs_change_count`; add `PrometheusText1.0.0` to its `scrape_protocols`.
