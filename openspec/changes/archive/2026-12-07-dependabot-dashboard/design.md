# Design

## Context

The macros in `templates/grafana/_macros.j2` build every query (`expr`) and panel (`panel`, `target`, `row`) and check each metric and label against the registry. `panel` renders a time series or a stat; `target` renders a range query or, for a stat, an instant one. The PR dashboard is the model: its own scope check over `st.used`, its own variables through `m.github_variables`. The e2e runner (`tests/e2e/dashboard_test.go`) runs every target of every `dashboards/*.json` as an instant query against Prometheus 3.x and fails on an error or an empty result.

The three metrics are gauges. `github.dependabot.alert.count` has one series per repo, severity, ecosystem and scope with an open alert and none for a combination without one; `github.dependabot.alert.age` has one per repo and severity with an open alert and no scope attribute; `github.dependabot.alerts.enabled` has one per repo collected, 0 when alerts are off or unreadable.

## Goals / Non-Goals

**Goals:**

- The panel groups of the issue, reading only the three metrics, with the registry checks kept.
- Zero is shown as zero where the collector is on, and nothing is shown where it is off.
- The four existing dashboards render unchanged.

**Non-Goals:**

- A `team` variable.
- A registry, collector or config change, or a weaver bump ([#172](https://github.com/gjed/github-activity-exporter/issues/172)).
- Alert detail (advisory, package, alert age distribution): the metrics do not carry it.

## Decisions

### D1. A table panel and a table-format target in the shared macros

`panel(..., type="table")` renders a Grafana table, 24 wide and 10 high, taking `overrides` and `transformations` as dicts and lists that it renders with `tojson`; `target(..., table=true)` adds `"format": "table"`. The other types and targets produce the same text as before, so the existing dashboards do not change. The table panel's targets are instant queries: Grafana evaluates them at the end of the range, like a stat.

### D2. Four instant queries merged by label, not one query per cell

The table has one query per column: open critical, open high, oldest critical age, merged with the `merge` transformation on `github.org` and `github.repo`, and renamed with `organize`. It is sorted on a fourth, hidden query, `critical * 1000000 + high` with the same fills, because the `sortBy` transformation of Grafana before 13.3.0 sorts by its first field only and the dashboard declares Grafana 11.0.0 as its minimum; the key is wrong for a repo with a million high alerts. Counts are zero filled in PromQL: `<count of the severity> or <count of every severity> * 0`, so a repo with alerts and no critical shows 0 and sorts below a repo with one, instead of a null that sorts unpredictably. The age column has no fill: an empty cell is true, the repo has no open critical alert. A repo with no open alert has no series and no row, which is the right list for a triage table.

### D3. A zero that is a zero, not missing data

A stat that counts alerts would show "No data" for a severity with no open alert, which reads as a broken dashboard. Each count stat is `<value> or (sum(<alerts.enabled>) * 0)`: where the target records `github.dependabot.alerts.enabled` (collection on) a missing severity is 0, and where it does not (collection off) the stat has no data instead of a false all clear. The repos with a critical alert stat is `count(<critical by repo>) or (...)` the same way. Repos with alerts disabled counts the repos where `github.dependabot.alerts.enabled` is 0, and its description says the 0 means the repo has alerts off or the credential cannot read them: the exporter does not tell the two apart.

### D4. `scope` is a variable on the count, not on the age

A multi-select `scope` variable (All is `.*`) filters every `github.dependabot.alert.count` query, so choosing `runtime` filters out development dependencies from the Summary row, the table counts, the ecosystem breakdown and the trend. `github.dependabot.alert.age` has no scope attribute, so the table's age column, which reads it, ignores the filter, and the panel description says so; the template's label check makes it impossible to add the filter to the age by mistake. The breakdown by scope does not take the variable: it is the panel that shows the split the variable chooses from.

### D5. A `github_host` text box for the link, preset by the chart

The issue asks for a link to `https://github.com/<org>/<repo>/security/dependabot`. A target can set `base_url` for GitHub Enterprise Server, where that link is a 404, and the dashboard cannot know which host the data came from: no metric carries it. Chosen: a text box variable `github_host`, default `github.com`, used by the link as `https://${github_host}/...`, and `dashboard.dependabot.githubHost` in the chart to preset it the way `dashboard.renovate.bot` presets `bot`. Alternatives: keep github.com (wrong for every Enterprise Server user, with no way out short of editing the JSON), or a host attribute on the metrics (a registry change, out of scope here, and the exporter would have to derive a web host from `base_url`). One host per dashboard is a limit: a deployment with a github.com target and an Enterprise Server one has to switch the variable, as the table cannot pick a host per row.

### D6. No `team` variable

The issue wants one "when `github.repo.team` is set". There is no such attribute: [#150](https://github.com/gjed/github-activity-exporter/issues/150) closed as not planned because GitHub has no reliable source of repo ownership. The dashboard filters by `org` and `repo` like the other two GitHub dashboards.

### D7. The cross-link comes from the shared tag

`m.tail` gives every dashboard the `github-activity-exporter` tag and a links bar that lists the dashboards with it, so the overview links to the new one and the new one to the others with no template change. `TestDashboardLinks` already covers every file in `dashboards/`.

### D8. e2e: a fixture with all four severities and a check of the Summary row

The mock's alerts gain one low alert, so every Summary stat has a non-zero value to compare. A new check, like `checkSummaryTotals`, runs the Summary row's stats as instant queries and compares each with what `fixtureAlerts` implies: the count per severity, repos with a critical alert, repos with alerts disabled. Every other query of the dashboard is covered by `TestDashboardQueries`, which requires data. The mock has two repos, one with alerts disabled, so the ranking of the table is not compared in the e2e; its queries run, and the ranking is Grafana's `sortBy`.

`TestDashboardContinuity` required every dashboard to have a `rate()` panel, which a dashboard of gauges cannot have. It now skips such a dashboard and requires at least one `rate()` panel across all of them, so the check still fails if the macros stop producing rate queries.

## Risks / Trade-offs

- The table's `merge`, `organize` and `sortBy` transformations and the data link run in Grafana, not in Prometheus, so the e2e checks the queries and not the rendered table. The transformations use only documented options and the field names the Prometheus table format produces (`Value #A`, the label names).
- A gauge a repo stopped emitting stays in a `last_over_time` window for one `$__rate_interval`, so a fixed alert disappears from the dashboard up to `min_step` plus a scrape interval later, as on every other gauge panel.
- A deployment with several GitHub hosts gets one link host (D5).
