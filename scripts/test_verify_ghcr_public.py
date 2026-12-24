#!/usr/bin/env python3
"""Unit tests for scripts/verify-ghcr-public.py (zero network calls)."""

from __future__ import annotations

import contextlib
import importlib.util
import io
import json
import tempfile
import unittest
import urllib.error
from pathlib import Path
from typing import Any, Callable, Dict, List
from unittest import mock

REPO_ROOT = Path(__file__).resolve().parent.parent
SCRIPT_PATH = REPO_ROOT / "scripts" / "verify-ghcr-public.py"

SPEC = importlib.util.spec_from_file_location("verify_ghcr_public", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
verifier = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(verifier)


class FakeHTTPResponse:
    """Minimal context-manager HTTP response for mocking urllib.request.urlopen."""

    def __init__(self, status: int, payload: Dict[str, Any]) -> None:
        self.status = status
        self._body = json.dumps(payload).encode("utf-8")

    def read(self) -> bytes:
        return self._body

    def getcode(self) -> int:
        return self.status

    def __enter__(self) -> "FakeHTTPResponse":
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        return False


def make_http_error(url: str, code: int, reason: str = "Error") -> urllib.error.HTTPError:
    return urllib.error.HTTPError(url=url, code=code, msg=reason, hdrs=None, fp=io.BytesIO(b""))


class VerifyGhcrPublicTests(unittest.TestCase):
    def test_default_image_tag_expansion(self) -> None:
        self.assertEqual(
            verifier.default_images_for_tag("latest"),
            [
                "cloud-relay:latest",
                "home-stalwart:latest",
                "home-maddy:latest",
                "home-postfix-dovecot:latest",
                "home-profile-server:latest",
            ],
        )
        self.assertEqual(
            verifier.default_images_for_tag("v1.3.0"),
            [
                "cloud-relay:v1.3.0",
                "home-stalwart:v1.3.0-default",
                "home-maddy:v1.3.0-maddy",
                "home-postfix-dovecot:v1.3.0-conservative",
                "home-profile-server:v1.3.0",
            ],
        )

    def test_public_multi_arch_oci_index_passes_and_ignores_attestations(self) -> None:
        seen_requests: List[Any] = []

        def fake_urlopen(req: Any, timeout: int = 15) -> FakeHTTPResponse:
            seen_requests.append(req)
            if "/token?" in req.full_url:
                return FakeHTTPResponse(200, {"token": "anon-tok-123"})
            return FakeHTTPResponse(
                200,
                {
                    "schemaVersion": 2,
                    "mediaType": "application/vnd.oci.image.index.v1+json",
                    "manifests": [
                        {"platform": {"os": "linux", "architecture": "amd64"}},
                        {"platform": {"os": "linux", "architecture": "arm64"}},
                        {"platform": {"os": "unknown", "architecture": "unknown"}},
                        {"platform": {"os": "", "architecture": ""}},
                        {"platform": {}},
                    ],
                },
            )

        stdout = io.StringIO()
        with (
            mock.patch.object(verifier.urllib.request, "urlopen", side_effect=fake_urlopen),
            contextlib.redirect_stdout(stdout),
        ):
            rc = verifier.main(["--repo", "The-Artificer-of-Ciphers-LLC/darkpipe", "--tag", "v1.3.0"])

        self.assertEqual(rc, 0)
        out = stdout.getvalue()
        self.assertEqual(out.count("[PASS]"), 5)
        self.assertIn("ghcr.io/the-artificer-of-ciphers-llc/darkpipe/home-stalwart:v1.3.0-default", out)

        token_reqs = [r for r in seen_requests if "/token?" in r.full_url]
        manifest_reqs = [r for r in seen_requests if "/manifests/" in r.full_url]
        self.assertEqual(len(token_reqs), 5)
        self.assertEqual(len(manifest_reqs), 5)
        for req in token_reqs:
            self.assertNotIn("Authorization", req.headers)
            self.assertNotIn("authorization", {k.lower() for k in req.headers})
        for req in manifest_reqs:
            self.assertEqual(req.get_header("Authorization"), "Bearer anon-tok-123")

    def test_token_401_fails_private_with_exact_remediation_url(self) -> None:
        calls = 0

        def fake_urlopen(req: Any, timeout: int = 15) -> FakeHTTPResponse:
            nonlocal calls
            calls += 1
            raise make_http_error(req.full_url, 401, "Unauthorized")

        stdout = io.StringIO()
        with (
            mock.patch.object(verifier.urllib.request, "urlopen", side_effect=fake_urlopen),
            contextlib.redirect_stdout(stdout),
        ):
            rc = verifier.main(
                [
                    "--repo",
                    "The-Artificer-of-Ciphers-LLC/darkpipe",
                    "--image",
                    "cloud-relay:latest",
                ]
            )

        self.assertEqual(rc, 1)
        self.assertEqual(calls, 1)  # Never retry 401
        out = stdout.getvalue()
        self.assertIn("[FAIL]", out)
        self.assertIn("(private)", out)
        self.assertIn(
            "https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/pkgs/container/darkpipe%2Fcloud-relay/settings",
            out,
        )
        self.assertIn("Package settings -> Danger Zone -> Change visibility -> Public", out)

    def test_manifest_401_and_403_fail_private(self) -> None:
        for status_code in (401, 403):
            with self.subTest(status_code=status_code):
                calls = 0

                def fake_urlopen(req: Any, timeout: int = 15, code: int = status_code) -> FakeHTTPResponse:
                    nonlocal calls
                    calls += 1
                    if "/token?" in req.full_url:
                        return FakeHTTPResponse(200, {"token": "tok"})
                    raise make_http_error(req.full_url, code, "Denied")

                stdout = io.StringIO()
                with (
                    mock.patch.object(verifier.urllib.request, "urlopen", side_effect=fake_urlopen),
                    contextlib.redirect_stdout(stdout),
                ):
                    rc = verifier.main(["--image", "home-maddy:v1.3.0-maddy"])

                self.assertEqual(rc, 1)
                self.assertEqual(calls, 2)  # 1 token + 1 manifest (no retries)
                out = stdout.getvalue()
                self.assertIn("(private)", out)
                self.assertIn("pkgs/container/darkpipe%2Fhome-maddy/settings", out)

    def test_manifest_404_fails_missing_tag(self) -> None:
        calls = 0

        def fake_urlopen(req: Any, timeout: int = 15) -> FakeHTTPResponse:
            nonlocal calls
            calls += 1
            if "/token?" in req.full_url:
                return FakeHTTPResponse(200, {"token": "tok"})
            raise make_http_error(req.full_url, 404, "Not Found")

        stdout = io.StringIO()
        with (
            mock.patch.object(verifier.urllib.request, "urlopen", side_effect=fake_urlopen),
            contextlib.redirect_stdout(stdout),
        ):
            rc = verifier.main(["--image", "home-profile-server:v9.9.9"])

        self.assertEqual(rc, 1)
        self.assertEqual(calls, 2)  # Never retry 404
        out = stdout.getvalue()
        self.assertIn("(missing_tag)", out)

    def test_missing_arm64_and_single_arch_manifest_fail_missing_platforms(self) -> None:
        payloads = [
            {"manifests": [{"platform": {"os": "linux", "architecture": "amd64"}}]},
            {"schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json"},
        ]
        for payload in payloads:
            with self.subTest(payload=payload):
                def fake_urlopen(req: Any, timeout: int = 15, body: Dict[str, Any] = payload) -> FakeHTTPResponse:
                    if "/token?" in req.full_url:
                        return FakeHTTPResponse(200, {"token": "tok"})
                    return FakeHTTPResponse(200, body)

                stdout = io.StringIO()
                with (
                    mock.patch.object(verifier.urllib.request, "urlopen", side_effect=fake_urlopen),
                    contextlib.redirect_stdout(stdout),
                ):
                    rc = verifier.main(["--image", "cloud-relay:latest"])

                self.assertEqual(rc, 1)
                self.assertIn("(missing_platforms)", stdout.getvalue())

    def test_transient_503_retries_and_succeeds(self) -> None:
        attempts = 0
        sleeps: List[int] = []

        def fake_urlopen(req: Any, timeout: int = 15) -> FakeHTTPResponse:
            nonlocal attempts
            attempts += 1
            if "/token?" in req.full_url:
                if attempts == 1:
                    raise make_http_error(req.full_url, 503, "Service Unavailable")
                return FakeHTTPResponse(200, {"token": "tok"})
            if attempts == 3:
                raise make_http_error(req.full_url, 503, "Service Unavailable")
            return FakeHTTPResponse(
                200,
                {
                    "manifests": [
                        {"platform": {"os": "linux", "architecture": "amd64"}},
                        {"platform": {"os": "linux", "architecture": "arm64"}},
                    ]
                },
            )

        with tempfile.TemporaryDirectory() as tmpdir:
            json_out = Path(tmpdir) / "report.json"
            stdout = io.StringIO()
            with (
                mock.patch.object(verifier.urllib.request, "urlopen", side_effect=fake_urlopen),
                mock.patch.object(verifier.time, "sleep", side_effect=lambda s: sleeps.append(s)),
                contextlib.redirect_stdout(stdout),
            ):
                rc = verifier.main(
                    [
                        "--image",
                        "cloud-relay:latest",
                        "--retries",
                        "3",
                        "--json-out",
                        str(json_out),
                    ]
                )

            self.assertEqual(rc, 0)
            self.assertEqual(sleeps, [1, 1])
            report = json.loads(json_out.read_text(encoding="utf-8"))
            self.assertTrue(report["all_ok"])
            self.assertEqual(report["results"][0]["status"], "ok")


if __name__ == "__main__":
    unittest.main()
