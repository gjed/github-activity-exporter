# repo-discovery Specification

## Purpose

Resolve the set of repositories to collect from: org autodiscovery with include/exclude globs, explicit repo lists, multiple orgs, archived/fork exclusion, and periodic refresh.

## Requirements

### Requirement: Org autodiscovery

The system SHALL automatically discover all repositories within a configured GitHub organization without requiring a manual list.

#### Scenario: All non-archived non-fork repos discovered

- **WHEN** a target has an org configured with no explicit repo list
- **THEN** the exporter discovers all non-archived, non-forked repositories in that org on startup

#### Scenario: Include filter narrows discovery

- **WHEN** `orgs[].include_repos` contains glob patterns (e.g., `carbonio-*`)
- **THEN** only repositories whose names match at least one pattern are monitored

#### Scenario: Exclude filter removes repos

- **WHEN** `orgs[].exclude_repos` contains glob patterns (e.g., `*-i18n`, `archived-*`)
- **THEN** repositories matching any exclude pattern are omitted from the monitored set

#### Scenario: Include and exclude applied together

- **WHEN** both include and exclude patterns are configured
- **THEN** include is applied first, then exclude is applied to the result

### Requirement: Explicit repo list

The system SHALL support monitoring a manually specified list of repositories identified by `owner/name`, bypassing autodiscovery.

#### Scenario: Only listed repos monitored

- **WHEN** `repos` list is configured with `["zextras/carbonio-files-ce", "zextras/carbonio-auth"]`
- **THEN** exactly those two repositories are monitored, regardless of org membership

### Requirement: Multi-org per target

The system SHALL allow a single target to monitor multiple organizations, each with its own include/exclude filters.

#### Scenario: Two orgs in one target

- **WHEN** a target lists two orgs with different exclude patterns
- **THEN** repos from both orgs are discovered and monitored independently

### Requirement: Archived and fork exclusion

The system SHALL exclude archived and forked repositories from autodiscovery by default.

#### Scenario: Archived repos excluded

- **WHEN** autodiscovery runs and `include_archived` is not set
- **THEN** archived repositories are not included

#### Scenario: Archived repos opt-in

- **WHEN** `include_archived: true` is set for an org
- **THEN** archived repositories are included in the monitored set

### Requirement: Incremental refresh

The system SHALL refresh the discovered repository list of each target every `discovery.refresh_interval` for as long as the target's collection loop runs, to pick up newly created repos and drop removed ones. A failed refresh SHALL keep the last successfully discovered list, be logged, and be counted in `github_exporter.api.errors`.

#### Scenario: New repo appears after refresh

- **WHEN** a new repository is created in a monitored org and one refresh interval elapses
- **THEN** the new repo is included in the next collection cycle

#### Scenario: Default refresh interval

- **WHEN** `discovery.refresh_interval` is not configured
- **THEN** the repo list is refreshed every 60 minutes

#### Scenario: Removed repo stops being collected

- **WHEN** a monitored repository is deleted, archived or filtered out and one refresh interval elapses
- **THEN** the next collection cycle no longer collects it and its series are no longer reported

#### Scenario: Failed refresh keeps the last list

- **WHEN** a refresh fails, for example on a GitHub 5xx
- **THEN** collection cycles keep using the last successfully discovered list, an error is logged naming the target, and `github_exporter.api.errors` is incremented with `github.api.endpoint` `rest.repos`

#### Scenario: Startup discovery runs once

- **WHEN** the exporter starts
- **THEN** each target lists its repositories once before its first collection cycle, not once for the cycle and again for the refresh

### Requirement: Discovery logged at startup

The system SHALL log the final list of monitored repositories at `info` level on startup and after each refresh.

#### Scenario: Repo list logged

- **WHEN** discovery completes
- **THEN** a log line lists all discovered repos for each target (or a count if over 20 repos)

### Requirement: Owner type detection

The system SHALL determine whether each owner listed under `orgs` is an organization or a user account before listing its repositories, and SHALL reuse that result for the rest of the process lifetime.

#### Scenario: Organization owner

- **WHEN** an `orgs` entry names an organization
- **THEN** its repositories are discovered as for any organization

#### Scenario: Type looked up once

- **WHEN** discovery refreshes several times for the same owner
- **THEN** the owner type is requested from GitHub only once

#### Scenario: Unknown owner

- **WHEN** an `orgs` entry names an owner that GitHub reports as not found
- **THEN** discovery fails with an error naming the target and the owner, and the lookup is retried on the next refresh

### Requirement: User account autodiscovery

The system SHALL discover the repositories owned by a user account listed under `orgs`, applying `include_repos`, `exclude_repos`, `include_archived` and fork exclusion as for organizations.

#### Scenario: PAT owned by the user

- **WHEN** an `orgs` entry names the user that owns the target's PAT
- **THEN** the user's public and private repositories are discovered

#### Scenario: PAT of another identity

- **WHEN** an `orgs` entry names a user other than the PAT owner
- **THEN** only that user's public repositories are discovered

#### Scenario: GitHub App installed on the user account

- **WHEN** the target authenticates as a GitHub App installation and an `orgs` entry names a user account
- **THEN** the repositories of that installation owned by the user are discovered

#### Scenario: Filters apply to user accounts

- **WHEN** a user account entry sets `include_repos`, `exclude_repos` or `include_archived`
- **THEN** they narrow or widen the discovered set exactly as for an organization

### Requirement: Topic selection

The system SHALL select autodiscovered repositories by GitHub topic through `orgs[].include_topics` and `orgs[].exclude_topics`. A repository SHALL be kept only if it has at least one `include_topics` topic, when that list is non-empty, and none of the `exclude_topics` topics. Topics SHALL match exactly and case-insensitively, and SHALL combine with the other selection rules. The system SHALL read topics from the repository lists discovery already requests.

#### Scenario: Include topics narrow discovery

- **WHEN** `include_topics` is `[monitored]` and a repo has the topics `monitored` and `go`
- **THEN** the repo is kept, and a repo without the topic `monitored` is omitted

#### Scenario: Any include topic is enough

- **WHEN** `include_topics` is `[a, b]` and a repo has only the topic `b`
- **THEN** the repo is kept

#### Scenario: Exclude topics remove repos

- **WHEN** `exclude_topics` is `[no-metrics]` and a repo has the topic `no-metrics`
- **THEN** the repo is omitted, and a repo without it is kept

#### Scenario: Include and exclude topics together

- **WHEN** a repo has a topic in `include_topics` and a topic in `exclude_topics`
- **THEN** the repo is omitted

#### Scenario: Topics match case-insensitively

- **WHEN** `include_topics` is `[Monitored]` and a repo has the topic `monitored`
- **THEN** the repo is kept

#### Scenario: Repo without topics under include topics

- **WHEN** `include_topics` is non-empty and a repo has no topics
- **THEN** the repo is omitted

#### Scenario: No topic filter configured

- **WHEN** neither `include_topics` nor `exclude_topics` is set
- **THEN** repos are selected as before, whatever their topics

#### Scenario: Topics combine with the other selection rules

- **WHEN** a repo has a matching include topic but is excluded by `exclude_repos`, is outside `include_repos`, or is archived while `include_archived` is not set
- **THEN** the repo is omitted

#### Scenario: Topics on user accounts and App installations

- **WHEN** a user account entry sets `include_topics` or `exclude_topics`, with a PAT or with a GitHub App installation
- **THEN** they select repos exactly as for an organization

#### Scenario: Explicit repos are not filtered by topic

- **WHEN** a repo is listed under `repos` and has none of the `include_topics` topics
- **THEN** the repo is still monitored

#### Scenario: Topic change takes effect at the next refresh

- **WHEN** a topic is added to or removed from a repo and one refresh interval elapses
- **THEN** the repo is included or dropped in the next collection cycle

#### Scenario: Exclusion is logged

- **WHEN** a repo is omitted by a topic rule
- **THEN** a debug log line names the owner, the repo and the rule that excluded it

#### Scenario: Empty topic is rejected

- **WHEN** `include_topics` or `exclude_topics` contains an empty string
- **THEN** config loading fails with an error naming the target and the org
