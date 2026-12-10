# Design

## Context

The registry already depends on OTel semantic conventions v1.45.0 (`registry/manifest.yaml`). `registry/telemetry.yaml` imports the `go.*` and `http.client.*` metrics from it and refines them; those get no constant, because the instrumentation libraries own their names. The attribute template of `templates/go` skips groups that only reference OTel attributes (the resource and GraphQL groups), because those have upstream constants. Every PR metric names its repo with `github.org` and `github.repo`, defined in `registry/attributes.yaml`; the open PR count is `github.pr.count` with `github.pr.state`. See proposal.md for why they change.

## Goals / Non-Goals

**Goals:**

- One key names a repo everywhere: metrics, spans, logs.
- `vcs.change.count` has the semantic convention's name, instrument, unit and attributes, plus the project attributes the dashboards need, and passes `weaver registry live-check` over OTLP and `/metrics`.
- No hand-written key or metric string for the `vcs.*` names.

**Non-Goals:**

- Per-PR series, `vcs.provider.name`, new metrics, renaming the metrics that have no convention.

## Decisions

### Attribute constants come from the registry, through a group

A public attribute group `github_activity_exporter.repository` references `vcs.owner.name`, `vcs.repository.name`, `vcs.repository.url.full` and `vcs.change.state`; the Go attribute template no longer skips it, so `internal/semconv` gets `AttrVCSOwnerName`, `AttrVCSRepositoryName`, `AttrVCSRepositoryURLFull`, `AttrVCSChangeState`, the `vcs.change.state` values and `AttrVCSChangeStateValues()`. The metric name constant `MetricVCSChangeCount` comes from the metric template. Casing rules `Vcs` to `VCS` and `Url` to `URL` are added to the templates.

Alternative: import `go.opentelemetry.io/otel/semconv/v1.45.0` (already in the `go.opentelemetry.io/otel v1.48.0` module, which has `VCSOwnerNameKey` and the rest). Rejected: the call sites mix `attribute.String(semconv.AttrX, ...)` with slog key strings, so they would need `string(semconv145.VCSOwnerNameKey)` in about 25 places and two import aliases in every file; the generated constants are produced from the same pinned registry, so they cannot drift from the version in `manifest.yaml` (a bump regenerates them, a Go module bump does not), and the code keeps one idiom. The Go package has no metric name constant, so it would not have covered `vcs.change.count` anyway.

### `vcs.change.count` is declared in `signals.yaml`, not imported

Design question 1 of the issue: can the registry reference `metric.vcs.change.count` and add `exporter.target`, `github.pr.label` and `github.pr.author`? `make check-schema` accepts an import with a refinement that adds them. `weaver registry live-check` does not, for two reasons seen on OTLP samples:

- A live-check compares the sample with the upstream definition: `exporter.target` is reported as `missing_attribute` (violation) on `vcs.change.count`, whatever the refinement says.
- Upstream associates the metric with the `vcs.repository` entity; live-check then requires `vcs.repository.url.full` on the resource (`entity_required_attribute_not_present`, violation). A refinement with `entity_associations: []` does not change the result, and the exporter is one process for many repos, so the resource cannot carry it.

A live-check `attribute_groups` matcher would fix only the first. The alternative from the issue, a project metric next to `vcs.change.count` for the breakdown, leaves `vcs.change.count` itself failing both checks, since `exporter.target` is required on every metric.

So the registry declares `vcs.change.count` itself with the semantic convention's name, instrument (`updowncounter`) and unit (`{change}`), and `ref`s the OTel attributes. On the wire it is the same metric the `githubreceiver` emits, with three more attributes; in the registry it has no entity association. The existing weaver-schema rule "import and refine, never redefine" gets this one exception. Ceiling (SIMPLIFIED): nothing checks the declaration against upstream if a later semantic convention version changes the metric's unit or instrument; a bump of `manifest.yaml` is the moment to compare them.

### `vcs.repository.url.full` comes from the open PR query

The PR collector reads `repository { url }` in the open scan's existing GraphQL query (`prQuery`, `prChecksQuery`) and sets the attribute on every `vcs.change.count` point of the repo. GitHub returns the web URL on the server's own host, so a GitHub Enterprise Server target gets its own host, without the `.git` suffix, and the value is one per repo.

Alternatives: REST `html_url` from discovery, and the batched issue and dashboard queries. Rejected: repos named in `repos:` are never listed by discovery, so they would need a second source; the batched queries belong to other collectors; deriving the host from the target's `base_url` guesses. The open scan is the only place the metric is recorded, the field is part of a request that is sent anyway, and it covers discovered and explicit repos the same. A repo with no open PR has no point, so it needs no URL. If a response carried no URL the attribute is left out, as for any attribute with no value; GitHub always returns it.

### `draft` becomes `wip` only on the count

`vcs.change.state` has `open`, `wip`, `closed` and `merged`; the count reports `open` and `wip`. `github.pr.open.by_age` and `github.pr.checks` keep `github.pr.state` (`open`, `draft`) and their names: they are not counts of changes by state, and renaming them has no convention behind it. The dashboards' Draft PRs panel queries `vcs.change.state="wip"`.

### Everything else follows the rename

`vcs.owner.name` and `vcs.repository.name` replace `github.org` and `github.repo` on all `github.*`, `github.dependabot.*` and `renovate.*` metrics, the `github_exporter.repo` span and every log call site, with the same values. Log keys are registry names (the self-telemetry spec), so the stdout JSON keys change. The Grafana templates keep the `org` and `repo` variable names and the Dependabot table's link, and the dashboard scope checks admit `vcs.change.count`.

## Risks / Trade-offs

- The `vcs.*` conventions are `release_candidate`, so live-check reports them as not stable (an improvement, not a violation). A later release may rename or reshape them → bumping `manifest.yaml` regenerates the constants and the live-check tests show the difference.
- Series names change: existing series stop and new ones start, dashboards and alerts on the old names need the new ones → the generated dashboards change in the same release, `docs/metrics.md` has an old to new table, and the PR body carries it for the release notes.
- One more attribute (`vcs.repository.url.full`) on the count → one value per repo, no new series.
- The count's `vcs.repository.url.full` depends on GitHub's GraphQL `Repository.url` → a stable field of the schema.
- A GitHub App bot, `github.pr.author` and the rest are unchanged.

## Migration Plan

Deploy the release, then update queries, alerts and log parsers using the old to new table in `docs/metrics.md`. Rollback is the previous release; the old series resume. There is no data migration.
