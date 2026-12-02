## 1. e2e runner

- [ ] 1.1 Accept `[$__range]` on instant targets in `checkPanelTarget`, substituted with the e2e window; require stat panel targets to be instant

## 2. Macros and template

- [ ] 2.1 `_macros.j2`: `type` and `w` on `panel`, `instant` on `target`, `total` shape in `expr`, `note` on `brief`
- [ ] 2.2 Summary row in `dashboard.json.j2`; `make generate`, no hand edits to generated files

## 3. e2e checks

- [ ] 3.1 The KPI dashboard must have stat targets, and the two-instance gauge check must include one
- [ ] 3.2 Counter stats against the events the mock recorded

## 4. Docs

- [ ] 4.1 Update `docs/dashboards.md`

## 5. Validate

- [ ] 5.1 `go build ./...`, `go test -race ./...`, `golangci-lint run`, `make check-schema`, `make generate` clean, `make test-e2e`, `helm lint` and `kubeconform` on every values file
- [ ] 5.2 Lint changed markdown, `openspec archive dashboard-summary-row`
