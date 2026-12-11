# github-activity-exporter Helm chart

[![Artifact Hub](https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/github-activity-exporter)](https://artifacthub.io/packages/helm/github-activity-exporter/github-activity-exporter)

Deploys [github-activity-exporter](https://github.com/gjed/github-activity-exporter) as a single hardened pod.

```bash
helm install github-activity-exporter oci://ghcr.io/gjed/charts/github-activity-exporter \
  --version X.Y.Z -f values.yaml
```

The chart version and `appVersion` equal the exporter release, and `image.tag` defaults to `appVersion`. Installing from a clone of the repository needs `--set image.tag=X.Y.Z`: the chart in the repository carries `0.0.0` placeholders.

Examples:

- [`examples/renovate-values.yaml`](examples/renovate-values.yaml): Renovate PRs and the Dependency Dashboard of one org, with a PAT.
- [`examples/github-app-values.yaml`](examples/github-app-values.yaml): an org through a GitHub App, with the Prometheus bridge, a ServiceMonitor and the KPI and exporter Grafana dashboards.
- [`examples/self-telemetry-values.yaml`](examples/self-telemetry-values.yaml): one org with a PAT, plus self-telemetry metrics (Go runtime and GitHub API client metrics).
- [`examples/profiles-values.yaml`](examples/profiles-values.yaml): Renovate PRs of one org, with profiles pushed to an in-cluster OpenTelemetry Collector.
- [`examples/large-org-values.yaml`](examples/large-org-values.yaml): a large org through a GitHub App, with `collection.concurrency` sized for a 5m `collection_interval`.
- [`examples/pr-author-values.yaml`](examples/pr-author-values.yaml): one org with a PAT, with the PR author on the PR counters, the open PR gauge and the PR size and close duration histograms, and the KPI, Renovate and PR Grafana dashboards (see [PR author cardinality](#pr-author-cardinality)).

## Config

`config` is the exporter's [config file](https://github.com/gjed/github-activity-exporter/blob/main/docs/configuration.md#config-file), rendered verbatim into a ConfigMap mounted at `/etc/github-activity-exporter/config.yaml`. The chart does not model its keys, so any key the exporter understands, including keys added after this chart version, works without a chart change. A checksum of the config is a pod annotation, so changing it replaces the pod.

The chart reads two keys to check they match the ports it wires, and fails rendering otherwise:

| Config key                                                 | Chart value    | Default |
| ---------------------------------------------------------- | -------------- | ------- |
| `health.listen_address`                                    | `health.port`  | `10062` |
| `export.prometheus.listen_address` (when the bridge is on) | `metrics.port` | `9090`  |

The ConfigMap is not a Secret: keep tokens out of `config` and reference them by env var or file instead.

## Secrets

Secret material comes from one Secret: `secret.existingSecret`, or a Secret the chart creates from `secret.data` when `secret.create` is true. A chart-managed Secret stores the values in the Helm release; prefer an existing Secret in production.

- `secret.env` maps env var names to Secret keys.
- `secret.files` lists Secret keys mounted read-only at `/etc/github-activity-exporter/secrets/<key>`, readable by the container user only.

| Credential                 | Config                                                                   | Secret wiring                  |
| -------------------------- | ------------------------------------------------------------------------ | ------------------------------ |
| PAT, shared                | no `auth` block                                                          | `env: {GITHUB_TOKEN: <key>}`   |
| PAT, per target            | `auth.token_env: ACME_TOKEN`                                             | `env: {ACME_TOKEN: <key>}`     |
| GitHub App key, file       | `auth.app.private_key_path: /etc/github-activity-exporter/secrets/<key>` | `files: [<key>]`               |
| GitHub App key, base64 PEM | `auth.app.private_key_env: GITHUB_APP_KEY`                               | `env: {GITHUB_APP_KEY: <key>}` |
| OTLP headers               | `export.otlp.headers_env: OTLP_HEADERS`                                  | `env: {OTLP_HEADERS: <key>}`   |

The `export.otlp.headers_env` variable holds `name=value` pairs separated by commas, for example `authorization=Bearer <token>,x-scope-orgid=my-tenant`. They are merged into `export.otlp.headers`, the variable winning for the same name, so non-secret headers such as `x-scope-orgid` can stay in `config`. See [OTLP headers from the environment](https://github.com/gjed/github-activity-exporter/blob/main/docs/configuration.md#otlp-headers-from-the-environment). `OTEL_EXPORTER_OTLP_HEADERS` does not authenticate the GitHub metrics push: it configures self-telemetry only.

When the Secret holds only the raw token and the backend needs `authorization: Bearer <token>`, build the header in `env` with a Kubernetes [dependent env var](https://kubernetes.io/docs/tasks/inject-data-application/define-interdependent-environment-variables/). The chart puts every `secret.env` var before the `env` entries, so `$(OTLP_TOKEN)` resolves; no second Secret is needed:

```yaml
config:
  export:
    otlp:
      headers_env: OTLP_HEADERS
secret:
  env:
    OTLP_TOKEN: otlp-token
env:
  - name: OTLP_HEADERS
    value: authorization=Bearer $(OTLP_TOKEN)
```

[`examples/renovate-values.yaml`](examples/renovate-values.yaml) uses this form, [`examples/github-app-values.yaml`](examples/github-app-values.yaml) a Secret key holding the full header string.

The checksum annotation covers a chart-managed Secret only. After rotating an existing Secret, run `kubectl rollout restart deployment/<release>-github-activity-exporter`.

For anything else, `env`, `envFrom`, `extraVolumes` and `extraVolumeMounts` are passed to the pod as is, for example the standard `OTEL_RESOURCE_ATTRIBUTES`.

## GitHub permissions

Each target's credential needs read access only:

| GitHub call                                        | Used by                                                       | GitHub App          | Classic PAT              | Fine-grained PAT    |
| -------------------------------------------------- | ------------------------------------------------------------- | ------------------- | ------------------------ | ------------------- |
| `GET /users/{owner}`                               | owner type lookup, every `orgs` entry                         | none                | none                     | none                |
| `GET /orgs/{org}/repos`                            | discovery, organization                                       | Metadata: read      | `repo` for private repos | Metadata: read      |
| `GET /user`, `GET /user/repos?affiliation=owner`   | discovery, user account owning the PAT                        | n/a                 | `repo` for private repos | Metadata: read      |
| `GET /users/{user}/repos`                          | discovery, user account not owning the PAT (public only)      | n/a                 | none                     | none                |
| `GET /installation/repositories`                   | discovery, user account with the App installed                | Metadata: read      | n/a                      | n/a                 |
| GraphQL `repository.pullRequests`                  | PR collector                                                  | Pull requests: read | `repo`                   | Pull requests: read |
| GraphQL `repository.issues`                        | issue collector                                               | Issues: read        | `repo`                   | Issues: read        |
| GraphQL `repository.issues(filterBy: {createdBy})` | Dependency Dashboard collector (`renovate_dashboard.enabled`) | Issues: read        | `repo`                   | Issues: read        |

The minimum is Metadata, Pull requests and Issues read-only for a GitHub App or a fine-grained PAT, and the `repo` scope for a classic PAT. At startup the exporter checks them per target and exits with an error naming the target and every missing permission, so the pod restarts until the credential is fixed and never becomes ready. See [GitHub permissions](https://github.com/gjed/github-activity-exporter/blob/main/docs/github-permissions.md) for how each auth mode is checked.

A GitHub App for an organization: post this manifest as the `manifest` form field to `https://github.com/organizations/<org>/settings/apps/new` ([registering a GitHub App from a manifest](https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest)). It has no webhook. Install it on the organization and wire its private key as in [Secrets](#secrets).

```json
{
  "name": "github-activity-exporter",
  "url": "https://github.com/gjed/github-activity-exporter",
  "public": false,
  "default_permissions": {
    "metadata": "read",
    "pull_requests": "read",
    "issues": "read"
  },
  "default_events": []
}
```

## Probes

The liveness probe calls `/healthz` and the readiness probe `/readyz` on the health port. No Service exposes that port.

| Probe     | Path       | `periodSeconds` | `timeoutSeconds` | `failureThreshold` |
| --------- | ---------- | --------------- | ---------------- | ------------------ |
| liveness  | `/healthz` | 30              | 5                | 3                  |
| readiness | `/readyz`  | 10              | 5                | 3                  |

The exporter does the stall detection itself: `/healthz` fails only when a collection loop has not completed a cycle within `health.stall_timeout` (default `2 × collection_interval + 1h`, 1h10m at the default 5m), or after `health.unauthorized_cycles` cycles answered only with 401. The probe thresholds only absorb transient errors, so a stalled pod restarts after `stall_timeout` plus at most 90 seconds. To restart sooner, lower `health.stall_timeout` in `config` (it must exceed `collection_interval`) rather than the probe thresholds. Raising `collection_interval` raises the default `stall_timeout` with it.

`/healthz` answers 200 during startup, so there is no startup probe. `/readyz` answers 503 until every target has completed its first collection cycle, which can last as long as a GitHub rate-limit pause on large orgs. Readiness only gates the bridge Service endpoints and never restarts the pod, but `helm install --wait` waits for it: give `--timeout` enough room.

## Prometheus bridge

With `config.export.prometheus.enabled: true`, set `metrics.service.enabled: true` for a Service on `metrics.port`, and `metrics.serviceMonitor.enabled: true` for a Prometheus Operator ServiceMonitor scraping `/metrics` through it.

## Replicas

The Deployment runs exactly one replica and the count is not configurable. Two exporters for the same targets push and expose the same counters twice, doubling every count. The `Recreate` strategy keeps the old and the new pod from overlapping during upgrades, so a rollout has a short gap in collection instead.

## Verify the chart signature

The chart workflow of this repository signs each chart with keyless [cosign](https://github.com/sigstore/cosign). Only releases published after signing was introduced are signed; v0.18.0 and earlier are not. Verify a version with cosign 3 or newer before installing it:

```bash
cosign verify ghcr.io/gjed/charts/github-activity-exporter:X.Y.Z \
  --certificate-identity-regexp '^https://github.com/gjed/github-activity-exporter/\.github/workflows/(image|chart)\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The container image is signed the same way; see the [repository README](../../README.md#verify-signatures).

## Security

The pod runs as UID/GID 65532 with a read-only root filesystem, no privilege escalation, all capabilities dropped, the `RuntimeDefault` seccomp profile and no service account token. It is admitted by the `restricted` Pod Security Standard.

## Profiles

[`examples/profiles-values.yaml`](examples/profiles-values.yaml) turns on profiles: the exporter pushes Go pprof profiles to the `pprof` receiver of an OpenTelemetry Collector, which forwards them as OTLP profiles (see [Profiles](https://github.com/gjed/github-activity-exporter/blob/main/docs/self-telemetry.md#profiles)). The push is outbound only, so the chart opens no port for it and there is no `/debug/pprof/` endpoint on the health port. The push has no authentication: point `telemetry.profiles.endpoint` at a Collector inside the cluster, never at one reachable from outside it. A bad profiles setting is logged as an error and the pod runs with profiles off.

## PR author cardinality

`collection.pr_author: true` adds the `github.pr.author` attribute to `vcs.change.count`, the `github.pr.created`, `github.pr.merged`, `github.pr.closed` and `github.pr.automerged` counters, `github.pr.lines.added`, `github.pr.lines.removed` and `github.pr.close.duration` (see [PR size and author](https://github.com/gjed/github-activity-exporter/blob/main/docs/metrics.md#pr-size-and-author)). Warning: it is unbounded. Each author and repo pair that merges or closes a PR adds 38 histogram series and up to 4 counter series, each author with open PRs adds one `vcs.change.count` series per state and label, and pairs stay until the pod restarts. On one org of 392 repos it took those histograms from 6,422 to 19,418 series in 30 days. Turn it on per target, for orgs where the author breakdown is worth the series, and watch the active series of your backend after enabling it. Past 2,000 attribute sets on one instrument, counted across all targets of the pod, new sets are recorded in a single `otel.metric.overflow="true"` series with no author, target, org, repo or state. The limit applies to every instrument, including `vcs.change.count` and the four PR counters, so the by-repo and by-state PR panels undercount without an error once it is reached; `vcs.change.count` has an attribute set per repo, state, label and author and can reach it before the histograms do.

`collection.pr_merged_by: true` adds `github.pr.merged_by`, the login of the user who merged the PR, to `github.pr.merged` only (see [PR merger](https://github.com/gjed/github-activity-exporter/blob/main/docs/metrics.md#pr-merger)). It is off by default and unbounded in the same way: one `github.pr.merged` series per merger and repo pair, multiplied by the authors when `collection.pr_author` is also on, kept until the pod restarts. The 2,000 attribute set limit per instrument applies to `github.pr.merged`. The dashboards do not select it and sum over it, so their `github.pr.merged` panels show the same totals, with the first merge of each merger in a repo a cycle late.

`collection.pr_checks: true` records `github.pr.checks`, the open PRs by the state of their head commit's checks and by mergeability (see [PR checks and mergeability](https://github.com/gjed/github-activity-exporter/blob/main/docs/metrics.md#pr-checks-and-mergeability)). It is off by default. A GitHub App needs read access to Commit statuses and Checks for it and a fine-grained PAT Commit statuses (fine-grained PATs have no Checks permission; if the rollup stays forbidden, use a GitHub App or a classic PAT), and the exporter exits at startup naming the missing permission otherwise. It adds up to 30 × (N + 1) series per repo for N labels, kept apart from `vcs.change.count` so that it cannot push it past the 2,000 attribute set limit. `github.pr.open.by_age`, the open PRs by age, is always on and adds up to 10 × (N + 1).

`collection.dependabot_alerts: true` records the open Dependabot alerts of each repo as `github.dependabot.alert.count` (by severity, ecosystem and scope), `github.dependabot.alert.age` (the oldest alert per severity) and `github.dependabot.alerts.enabled` (0 for a repo with alerts off or unreadable), see [Dependabot alerts](https://github.com/gjed/github-activity-exporter/blob/main/docs/metrics.md#dependabot-alerts). It is off by default. A GitHub App needs the Dependabot alerts permission (`vulnerability_alerts`: read), a fine-grained PAT Dependabot alerts: read, and a classic PAT its `repo` scope; the exporter exits at startup naming the missing permission otherwise. It adds at most 8 × E series per repo with alerts for E ecosystems, 4 age series and one `enabled` series for every repo, against the 2,000 attribute sets per instrument of the OpenTelemetry SDK, counted across all targets (measured on an org of 399 repos with 3,097 alerts in 68 of them: 280, 205 and 399). Set it per target under `config.targets[].collection`.

`collection.repo_metadata: true` records the stars, forks, watchers, disk usage, languages and flags of each repo as the `github.repo.*` gauges, see [Repository metadata](https://github.com/gjed/github-activity-exporter/blob/main/docs/metrics.md#repository-metadata). It is off by default and needs no permission beyond the Metadata read every target has. It costs 1 GraphQL point per batch of `graphql_batch_size` repos per cycle and adds up to 5 series and 10 language series per repo, against the 2,000 attribute sets per instrument of the OpenTelemetry SDK, counted across all targets (measured on a user account of 31 repos: 230 series). The Repository row of the KPI dashboard has data only for targets that set it. Set it per target under `config.targets[].collection`.

`collection.pr_items: true` and `collection.issue_items: true` record one series per open PR (`vcs.change.duration`, `vcs.change.time_to_approval`, and `vcs.change.time_to_merge` for the PRs merged in the last 30 days) and per open issue (`github.issue.open.duration`), each with the item's title, so a table can list the oldest ones, see [Per-item series](https://github.com/gjed/github-activity-exporter/blob/main/docs/metrics.md#per-item-series). Both are off by default and independent. `pr_items` adds no request. `issue_items` adds one GraphQL request per 100 open issues per repo per cycle. Titles of private repos reach your metrics backend. Each open item is a series per metric, against the 2,000 attribute sets per instrument of the OpenTelemetry SDK, counted across all targets: past it the rest go to one `otel.metric.overflow="true"` series, so an org with more open items sets `config.export.cardinality_limit` higher. The "Oldest open PRs" table of the PRs dashboard and the "Oldest open issues" table of the KPI dashboard have data only for targets that set the switch.

`collection.milestones: true` records the progress and due date of the open milestones of each repo, and of those closed in the last 30 days, as `github.milestone.items` (issues and pull requests by state) and `github.milestone.due`, see [Milestones](https://github.com/gjed/github-activity-exporter/blob/main/docs/metrics.md#milestones). It is off by default and needs no permission beyond the Issues read and Pull requests read every target has. It costs 1 GraphQL point per batch of `graphql_batch_size` repos per cycle, plus 1 per batch for the repos that closed a milestone in the last 30 days, and adds 5 `items` series and at most 1 `due` series per milestone, against the 2,000 attribute sets per instrument of the OpenTelemetry SDK, counted across all targets (measured on 5 public repos with 32 milestones: 160 and 14). A repo whose milestones hold thousands of items can exceed GitHub's time limit and fails every cycle, alone, see [Collection](https://github.com/gjed/github-activity-exporter/blob/main/docs/collection.md). The Milestones row of the KPI dashboard has data only for targets that set it. Set it per target under `config.targets[].collection`.

## Grafana dashboards

The chart ships the five generated dashboards of its version, each in its own ConfigMap for the Grafana dashboard sidecar:

| Values                   | ConfigMap                         | Dashboard                                                                                                                                                                                                                                                                                                     |
| ------------------------ | --------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `dashboard.kpi.*`        | `<fullname>-dashboard`            | [`dashboards/github-activity.json`](https://github.com/gjed/github-activity-exporter/blob/main/dashboards/github-activity.json): PR and issue KPIs, the milestones row (`collection.milestones`), the repository row (`collection.repo_metadata`) and the oldest open issues table (`collection.issue_items`) |
| `dashboard.exporter.*`   | `<fullname>-exporter-dashboard`   | [`dashboards/github-activity-exporter.json`](https://github.com/gjed/github-activity-exporter/blob/main/dashboards/github-activity-exporter.json): collection cycles, API and OTLP errors, rate limits, self-telemetry                                                                                        |
| `dashboard.renovate.*`   | `<fullname>-renovate-dashboard`   | [`dashboards/github-activity-renovate.json`](https://github.com/gjed/github-activity-exporter/blob/main/dashboards/github-activity-renovate.json): the Renovate bot's PR flow and the Dependency Dashboard queue                                                                                              |
| `dashboard.prs.*`        | `<fullname>-prs-dashboard`        | [`dashboards/github-activity-prs.json`](https://github.com/gjed/github-activity-exporter/blob/main/dashboards/github-activity-prs.json): PR flow, size, close duration and automerge ratio by author and by repo, and the oldest open PRs table (`collection.pr_items`)                                       |
| `dashboard.dependabot.*` | `<fullname>-dependabot-dashboard` | [`dashboards/github-activity-dependabot.json`](https://github.com/gjed/github-activity-exporter/blob/main/dashboards/github-activity-dependabot.json): open Dependabot alerts by severity, repo, ecosystem and scope                                                                                          |

The Dependency Dashboard panels moved from the KPI dashboard to the Renovate dashboard: a release that enables `dashboard.kpi` with a target that has `renovate_dashboard` shows them only with `dashboard.renovate.enabled: true`.

Each is off by default and turned on with its own `enabled: true`. Each ConfigMap carries its own `labels` (default `grafana_dashboard: "1"`) and `annotations`, so they can match different sidecar label selectors and land in different folders, for example `annotations: {grafana_folder: GitHub}` and `annotations: {grafana_folder: Observability}`. Every panel's Min interval is the dashboard variable `$min_step`, default `10m`; it must be at least twice `config.export.interval` and twice `config.collection_interval`. With a longer interval, set `dashboard.minStep` (for example `30m` for `collection_interval: 15m`); it applies to every enabled dashboard.

The five dashboards link to each other through a links bar that keeps the time range and the variables they share. The Renovate dashboard filters `github.pr.author` with its `bot` variable, a regex that defaults to `renovate`, the login the GraphQL API returns for the Renovate app. A bot that runs as a user account has its own login: set `dashboard.renovate.bot` to it, or to `renovate|gjed-renovate` for both. The author panels of the three PR dashboards have data only when a target sets `collection.pr_author`. The Dependabot dashboard has data only when a target sets `collection.dependabot_alerts`; its repo links point to `github.com`, so for a GitHub Enterprise Server target set `dashboard.dependabot.githubHost` to its web host, for example `github.example.com`.

Every ConfigMap is created in the release namespace unless `dashboard.namespace` is set; `dashboard.<name>.namespace` (`kpi`, `exporter`, `renovate`, `prs`, `dependabot`) overrides it for one dashboard. The [Grafana chart](https://github.com/grafana-community/helm-charts/tree/main/charts/grafana)'s dashboard sidecar only watches its own namespace when `sidecar.dashboards.searchNamespace` is unset. With Grafana in `monitoring` and the exporter released in `github-activity-exporter`, point the dashboards at Grafana's namespace:

```yaml
dashboard:
  namespace: monitoring
  kpi:
    enabled: true
    labels:
      grafana_dashboard: "true"
    annotations:
      grafana_folder: GitHub
  exporter:
    enabled: true
    labels:
      grafana_dashboard: "true"
    annotations:
      grafana_folder: GitHub
```

The labels must match the sidecar's `sidecar.dashboards.label` and `labelValue`. The target namespace must exist; the chart does not create it. Whoever installs the release, the Helm user or the ArgoCD project, needs permission to create, update and delete ConfigMaps in that namespace, and the ArgoCD Application's project `destinations` must allow it as well as the release namespace.

`dashboard.enabled`, `dashboard.labels` and `dashboard.annotations` were renamed to `dashboard.kpi.enabled`, `dashboard.kpi.labels` and `dashboard.kpi.annotations`. Rendering fails while a values file still sets them. The KPI ConfigMap keeps its name and data key, so upgrading replaces it in place.
