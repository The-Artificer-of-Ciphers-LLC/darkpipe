# DarkPipe Release Process & Security Updates

This document describes DarkPipe's immutable release pipeline, unpinned latest-container validation policy, pre-release dry-run checklist, and automated CVE / security point-release playbook.

---

## Immutable Release Safety & the 4 Release Checkpoints

GitHub immutable releases cannot be edited or have assets re-uploaded once published. To prevent incomplete releases (such as missing binaries or single-arch images, as occurred in `v1.1.0`), `.github/workflows/release.yml` enforces four sequential checkpoints before a release is made public.

```
Checkpoint 1: preflight
        │
        ▼
Checkpoint 2: build  (12 binaries + 5 multi-arch GHCR images)
        │
        ▼
Checkpoint 3: verify-and-stage-draft  (SHA256SUMS, imagetools inspect, draft release + 13 assets)
        │
        ▼
Checkpoint 4: publish-release  (--draft=false ONLY after Checkpoints 1–3 pass)
```

### Checkpoint 1 (`preflight`)

Validates code, container security, runtime compatibility, and upstream container readiness before any build artifacts are produced:

- **Go vet & tests across all 3 modules:**
  - Root module (`.`)
  - Setup & migration module (`deploy/setup`)
  - Profile server module (`home-device/profiles`)
- **Container security & Podman/Compose validation:**
  - Runs `scripts/verify-container-security.sh`, `scripts/verify-log-redaction.sh`, and Podman/Compose compatibility checks.
- **Upstream multi-arch manifest & changelog inspection:**
  - Runs `scripts/check-upstream-containers.py` against `deploy/upstream-containers.json` to verify that every upstream base image provides both `linux/amd64` and `linux/arm64` manifests and to collect upstream release notes / breaking-change highlights.

### Checkpoint 2 (`build`)

Builds all release binaries and multi-arch container images in parallel:

- **12 cross-compiled binaries:**
  - `darkpipe-setup`, `dns-setup`, and `profile-server` × 4 targets (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`)
- **5 multi-arch GHCR images (`linux/amd64`, `linux/arm64`):**
  - Built via the reusable `.github/workflows/build-prebuilt.yml` workflow with `pull: true` (always pulling the latest validated upstream base images) and `fail-fast: false` (so every image build reports its full status).

### Checkpoint 3 (`verify-and-stage-draft`)

Verifies every artifact and stages an unpublished draft release:

- **Binary & checksum verification:** Verifies all 12 binaries and generates/verifies `SHA256SUMS.txt` (13 release assets total).
- **Multi-arch GHCR manifest & public visibility verification:** Verifies all 5 GHCR images are publicly pullable without authentication and expose both `linux/amd64` and `linux/arm64` manifests via `scripts/verify-ghcr-public.py`.
- **Draft release staging:** Creates a **draft** GitHub Release with the upstream changelog report embedded, uploads all 13 assets (12 binaries + `SHA256SUMS.txt`), and asserts that all 13 assets are attached.

### Checkpoint 4 (`publish-release`)

- Promotes the staged draft release to published (`--draft=false`) **only** after Checkpoints 1–3 pass completely.
- Guarantees that no immutable tag is ever published with missing binaries, missing checksums, or single-architecture container images.

### GHCR Package Visibility (One-Time Setup for New Images)

GitHub Container Registry (GHCR) creates newly pushed packages as `private` by default, and GitHub provides no REST or GraphQL API to change a container package's visibility to `public`.

For any newly created GHCR package:
1. Perform a one-time toggle in the GitHub Web UI while signed in as an org owner or package admin (private packages are hidden when signed out):
   - Open `https://github.com/orgs/<owner>/packages` (or the **Packages** section on the repository's main page).
   - Select the package, click **Package settings** in the bottom-right sidebar, scroll to **Danger Zone**, and choose **Change visibility → Public**.
   - If **Public** is greyed out, enable public package creation under org **Settings → Packages → Package creation**.
2. Verify unauthenticated pullability and multi-arch manifests locally before tagging/publishing:
   ```bash
   python3 scripts/verify-ghcr-public.py --tag vX.Y.Z
   ```

---

## Pre-Release Dry-Run Checklist

Before pushing any release tag (`vX.Y.Z`), complete both dry-run checks:

1. **Run local preflight:**
   ```bash
   bash scripts/release-preflight.sh vX.Y.Z
   ```
   Confirm all Go modules, container security checks, Podman/Compose validations, and upstream container checks pass for the target version.

2. **Run GitHub Actions release dry-run:**
   ```bash
   gh workflow run release.yml -f dry_run=true
   ```
   Wait for the workflow run to complete and inspect its summary to confirm Checkpoints 1–3 succeed without creating or publishing a live release.

3. **Tag and push only after dry-run passes:**
   ```bash
   git tag -a vX.Y.Z -m "Release vX.Y.Z"
   git push origin vX.Y.Z
   ```

---

## Unpinned Latest-Container & Changelog Validation Policy

### Why DarkPipe Uses Floating Latest Tags

Hardcoded container version pins quickly go stale, leaving users exposed to known CVEs and missing critical upstream fixes. Instead of maintaining static version pins across compose files, Dockerfiles, and docs, DarkPipe tracks upstream images using floating latest tags that are **continuously validated before every build and release**.

### How Upstream Validation Works

1. **`deploy/upstream-containers.json`** serves as the single registry manifest of upstream container images, their tracked upstream repositories, and architecture requirements.
2. **`scripts/check-upstream-containers.py`** runs during CI and release preflight to:
   - Query container registries and verify multi-arch (`linux/amd64` and `linux/arm64`) manifest availability for each latest upstream image.
   - Inspect upstream GitHub releases/changelogs since the last validated release.
   - Flag potential breaking changes (for example, major transitions such as Stalwart `0.15` → `1.x`) and embed the upstream changelog report directly into the release notes.

---

## CVE & Security Point-Release Playbook (`vX.Y.(Z+1)`)

### Automated Daily Monitoring (`.github/workflows/upstream-watch.yml`)

`.github/workflows/upstream-watch.yml` runs on a daily schedule to catch upstream CVEs and container changes early:

1. **Trivy Vulnerability Scanning:** Scans DarkPipe's published GHCR images with Trivy for new OS and dependency CVEs.
2. **Multi-Arch Upstream Validation:** Validates that the latest upstream container images still build cleanly for both `linux/amd64` and `linux/arm64`.
3. **Automated Advisory PRs:** When new vulnerabilities or upstream updates are detected, the workflow opens a PR labeled `security` and `point-release` containing upstream changelog highlights and Trivy findings.

> **Note on `CI Gate` for automated PRs:** `upstream-watch.yml` mints a short-lived installation token from the org-owned `taoc-dependabot-updater` GitHub App via org `vars.APP_ID` + `secrets.APP_PRIVATE_KEY` (falling back to `secrets.UPSTREAM_WATCH_TOKEN` or `secrets.GITHUB_TOKEN`). Because GitHub Actions does not trigger `pull_request` workflows from `GITHUB_TOKEN`, if neither the GitHub App credentials nor `UPSTREAM_WATCH_TOKEN` are available, close and reopen the generated PR (or push an empty commit) so `CI Gate` runs before merging.

### Automated Dependabot Auto-Merge & Coalesced Point Releases

- **Dependabot grouping & auto-merge (`.github/dependabot.yml`, `.github/workflows/dependabot-auto-merge.yml`):** Weekly minor/patch updates are grouped per ecosystem and automatically queued into the `main` GitHub Merge Queue (`SQUASH`, with `merge_group` CI checks) once `CI Gate` and `CodeQL` pass. Major version bumps are left ungrouped and require manual review. `dependabot-auto-merge.yml` mints a short-lived installation token from the org-owned `taoc-dependabot-updater` GitHub App via org `vars.APP_ID` + `secrets.APP_PRIVATE_KEY` (falling back to `DEPENDABOT_AUTO_MERGE_TOKEN` / `UPSTREAM_WATCH_TOKEN` / `GITHUB_TOKEN`) so enqueuing and merging trigger `merge_group` CI and `Auto Point Release` immediately.
- **Automated security point releases (`.github/workflows/auto-point-release.yml`):** When shipped runtime dependency files (`go.mod`/`go.sum` across the three Go modules or `deploy/upstream-containers.json`) are updated on `main` (triggered on `push` or via `workflow_run` when a `merge_group` `CI` run completes), `Auto Point Release` waits until any queued Go Dependabot PRs finish merging and then invokes the 4-checkpoint `release.yml` pipeline to tag and publish `vX.Y.(Z+1)`. A daily `06:30 UTC` schedule acts as a safety sweep so coalesced updates are never missed.

### Maintainer Point-Release Checklist

When a `security` / `point-release` PR is opened (or an urgent CVE is reported):

1. **Review breaking changes:** Inspect the upstream changelog highlights in the PR and the output of `scripts/check-upstream-containers.py` (paying close attention to major upstream bumps like Stalwart `0.15` → `1.x`, config schema changes, or volume permissions).
2. **Merge the update PR:** Verify CI passes and merge any required configuration/template updates into `main`.
3. **Bump TrueNAS Scale app metadata:** Update the version in `deploy/templates/truenas-scale/app.yaml` to `vX.Y.(Z+1)`.
4. **Run dry-run preflight:**
   ```bash
   bash scripts/release-preflight.sh vX.Y.(Z+1)
   gh workflow run release.yml -f dry_run=true
   ```
5. **Tag and publish `vX.Y.(Z+1)`:**
   ```bash
   git tag -a vX.Y.(Z+1) -m "Security point release vX.Y.(Z+1)"
   git push origin vX.Y.(Z+1)
   ```
   The 4-checkpoint `release.yml` pipeline will build, verify, stage, and publish the immutable point release.
