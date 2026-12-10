# Design: repository metadata gauges

## Context

The Dependabot collector (`collection.dependabot_alerts`) is the shape to follow: its own collector on the target's shared `Limiter`, one aliased query per `graphql_batch_size` repos through `runRepoBatch`, a per-repo fallback when GitHub reports a resource limit, its own `github_exporter.collect` span, failed-repo list and `error.type`, built only when the target sets the switch. Every repo metric carries `exporter.target`, `vcs.owner.name` and `vcs.repository.name` ([#193](https://github.com/gjed/github-activity-exporter/pull/193)).

## Decisions

- **Own batch query, not a ride on the issue count batch.** A separate `RepoMetadataBatch` query keeps the failure accounting per collector (a repo that fails its metadata read is reported by the `repo_metadata` collect span and does not fail its issue counts), leaves the issue collector and its tests unchanged, and lets the switch add or remove a request without touching another collector. The cost is one more request per batch, 1 point (see the next decision).

- **Read every cycle, no cache.** The issue suggests reading at discovery refresh (`discovery.refresh_interval`, 60m) and observing cached values in between. Measured against the real API (user `gjed`, 31 repos, the exact selection below): a batch of 20 repos, of 31 repos and of 100 aliases all report `rateLimit.cost` 1. A cache would save at most 11 of 12 points per batch per hour at the default 5m interval, against 5,000 points per hour, and would cost state keyed by repo, an expiry tied to a discovery setting the collector does not see, and series that outlive a repo's removal until the next refresh. Reading every cycle keeps the collector stateless like the Dependabot one: a repo that leaves discovery drops its series at the next cycle, and a star count is at most one `collection_interval` old. If the cost ever matters, the interval of the target is the knob.

- **Selection per repo**: `stargazerCount forkCount watchers { totalCount } diskUsage visibility isArchived isTemplate languages(first: 10, orderBy: {field: SIZE, direction: DESC}) { edges { size node { name } } }`, built with `selectionOf` from a struct as the other batched queries are. `watchers.totalCount` is the subscriber count; REST `watchers_count` is a copy of the star count. `diskUsage` is in KB and null for an empty repo: its gauge is then omitted, not 0.

- **Gauges, closed enums.** All are gauges, reporting the full current state each cycle. `github.repo.visibility` is `public`, `private` or `internal`, GraphQL's `PUBLIC`, `PRIVATE`, `INTERNAL` lowercased; a value GitHub adds later reads as `private`, the conservative reading, so a repo is never shown as public by mistake. `github.repo.archived` and `github.repo.template` are boolean attributes of `github.repo.info` only. The fork, mirror, locked and disabled flags xrstf/github_exporter exports are left out: discovery already drops forks, and archived repos unless `include_archived` is set, so they would be constant.

- **Names kept from the issue.** The semantic conventions v1.45.0 `model/vcs/` declare `vcs.repository.count`, `vcs.ref.*`, `vcs.change.*` and `vcs.contributor.count`, and the attributes `vcs.repository.name`, `vcs.owner.name` and the like; none has the meaning of stars, forks, watchers, disk usage, language size or visibility. They are declared as `github.repo.*`, next to the other GitHub metrics. `vcs.repository.url.full` stays off these gauges: [#193](https://github.com/gjed/github-activity-exporter/pull/193) put it on `vcs.change.count` only.

- **Language series.** `github.repo.language.size` has one series per language among the 10 largest, `github.repo.language` being GitHub's language name (a free string, as `github.pr.label` is). A repo with no detected language has none. Up to 10 series per repo is the bound; GitHub's `languages` connection is already sorted by size, so the collector records the edges as served.

- **Failure isolation.** Any GraphQL error on a repo fails that repo only, as in the other collectors; a repo without a usable batched result, or answered with a resource limit, is read again with a query of its own. There is no refused state: the fields need Metadata read only.

- **Permissions.** No change to `internal/github/permissions.go`: every field is Metadata read, which every target already requires.

- **Own collector and setting.** `collection.repo_metadata`: top-level default `false`, per-target override, resolved in `Load` like `dependabot_alerts`, with `Target.RepoMetadata()`. With it off the collector is not built, `RunnerCollectors.RepoMetadata` is nil, no instrument is registered and no query reads a field. The collector has its own span value (`github_exporter.collector=repo_metadata`).

- **Dashboard.** A "Repository" row on the KPI dashboard (`dashboard.json.j2`): stars, forks and watchers per repo, disk usage per repo, and the language mix, filtered by the existing `$job`, `$target`, `$org` and `$repo` variables through the `_macros.j2` selector. The KPI dashboard's scope (`github.*`) already covers the metrics. Its panels have data only for targets with the setting on; the e2e config turns it on so that `TestDashboardQueries` has data for every panel.

## Risks

- A language name GitHub adds is a new label value, bounded by the 10 per repo; a backend with strict label cardinality limits sees the union of language names across repos.
- A 100-repo batch costs 1 point and read fine at the time of measurement; GitHub's resource limits may lower that, in which case the per-repo fallback applies.
