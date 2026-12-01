# Tasks

## 1. Image workflow

- [x] 1.1 In `.github/workflows/image.yml`: `id` on the build-push-action step, `sigstore/cosign-installer` pinned by SHA, `cosign sign --yes` of `ghcr.io/gjed/github-activity-exporter@<digest output>`; workflow permissions `contents: read`, job permissions `contents: read`, `packages: write`, `id-token: write`; `actionlint`

## 2. Chart workflow

- [x] 2.1 In the `.github/workflows/chart.yml` publish job: capture and validate the `Digest:` line of `helm push` (fail when missing), `sigstore/cosign-installer`, `cosign login` and `cosign sign --yes` of `ghcr.io/gjed/charts/github-activity-exporter@<digest>`; `id-token: write` on that job only; `actionlint`
- [x] 2.2 Prove the digest plumbing against a local `registry:2`: multi-arch `docker buildx build --push` (metadata `containerimage.digest`) and `helm push` (`Digest:` line), `cosign sign --key` and `cosign verify --key` by digest and by tag for both; the missing-digest branch exits 1

## 3. Docs

- [x] 3.1 `cosign verify` examples for the image and the chart in `README.md` and `charts/github-activity-exporter/README.md`, with the note that earlier releases are unsigned; flags checked against `cosign verify --help` for the pinned cosign
- [x] 3.2 `CONTRIBUTING.md` CI rows for `image` and `chart publish` mention signing; markdown lint on every changed `.md` file

## Workflow follow-up

- `openspec archive release-cosign-signing` before the final commit
