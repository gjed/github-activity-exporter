# Tasks

## 1. Config

- [ ] 1.1 Add `include_topics` and `exclude_topics` to `OrgConfig` and reject empty entries in `validate`; verify with a config load test for the new keys and a test for the empty-string error

## 2. Discovery

- [ ] 2.1 Apply the topic rules in `Discoverer.filter` with a debug log per exclusion; verify with table tests for include only, exclude only, both, case-insensitive match, a repo with no topics, combination with the name filters and `include_archived`, the installation list, and explicit `repos:` left unfiltered

## 3. Docs

- [ ] 3.1 Document the keys and the selection rules in `docs/configuration.md`; verify markdown lint passes on the file

## 4. Verification

- [ ] 4.1 Run `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` (no diff) and `make test-integration`
- [ ] 4.2 Run the binary against a config that selects by topic and verify the debug log names the repos excluded by topic

## Workflow follow-up

- Archive the change with `openspec archive discovery-topics` before the final commit.
