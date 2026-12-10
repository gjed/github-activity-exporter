## ADDED Requirements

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
