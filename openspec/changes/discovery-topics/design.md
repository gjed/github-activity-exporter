# Design

## Context

`Discoverer.filter` receives the `*github.Repository` list from `listOrg`, `listUser` or `listInstallation` and applies archived, fork, `include_repos` and `exclude_repos` checks, logging each exclusion at debug level with `vcs.owner.name` and `vcs.repository.name`. `github.Repository.Topics` is populated by all three list endpoints.

## Goals / Non-Goals

**Goals:**

- Let a repo owner opt a repo in or out with a topic.
- No extra API call and no new refresh logic.

**Non-Goals:**

- Org custom properties (`GET /orgs/{org}/properties/values`): org-only, another permission, not widely rolled out.
- The Search API.
- Topic globs.

## Decisions

### Topics come from the list response

The REST description gives `topics` on the `repository` schema that `GET /installation/repositories` returns, as on the org and user lists. A check against `GET /users/gjed/repos` shows `topics` in the payload. A topic change is picked up at the next `discovery.refresh_interval`, with nothing added to the refresh.

### Match: exact, case-insensitive

GitHub lowercases topics, so `strings.EqualFold` on the config value is enough and nothing is normalised at load time. Globs are not supported: topics have a closed character set and the name globs already cover patterns.

### Filter order and logs

Topic checks run after the existing name checks, so a repo excluded by name keeps its current log line. Two new debug messages follow the existing shape: `excluding repo (no include topic)` and `excluding repo (has exclude topic)`. The second carries a `topic` attribute with the matching exclude topic.

### Validation rejects empty strings

An empty `include_topics` entry never matches and silently drops every repo; an empty `exclude_topics` entry does nothing. Both are mistakes, so `validate` fails with the target and org named.

### Explicit repos are not filtered

`repos:` names a repo, which is already a selection. They skip `filter` today and stay that way.

### Helm chart

The chart passes `config` through untouched and documents no discovery key (`include_repos` is not in it), so the new keys need no chart change.

## Risks / Trade-offs

- \[A repo with no topics under `include_topics` is dropped\] → the intended meaning of an include list, documented.
- \[Topic edits take up to `refresh_interval` to apply\] → same as new or deleted repos.
