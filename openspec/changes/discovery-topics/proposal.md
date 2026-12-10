# Proposal

## Why

Discovery selects repos by name globs only, which works when repo names follow a convention. A repo owner cannot opt a repo in or out without a change to the exporter config. GitHub topics are set by the repo owner and already come back on every repo that discovery lists ([#181](https://github.com/gjed/github-activity-exporter/issues/181)).

## What Changes

- New `orgs[].include_topics` and `orgs[].exclude_topics`: a discovered repo is kept only if it has at least one `include_topics` topic (when the list is set) and none of the `exclude_topics` topics.
- Exact match, case-insensitive, no globs.
- Topics combine with `include_repos`, `exclude_repos`, `include_archived` and fork exclusion: a repo must pass all of them. They apply to user accounts as to organizations.
- Explicit `repos:` entries are never filtered by topic.
- A topic added or removed takes effect at the next discovery refresh.
- Config validation rejects an empty topic string.
- Each exclusion is logged at debug level, naming the topic rule.
- `docs/configuration.md` documents the keys.

## Capabilities

### New Capabilities

### Modified Capabilities

- `repo-discovery`: autodiscovery can select repos by topic.

## Impact

- `internal/config/config.go`: two fields on `OrgConfig`, empty-string validation.
- `internal/discovery/discoverer.go`: `Discoverer.filter` reads `topics` from the `*github.Repository` it already holds.
- No extra API call: `GET /orgs/{org}/repos`, `GET /users/{user}/repos`, `GET /user/repos` and `GET /installation/repositories` all return `topics` on each repo.
- `docs/configuration.md`. The Helm chart passes `config` through and documents no discovery key, so it needs no change.
