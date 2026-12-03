#!/usr/bin/env python3
"""Check upstream container images for architecture coverage, new versions, and changelogs."""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import urllib.error
import urllib.request
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional, Tuple

SECURITY_PATTERN = re.compile(
    r"cve-\d+-\d+|ghsa-|security|vulnerability|advisory|injection|ssrf|rce|bypass",
    re.IGNORECASE,
)
BREAKING_PATTERN = re.compile(
    r"breaking|incompatible|cannot be upgraded in place|migration|removed|renamed",
    re.IGNORECASE,
)

DOCKER_HUB_TAG_URL = "https://hub.docker.com/v2/repositories/{repo}/tags/{tag}"
DOCKER_HUB_TAGS_LIST_URL = "https://hub.docker.com/v2/repositories/{repo}/tags?page_size=100"
GITHUB_RELEASES_URL = "https://api.github.com/repos/{repo}/releases?per_page=10"

# Official images whose concrete version is resolved from Docker Hub tags rather than GitHub releases.
DOCKER_HUB_VERSIONED_CONTAINERS = {"alpine", "golang", "redis"}

Fetcher = Callable[[str, Optional[Dict[str, str]]], Any]


def default_http_fetch_json(url: str, headers: Optional[Dict[str, str]] = None) -> Any:
    """Fetch JSON from a URL using Python stdlib urllib."""
    req_headers = {
        "User-Agent": "darkpipe-upstream-container-check/1.0",
        "Accept": "application/json",
    }
    if headers:
        req_headers.update(headers)
    req = urllib.request.Request(url, headers=req_headers)
    with urllib.request.urlopen(req, timeout=20) as resp:
        charset = resp.headers.get_content_charset() or "utf-8"
        return json.loads(resp.read().decode(charset))


def github_headers() -> Dict[str, str]:
    """Build headers for GitHub API requests, using GITHUB_TOKEN if set."""
    headers = {"Accept": "application/vnd.github+json"}
    token = os.environ.get("GITHUB_TOKEN", "").strip()
    if token:
        headers["Authorization"] = f"Bearer {token}"
    return headers


def normalize_version(version: Optional[str]) -> str:
    """Normalize a version string for equality comparison."""
    if not version:
        return ""
    return version.strip().lstrip("vV")


def classify_changelog(text: str) -> Dict[str, Any]:
    """Classify changelog text for security updates and breaking changes."""
    if not text:
        return {
            "security_update": False,
            "breaking_change": False,
            "security_matches": [],
            "breaking_matches": [],
        }
    sec_matches = sorted({m.group(0).lower() for m in SECURITY_PATTERN.finditer(text)})
    brk_matches = sorted({m.group(0).lower() for m in BREAKING_PATTERN.finditer(text)})
    return {
        "security_update": bool(sec_matches),
        "breaking_change": bool(brk_matches),
        "security_matches": sec_matches,
        "breaking_matches": brk_matches,
    }


def extract_docker_hub_tag_info(tag_payload: Dict[str, Any]) -> Dict[str, Any]:
    """Extract architectures, digest, and last_updated from a Docker Hub tag response."""
    architectures: List[str] = []
    seen = set()
    for img in tag_payload.get("images", []) or []:
        arch = img.get("architecture")
        img_os = img.get("os")
        if not arch or arch == "unknown" or img_os == "unknown":
            continue
        if arch not in seen:
            seen.add(arch)
            architectures.append(arch)
    return {
        "architectures": architectures,
        "digest": tag_payload.get("digest"),
        "last_updated": tag_payload.get("last_updated"),
    }


def _select_concrete_docker_tag(
    name: str,
    floating_tag: str,
    target_digest: Optional[str],
    tags_payload: Dict[str, Any],
) -> Optional[str]:
    """Resolve a concrete version tag from Docker Hub's tags list."""
    results = tags_payload.get("results", []) or []
    version_patterns = {
        "alpine": re.compile(r"^\d+\.\d+\.\d+$"),
        "golang": re.compile(r"^\d+\.\d+(?:\.\d+)?-alpine$"),
        "redis": re.compile(r"^\d+\.\d+\.\d+-alpine$"),
    }
    pattern = version_patterns.get(name, re.compile(r"^\d+\.\d+"))

    # Prefer a concrete tag sharing the exact same manifest digest as the floating tag.
    if target_digest:
        digest_matches = [
            item.get("name", "")
            for item in results
            if item.get("digest") == target_digest
            and item.get("name")
            and item.get("name") != floating_tag
            and pattern.match(item.get("name", ""))
        ]
        if digest_matches:
            # Prefer the most specific (longest) matching tag, e.g. 1.26.1-alpine over 1.26-alpine.
            digest_matches.sort(key=lambda s: (len(s), s), reverse=True)
            return digest_matches[0]

    # Fallback: pick the first tag matching the version pattern.
    for item in results:
        tag_name = item.get("name", "")
        if tag_name and tag_name != floating_tag and pattern.match(tag_name):
            return tag_name

    return None


def _collect_github_releases(
    repo: str,
    last_validated_version: Optional[str],
    fetcher: Fetcher,
) -> Tuple[Optional[str], List[Dict[str, str]]]:
    """Fetch GitHub releases and collect release notes newer than last_validated_version."""
    url = GITHUB_RELEASES_URL.format(repo=repo)
    releases = fetcher(url, github_headers())
    if not isinstance(releases, list):
        return None, []

    stable_releases = [
        r for r in releases if not r.get("draft", False) and not r.get("prerelease", False)
    ]
    if not stable_releases:
        return None, []

    latest_tag = stable_releases[0].get("tag_name")
    norm_validated = normalize_version(last_validated_version)
    collected: List[Dict[str, str]] = []

    for rel in stable_releases:
        tag_name = rel.get("tag_name") or ""
        if norm_validated and normalize_version(tag_name) == norm_validated:
            break
        body = (rel.get("body") or "").strip()
        collected.append(
            {
                "repo": repo,
                "version": tag_name,
                "published_at": rel.get("published_at") or "",
                "body": body,
            }
        )

    return latest_tag, collected


def _summarize_highlights(notes: List[Dict[str, str]], max_items: int = 3) -> List[str]:
    """Extract concise non-empty highlight lines from collected release notes."""
    highlights: List[str] = []
    for note in notes:
        body = note.get("body", "")
        if not body:
            continue
        for raw_line in body.splitlines():
            line = raw_line.strip()
            if not line or line.startswith("<!--"):
                continue
            cleaned = line.lstrip("#-* ").strip()
            if not cleaned:
                continue
            highlights.append(f"[{note['repo']} {note['version']}] {cleaned[:180]}")
            if len(highlights) >= max_items:
                return highlights
    return highlights


def check_container(
    name: str,
    spec: Dict[str, Any],
    fetcher: Fetcher = default_http_fetch_json,
) -> Dict[str, Any]:
    """Check a single container entry against Docker Hub and GitHub."""
    docker_repo = spec["docker_hub_repo"]
    tag = spec["tag"]
    required_archs = list(spec.get("required_architectures", ["amd64", "arm64"]))
    last_validated = spec.get("last_validated_version", "")
    github_repo = spec.get("github_repo")
    changelog_github_repo = spec.get("changelog_github_repo")

    errors: List[str] = []
    available_archs: List[str] = []
    digest: Optional[str] = None
    last_updated: Optional[str] = None

    # 1. Query Docker Hub tag API.
    tag_url = DOCKER_HUB_TAG_URL.format(repo=docker_repo, tag=tag)
    try:
        tag_payload = fetcher(tag_url, None)
        tag_info = extract_docker_hub_tag_info(tag_payload)
        available_archs = tag_info["architectures"]
        digest = tag_info["digest"]
        last_updated = tag_info["last_updated"]
    except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError, ValueError) as exc:
        errors.append(f"Docker Hub tag query failed: {exc}")

    missing_archs = [a for a in required_archs if a not in available_archs]

    # 2. Resolve latest upstream version and collect release notes.
    resolved_version: Optional[str] = None
    release_notes: List[Dict[str, str]] = []

    if name in DOCKER_HUB_VERSIONED_CONTAINERS or not github_repo:
        tags_url = DOCKER_HUB_TAGS_LIST_URL.format(repo=docker_repo)
        try:
            tags_payload = fetcher(tags_url, None)
            resolved_version = _select_concrete_docker_tag(name, tag, digest, tags_payload)
        except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError, ValueError) as exc:
            errors.append(f"Docker Hub tags list query failed: {exc}")

    if github_repo:
        try:
            gh_latest, gh_notes = _collect_github_releases(github_repo, last_validated, fetcher)
            if name not in DOCKER_HUB_VERSIONED_CONTAINERS and gh_latest:
                resolved_version = gh_latest
            release_notes.extend(gh_notes)
        except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError, ValueError) as exc:
            errors.append(f"GitHub releases query failed for {github_repo}: {exc}")

    if changelog_github_repo:
        try:
            _, extra_notes = _collect_github_releases(changelog_github_repo, last_validated, fetcher)
            release_notes.extend(extra_notes)
        except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError, ValueError) as exc:
            errors.append(f"GitHub changelog query failed for {changelog_github_repo}: {exc}")

    if not resolved_version:
        resolved_version = last_validated or tag

    version_changed = normalize_version(resolved_version) != normalize_version(last_validated)

    # Only classify changelogs from releases newer than last_validated_version when updated,
    # or if release_notes were explicitly collected for a version bump.
    relevant_notes = release_notes if version_changed else []
    combined_changelog = "\n".join(n.get("body", "") for n in relevant_notes)
    classification = classify_changelog(combined_changelog)
    highlights = _summarize_highlights(relevant_notes)

    return {
        "name": name,
        "image": spec["image"],
        "docker_hub_repo": docker_repo,
        "tag": tag,
        "github_repo": github_repo,
        "changelog_github_repo": changelog_github_repo,
        "required_architectures": required_archs,
        "available_architectures": available_archs,
        "missing_architectures": missing_archs,
        "digest": digest,
        "last_updated": last_updated,
        "last_validated_version": last_validated,
        "resolved_version": resolved_version,
        "version_changed": version_changed,
        "security_update": classification["security_update"],
        "breaking_change": classification["breaking_change"],
        "security_matches": classification["security_matches"],
        "breaking_matches": classification["breaking_matches"],
        "changelog_highlights": highlights,
        "errors": errors,
    }


def evaluate_manifest(
    manifest: Dict[str, Any],
    mode: str = "preflight",
    fetcher: Fetcher = default_http_fetch_json,
) -> Dict[str, Any]:
    """Check all containers in a manifest and build the aggregate report."""
    containers_spec = manifest.get("containers", {})
    results: Dict[str, Dict[str, Any]] = {}

    for name, spec in containers_spec.items():
        results[name] = check_container(name, spec, fetcher=fetcher)

    updates_available = any(r["version_changed"] for r in results.values())
    security_updates = any(r["security_update"] for r in results.values())
    breaking_changes = any(r["breaking_change"] for r in results.values())
    missing_arch_containers = [
        name for name, r in results.items() if r["missing_architectures"]
    ]
    error_containers = [name for name, r in results.items() if r["errors"]]

    if security_updates:
        recommended_action = "security-point-release"
    elif updates_available:
        recommended_action = "point-release"
    else:
        recommended_action = "none"

    return {
        "checked_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "mode": mode,
        "updates_available": updates_available,
        "security_updates": security_updates,
        "breaking_changes": breaking_changes,
        "recommended_action": recommended_action,
        "missing_arch_containers": missing_arch_containers,
        "error_containers": error_containers,
        "containers": results,
    }


def render_markdown(report: Dict[str, Any]) -> str:
    """Render a concise Markdown report from the evaluation results."""
    lines = [
        "# Upstream Container Report",
        "",
        f"- **Checked at:** `{report['checked_at']}`",
        f"- **Mode:** `{report['mode']}`",
        f"- **Updates available:** `{str(report['updates_available']).lower()}`",
        f"- **Security updates:** `{str(report['security_updates']).lower()}`",
        f"- **Breaking changes:** `{str(report['breaking_changes']).lower()}`",
        f"- **Recommended action:** `{report['recommended_action']}`",
        "",
        "| Container | Image | Validated | Latest | Status | Architectures | Flags |",
        "| --- | --- | --- | --- | --- | --- | --- |",
    ]

    for name, item in report["containers"].items():
        status = "update-available" if item["version_changed"] else "up-to-date"
        if item["errors"]:
            status = "error"
        archs = ", ".join(item["available_architectures"]) or "none"
        if item["missing_architectures"]:
            archs += f" (missing: {', '.join(item['missing_architectures'])})"
        flags: List[str] = []
        if item["security_update"]:
            flags.append("security_update")
        if item["breaking_change"]:
            flags.append("breaking_change")
        flags_str = ", ".join(flags) if flags else "-"
        lines.append(
            f"| `{name}` | `{item['image']}` | `{item['last_validated_version']}` | "
            f"`{item['resolved_version']}` | {status} | {archs} | {flags_str} |"
        )

    highlights_section: List[str] = []
    for name, item in report["containers"].items():
        if not item["changelog_highlights"] and not item["errors"]:
            continue
        highlights_section.append(f"### `{name}` ({item['last_validated_version']} -> {item['resolved_version']})")
        if item["security_update"]:
            highlights_section.append(
                f"- **security_update** matched: {', '.join(item['security_matches'])}"
            )
        if item["breaking_change"]:
            highlights_section.append(
                f"- **breaking_change** matched: {', '.join(item['breaking_matches'])}"
            )
        for hl in item["changelog_highlights"]:
            highlights_section.append(f"- {hl}")
        for err in item["errors"]:
            highlights_section.append(f"- **Error:** {err}")
        highlights_section.append("")

    if highlights_section:
        lines.append("")
        lines.append("## Changelog Highlights & Diagnostics")
        lines.append("")
        lines.extend(highlights_section)

    return "\n".join(lines).rstrip() + "\n"


def update_manifest_data(
    manifest: Dict[str, Any],
    report: Dict[str, Any],
    today_utc: Optional[str] = None,
) -> Dict[str, Any]:
    """Return an updated manifest dict with resolved versions and today's UTC date."""
    date_str = today_utc or datetime.now(timezone.utc).strftime("%Y-%m-%d")
    updated = json.loads(json.dumps(manifest))
    for name, spec in updated.get("containers", {}).items():
        res = report["containers"].get(name)
        if not res:
            continue
        if res.get("resolved_version"):
            spec["last_validated_version"] = res["resolved_version"]
        spec["last_validated_at"] = date_str
    return updated


def parse_args(argv: Optional[List[str]] = None) -> argparse.Namespace:
    """Parse CLI arguments."""
    parser = argparse.ArgumentParser(
        description="Check upstream containers for architecture coverage, versions, and changelogs."
    )
    parser.add_argument(
        "--manifest",
        default="deploy/upstream-containers.json",
        help="Path to upstream containers JSON manifest (default: deploy/upstream-containers.json)",
    )
    parser.add_argument(
        "--mode",
        choices=["preflight", "report", "update-manifest"],
        default="preflight",
        help="Execution mode (default: preflight)",
    )
    parser.add_argument("--json-out", help="Optional path to write JSON report")
    parser.add_argument("--markdown-out", help="Optional path to write Markdown report")
    parser.add_argument(
        "--fail-on-missing-arch",
        action=argparse.BooleanOptionalAction,
        default=None,
        help="Fail with non-zero exit code if any required architecture is missing (default: True in preflight)",
    )
    return parser.parse_args(argv)


def main(argv: Optional[List[str]] = None, fetcher: Fetcher = default_http_fetch_json) -> int:
    """CLI entrypoint."""
    args = parse_args(argv)
    fail_on_missing_arch = (
        args.fail_on_missing_arch
        if args.fail_on_missing_arch is not None
        else (args.mode == "preflight")
    )

    manifest_path = Path(args.manifest)
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))

    report = evaluate_manifest(manifest, mode=args.mode, fetcher=fetcher)
    markdown = render_markdown(report)

    if args.json_out:
        Path(args.json_out).write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")

    if args.markdown_out:
        Path(args.markdown_out).write_text(markdown, encoding="utf-8")

    if args.mode == "update-manifest":
        updated_manifest = update_manifest_data(manifest, report)
        manifest_path.write_text(
            json.dumps(updated_manifest, indent=2) + "\n", encoding="utf-8"
        )

    print(markdown)

    if fail_on_missing_arch and report["missing_arch_containers"]:
        print(
            f"ERROR: Missing required architectures for: {', '.join(report['missing_arch_containers'])}",
            file=sys.stderr,
        )
        return 1

    if args.mode == "preflight" and report["error_containers"]:
        print(
            f"ERROR: Upstream check failed for: {', '.join(report['error_containers'])}",
            file=sys.stderr,
        )
        return 1

    return 0


if __name__ == "__main__":
    sys.exit(main())
