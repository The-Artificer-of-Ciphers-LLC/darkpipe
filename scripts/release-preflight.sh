#!/usr/bin/env bash
set -euo pipefail

# DarkPipe release preflight verification script.
# Usage: ./scripts/release-preflight.sh [vX.Y.Z]

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

TARGET_TAG="${1:-}"
FAILURES=0

pass() {
  printf "\033[32m[PASS]\033[0m %s\n" "$1"
}

warn() {
  printf "\033[33m[WARN]\033[0m %s\n" "$1"
}

fail() {
  printf "\033[31m[FAIL]\033[0m %s\n" "$1" >&2
  FAILURES=$((FAILURES + 1))
}

echo "=== DarkPipe Release Preflight ==="

# 1. Git status & branch checks
current_branch="$(git rev-parse --abbrev-ref HEAD)"
if [[ "$current_branch" != "main" ]]; then
  fail "Current git branch is '$current_branch' (expected 'main')"
else
  pass "Git branch is 'main'"
fi

if ! git diff --quiet || ! git diff --cached --quiet; then
  fail "Tracked working tree has uncommitted changes"
else
  pass "Tracked working tree is clean"
fi

if git rev-parse --verify origin/main >/dev/null 2>&1; then
  behind_count="$(git rev-list --count HEAD..origin/main)"
  if [[ "$behind_count" -gt 0 ]]; then
    warn "Local 'main' is behind 'origin/main' by $behind_count commit(s)"
  else
    pass "Local 'main' is up to date with 'origin/main'"
  fi
else
  warn "Remote 'origin/main' not found; skipping behind check"
fi

# 2. Optional tag & TrueNAS app.yaml version check
if [[ -n "$TARGET_TAG" ]]; then
  if [[ ! "$TARGET_TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    fail "Target tag '$TARGET_TAG' does not match vX.Y.Z"
  else
    expected_ver="${TARGET_TAG#v}"
    app_yaml="deploy/templates/truenas-scale/app.yaml"
    app_ver="$(sed -n 's/^app_version:[[:space:]]*"\([^"]*\)".*/\1/p' "$app_yaml" | head -n1)"
    chart_ver="$(sed -n 's/^version:[[:space:]]*"\([^"]*\)".*/\1/p' "$app_yaml" | head -n1)"
    if [[ "$app_ver" == "$expected_ver" && "$chart_ver" == "$expected_ver" ]]; then
      pass "TrueNAS app.yaml app_version and version match $expected_ver"
    else
      fail "TrueNAS app.yaml mismatch (app_version='$app_ver', version='$chart_ver', expected='$expected_ver')"
    fi
  fi
fi

# 3. Upstream container checker unit tests & live preflight
echo "--- Upstream container checks ---"
if python3 -m unittest scripts/test_check_upstream_containers.py; then
  pass "test_check_upstream_containers.py"
else
  fail "test_check_upstream_containers.py"
fi

if python3 scripts/check-upstream-containers.py --mode preflight; then
  pass "check-upstream-containers.py --mode preflight"
else
  fail "check-upstream-containers.py --mode preflight"
fi

# 3b. GHCR public visibility verifier unit tests & live check
echo "--- GHCR public visibility checks ---"
if python3 -m unittest scripts/test_verify_ghcr_public.py; then
  pass "test_verify_ghcr_public.py"
else
  fail "test_verify_ghcr_public.py"
fi

if [[ "${DARKPIPE_SKIP_GHCR_PUBLIC_CHECK:-0}" == "1" ]]; then
  warn "Skipping live GHCR public visibility check (DARKPIPE_SKIP_GHCR_PUBLIC_CHECK=1)"
else
  GHCR_REPO="The-Artificer-of-Ciphers-LLC/darkpipe"
  if origin_url="$(git remote get-url origin 2>/dev/null || true)"; then
    parsed_repo="$(printf '%s' "$origin_url" | sed -E 's#^((https?|ssh)://[^/]+/|git@[^:]+:)##; s#\.git$##')"
    if [[ "$parsed_repo" =~ ^[^/]+/[^/]+$ ]]; then
      GHCR_REPO="$parsed_repo"
    fi
  fi
  if python3 scripts/verify-ghcr-public.py --repo "${GHCR_REPO}" --tag latest --platforms linux/amd64,linux/arm64; then
    pass "verify-ghcr-public.py --repo ${GHCR_REPO} --tag latest"
  else
    fail "verify-ghcr-public.py --repo ${GHCR_REPO} --tag latest"
  fi
fi

# 4. Security & compatibility verification scripts
echo "--- Verification scripts ---"
for script in \
  scripts/verify-container-security.sh \
  scripts/verify-podman-compat.sh \
  scripts/verify-log-redaction.sh; do
  if bash "$script"; then
    pass "$script"
  else
    fail "$script"
  fi
done

# 5. Go vet & tests across all Go modules
echo "--- Go vet & test ---"
for mod_dir in "." "deploy/setup" "home-device/profiles"; do
  if (cd "$mod_dir" && go vet ./... && go test ./...); then
    pass "go vet & go test in $mod_dir"
  else
    fail "go vet & go test in $mod_dir"
  fi
done

echo ""
if [[ "$FAILURES" -gt 0 ]]; then
  echo "=== Release Preflight FAILED ($FAILURES failure(s)) ===" >&2
  exit 1
fi

echo "=== Release Preflight PASSED ==="
echo "Next steps:"
echo "  1. gh workflow run release.yml -f dry_run=true"
if [[ -n "$TARGET_TAG" ]]; then
  echo "  2. git tag $TARGET_TAG && git push origin $TARGET_TAG"
else
  echo "  2. git tag vX.Y.Z && git push origin vX.Y.Z"
fi
