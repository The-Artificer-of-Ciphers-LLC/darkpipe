#!/usr/bin/env python3
"""Unit tests for scripts/check-upstream-containers.py (zero network calls)."""

from __future__ import annotations

import importlib.util
import json
import re
import tempfile
import unittest
from pathlib import Path
from typing import Any, Dict, Optional

REPO_ROOT = Path(__file__).resolve().parent.parent
MANIFEST_PATH = REPO_ROOT / "deploy" / "upstream-containers.json"
SCRIPT_PATH = REPO_ROOT / "scripts" / "check-upstream-containers.py"

SPEC = importlib.util.spec_from_file_location("check_upstream_containers", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
checker = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(checker)

EXPECTED_CONTAINERS = {
    "alpine",
    "golang",
    "stalwart",
    "stalwart-cli",
    "maddy",
    "roundcube",
    "snappymail",
    "radicale",
    "rspamd",
    "redis",
    "caddy",
    "certbot",
}


def make_mock_fetcher(
    *,
    missing_arm64_for: Optional[set[str]] = None,
    version_overrides: Optional[Dict[str, str]] = None,
    release_bodies: Optional[Dict[str, str]] = None,
) -> Any:
    """Build a deterministic mock HTTP fetcher with zero network access."""
    missing_arm64_for = missing_arm64_for or set()
    version_overrides = version_overrides or {}
    release_bodies = release_bodies or {}

    manifest = json.loads(MANIFEST_PATH.read_text(encoding="utf-8"))
    containers = manifest["containers"]

    # Map Docker Hub repo -> (name, spec)
    by_dh_repo = {spec["docker_hub_repo"]: (name, spec) for name, spec in containers.items()}
    # Map GitHub repo -> (name, spec)
    by_gh_repo = {}
    for name, spec in containers.items():
        if spec.get("github_repo"):
            by_gh_repo[spec["github_repo"]] = (name, spec)
        if spec.get("changelog_github_repo"):
            by_gh_repo[spec["changelog_github_repo"]] = (name, spec)

    def fetcher(url: str, headers: Optional[Dict[str, str]] = None) -> Any:
        if url.startswith("https://hub.docker.com/v2/repositories/"):
            rest = url[len("https://hub.docker.com/v2/repositories/") :]
            if "/tags/" in rest:
                repo, _tag = rest.split("/tags/", 1)
                name, _spec = by_dh_repo[repo]
                images = [{"architecture": "amd64", "os": "linux"}]
                if name not in missing_arm64_for:
                    images.append({"architecture": "arm64", "os": "linux"})
                return {
                    "digest": f"sha256:digest-{name}",
                    "last_updated": "2026-12-03T00:00:00Z",
                    "images": images,
                }
            if "/tags?page_size=" in rest:
                repo = rest.split("/tags?page_size=", 1)[0]
                name, spec = by_dh_repo[repo]
                resolved = version_overrides.get(name, spec["last_validated_version"])
                return {
                    "results": [
                        {"name": spec["tag"], "digest": f"sha256:digest-{name}"},
                        {"name": resolved, "digest": f"sha256:digest-{name}"},
                    ]
                }

        if url.startswith("https://api.github.com/repos/"):
            rest = url[len("https://api.github.com/repos/") :]
            repo = rest.split("/releases", 1)[0]
            name, spec = by_gh_repo[repo]
            resolved = version_overrides.get(name, spec["last_validated_version"])
            body = release_bodies.get(repo) or release_bodies.get(name) or "Routine maintenance release."
            return [
                {
                    "tag_name": resolved,
                    "draft": False,
                    "prerelease": False,
                    "published_at": "2026-12-03T00:00:00Z",
                    "body": body,
                }
            ]

        raise AssertionError(f"Unexpected URL in mock fetcher: {url}")

    return fetcher


class TestUpstreamContainers(unittest.TestCase):
    def test_manifest_schema_validity(self) -> None:
        manifest = json.loads(MANIFEST_PATH.read_text(encoding="utf-8"))
        containers = manifest.get("containers", {})
        self.assertEqual(set(containers.keys()), EXPECTED_CONTAINERS)

        pinned_semver_tag = re.compile(r":\d+\.\d+\.\d+")
        required_keys = {
            "image",
            "docker_hub_repo",
            "tag",
            "github_repo",
            "required_architectures",
            "used_in",
            "last_validated_version",
            "last_validated_at",
        }
        for name, spec in containers.items():
            with self.subTest(container=name):
                self.assertTrue(required_keys.issubset(spec.keys()))
                self.assertEqual(spec["required_architectures"], ["amd64", "arm64"])
                self.assertIsInstance(spec["used_in"], list)
                self.assertGreater(len(spec["used_in"]), 0)
                self.assertNotRegex(
                    spec["image"],
                    pinned_semver_tag,
                    f"{name} image should use a floating tag, not a pinned patch version",
                )
                self.assertNotIn(":1.6.13", spec["image"])
                self.assertNotIn(":0.15.4", spec["image"])

    def test_missing_arm64_causes_preflight_failure(self) -> None:
        fetcher = make_mock_fetcher(missing_arm64_for={"maddy"})
        with tempfile.TemporaryDirectory() as tmpdir:
            json_out = Path(tmpdir) / "report.json"
            md_out = Path(tmpdir) / "report.md"
            rc = checker.main(
                [
                    "--manifest",
                    str(MANIFEST_PATH),
                    "--mode",
                    "preflight",
                    "--json-out",
                    str(json_out),
                    "--markdown-out",
                    str(md_out),
                ],
                fetcher=fetcher,
            )
            self.assertEqual(rc, 1)
            report = json.loads(json_out.read_text(encoding="utf-8"))
            self.assertIn("maddy", report["missing_arch_containers"])
            self.assertEqual(report["containers"]["maddy"]["missing_architectures"], ["arm64"])

    def test_security_cve_triggers_security_point_release(self) -> None:
        fetcher = make_mock_fetcher(
            version_overrides={"caddy": "v2.12.0"},
            release_bodies={
                "caddy": "Fixes CVE-2026-12345 HTTP request smuggling vulnerability."
            },
        )
        with tempfile.TemporaryDirectory() as tmpdir:
            json_out = Path(tmpdir) / "report.json"
            md_out = Path(tmpdir) / "report.md"
            rc = checker.main(
                [
                    "--manifest",
                    str(MANIFEST_PATH),
                    "--mode",
                    "report",
                    "--json-out",
                    str(json_out),
                    "--markdown-out",
                    str(md_out),
                ],
                fetcher=fetcher,
            )
            self.assertEqual(rc, 0)
            report = json.loads(json_out.read_text(encoding="utf-8"))
            self.assertTrue(report["updates_available"])
            self.assertTrue(report["security_updates"])
            self.assertEqual(report["recommended_action"], "security-point-release")
            self.assertTrue(report["containers"]["caddy"]["security_update"])

    def test_breaking_change_flagged_in_markdown_and_json(self) -> None:
        fetcher = make_mock_fetcher(
            version_overrides={"stalwart": "v1.3.0"},
            release_bodies={
                "stalwart": "BREAKING: Database schema migration required; cannot be upgraded in place."
            },
        )
        with tempfile.TemporaryDirectory() as tmpdir:
            json_out = Path(tmpdir) / "report.json"
            md_out = Path(tmpdir) / "report.md"
            rc = checker.main(
                [
                    "--manifest",
                    str(MANIFEST_PATH),
                    "--mode",
                    "report",
                    "--json-out",
                    str(json_out),
                    "--markdown-out",
                    str(md_out),
                ],
                fetcher=fetcher,
            )
            self.assertEqual(rc, 0)
            report = json.loads(json_out.read_text(encoding="utf-8"))
            md_text = md_out.read_text(encoding="utf-8")

            self.assertTrue(report["breaking_changes"])
            self.assertTrue(report["containers"]["stalwart"]["breaking_change"])
            self.assertEqual(report["recommended_action"], "point-release")
            self.assertIn("breaking_change", md_text)

    def test_update_manifest_updates_versions_without_altering_floating_images(self) -> None:
        fetcher = make_mock_fetcher(
            version_overrides={"alpine": "3.25.0", "roundcube": "1.7.8"}
        )
        with tempfile.TemporaryDirectory() as tmpdir:
            tmp_manifest = Path(tmpdir) / "upstream-containers.json"
            original = json.loads(MANIFEST_PATH.read_text(encoding="utf-8"))
            tmp_manifest.write_text(json.dumps(original, indent=2) + "\n", encoding="utf-8")

            rc = checker.main(
                [
                    "--manifest",
                    str(tmp_manifest),
                    "--mode",
                    "update-manifest",
                ],
                fetcher=fetcher,
            )
            self.assertEqual(rc, 0)

            updated = json.loads(tmp_manifest.read_text(encoding="utf-8"))
            self.assertEqual(updated["containers"]["alpine"]["last_validated_version"], "3.25.0")
            self.assertEqual(updated["containers"]["alpine"]["image"], "alpine:latest")
            self.assertEqual(updated["containers"]["alpine"]["tag"], "latest")

            self.assertEqual(updated["containers"]["roundcube"]["last_validated_version"], "1.7.8")
            self.assertEqual(
                updated["containers"]["roundcube"]["image"],
                "roundcube/roundcubemail:latest",
            )
            self.assertEqual(updated["containers"]["roundcube"]["tag"], "latest")


if __name__ == "__main__":
    unittest.main()
