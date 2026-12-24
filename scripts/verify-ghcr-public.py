#!/usr/bin/env python3
"""Verify that DarkPipe GHCR container images are publicly pullable without authentication."""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any, Dict, List, Optional, Sequence, Tuple

DEFAULT_REPO = "The-Artificer-of-Ciphers-LLC/darkpipe"
DEFAULT_PLATFORMS = ("linux/amd64", "linux/arm64")
MANIFEST_ACCEPT = (
    "application/vnd.oci.image.index.v1+json, "
    "application/vnd.docker.distribution.manifest.list.v2+json, "
    "application/vnd.oci.image.manifest.v1+json, "
    "application/vnd.docker.distribution.manifest.v2+json"
)


def default_images_for_tag(tag: str) -> List[str]:
    """Return the 5 default <pkg>:<tag> targets for the given release or latest tag."""
    if tag == "latest":
        return [
            "cloud-relay:latest",
            "home-stalwart:latest",
            "home-maddy:latest",
            "home-postfix-dovecot:latest",
            "home-profile-server:latest",
        ]
    return [
        f"cloud-relay:{tag}",
        f"home-stalwart:{tag}-default",
        f"home-maddy:{tag}-maddy",
        f"home-postfix-dovecot:{tag}-conservative",
        f"home-profile-server:{tag}",
    ]


def parse_repo(repo: str) -> Tuple[str, str, str]:
    """Validate owner/repo and return (owner, repo_name, repo_lower)."""
    cleaned = repo.strip().strip("/")
    parts = cleaned.split("/")
    if len(parts) != 2 or not parts[0] or not parts[1]:
        raise ValueError(f"Invalid --repo '{repo}': expected <owner/repo>")
    return parts[0], parts[1], cleaned.lower()


def parse_image_spec(spec: str) -> Tuple[str, str]:
    """Split '<pkg>:<tag>' into (pkg, tag)."""
    if ":" not in spec:
        raise ValueError(f"Invalid --image '{spec}': expected <pkg:tag>")
    pkg, img_tag = spec.rsplit(":", 1)
    if not pkg or not img_tag:
        raise ValueError(f"Invalid --image '{spec}': expected non-empty <pkg:tag>")
    return pkg, img_tag


def parse_platforms(platforms_csv: str) -> List[str]:
    """Parse comma-separated platform list."""
    platforms = [p.strip() for p in platforms_csv.split(",") if p.strip()]
    if not platforms:
        raise ValueError("At least one platform must be specified")
    return platforms


def remediation_url(owner: str, repo_name: str, pkg: str) -> str:
    """Build the GitHub Package Settings URL for making a GHCR package public."""
    return f"https://github.com/{owner}/{repo_name}/pkgs/container/{repo_name}%2F{pkg}/settings"


def http_get_json_with_retries(
    url: str,
    headers: Dict[str, str],
    timeout: int,
    retries: int,
    sleep_fn: Any = None,
) -> Tuple[int, Optional[Dict[str, Any]], Optional[str]]:
    """Perform an unauthenticated-by-default GET and parse JSON, retrying only transient errors."""
    if sleep_fn is None:
        sleep_fn = time.sleep
    attempts = max(1, retries)
    last_error: Optional[str] = None

    for attempt in range(attempts):
        req = urllib.request.Request(url, headers=headers, method="GET")
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                status = getattr(resp, "status", None) or resp.getcode()
                raw = resp.read().decode("utf-8")
                data = json.loads(raw) if raw else {}
                return int(status), data, None
        except urllib.error.HTTPError as exc:
            code = int(exc.code)
            reason = exc.reason
            exc.close()
            if 500 <= code < 600 and attempt < attempts - 1:
                last_error = f"HTTP {code}: {reason}"
                sleep_fn(2**attempt)
                continue
            return code, None, f"HTTP {code}: {reason}"
        except (urllib.error.URLError, TimeoutError) as exc:
            last_error = str(getattr(exc, "reason", exc))
            if attempt < attempts - 1:
                sleep_fn(2**attempt)
                continue
            return 0, None, last_error
        except json.JSONDecodeError as exc:
            return 200, None, f"Invalid JSON response: {exc}"

    return 0, None, last_error or "Unknown network error"


def extract_platforms(manifest_payload: Dict[str, Any]) -> List[str]:
    """Extract os/architecture pairs from an OCI index / Docker manifest list, skipping attestations."""
    manifests = manifest_payload.get("manifests")
    if not isinstance(manifests, list):
        return []

    found: List[str] = []
    seen = set()
    for entry in manifests:
        if not isinstance(entry, dict):
            continue
        plat = entry.get("platform")
        if not isinstance(plat, dict):
            continue
        os_name = plat.get("os")
        arch = plat.get("architecture")
        if not os_name or os_name == "unknown" or not arch or arch == "unknown":
            continue
        key = f"{os_name}/{arch}"
        if key not in seen:
            seen.add(key)
            found.append(key)
    return found


def check_image(
    owner: str,
    repo_name: str,
    repo_lower: str,
    pkg: str,
    img_tag: str,
    required_platforms: Sequence[str],
    timeout: int,
    retries: int,
    sleep_fn: Any = None,
) -> Dict[str, Any]:
    """Verify anonymous token issuance, manifest existence, and multi-arch coverage for one image."""
    image_ref = f"ghcr.io/{repo_lower}/{pkg}:{img_tag}"
    settings_url = remediation_url(owner, repo_name, pkg)

    token_url = f"https://ghcr.io/token?service=ghcr.io&scope=repository:{repo_lower}/{pkg}:pull"
    token_headers = {
        "User-Agent": "darkpipe-verify-ghcr-public/1.0",
        "Accept": "application/json",
    }
    status, token_data, err = http_get_json_with_retries(
        token_url,
        headers=token_headers,
        timeout=timeout,
        retries=retries,
        sleep_fn=sleep_fn,
    )

    if status in (401, 403):
        return {
            "image": image_ref,
            "package": pkg,
            "tag": img_tag,
            "status": "private",
            "detail": f"Anonymous token request denied ({err or f'HTTP {status}'})",
            "remediation_url": settings_url,
            "found_platforms": [],
            "missing_platforms": list(required_platforms),
        }

    if status != 200 or not isinstance(token_data, dict):
        return {
            "image": image_ref,
            "package": pkg,
            "tag": img_tag,
            "status": "error",
            "detail": f"Token request failed: {err or f'HTTP {status}'}",
            "remediation_url": settings_url,
            "found_platforms": [],
            "missing_platforms": list(required_platforms),
        }

    token = token_data.get("token")
    if not isinstance(token, str) or not token.strip():
        return {
            "image": image_ref,
            "package": pkg,
            "tag": img_tag,
            "status": "private",
            "detail": "Anonymous token response missing 'token' field",
            "remediation_url": settings_url,
            "found_platforms": [],
            "missing_platforms": list(required_platforms),
        }

    manifest_url = f"https://ghcr.io/v2/{repo_lower}/{pkg}/manifests/{img_tag}"
    manifest_headers = {
        "User-Agent": "darkpipe-verify-ghcr-public/1.0",
        "Accept": MANIFEST_ACCEPT,
        "Authorization": f"Bearer {token}",
    }
    m_status, manifest_data, m_err = http_get_json_with_retries(
        manifest_url,
        headers=manifest_headers,
        timeout=timeout,
        retries=retries,
        sleep_fn=sleep_fn,
    )

    if m_status in (401, 403):
        return {
            "image": image_ref,
            "package": pkg,
            "tag": img_tag,
            "status": "private",
            "detail": f"Anonymous manifest pull denied ({m_err or f'HTTP {m_status}'})",
            "remediation_url": settings_url,
            "found_platforms": [],
            "missing_platforms": list(required_platforms),
        }

    if m_status == 404:
        return {
            "image": image_ref,
            "package": pkg,
            "tag": img_tag,
            "status": "missing_tag",
            "detail": f"Manifest not found for tag '{img_tag}' (HTTP 404)",
            "remediation_url": None,
            "found_platforms": [],
            "missing_platforms": list(required_platforms),
        }

    if m_status != 200 or not isinstance(manifest_data, dict):
        return {
            "image": image_ref,
            "package": pkg,
            "tag": img_tag,
            "status": "error",
            "detail": f"Manifest request failed: {m_err or f'HTTP {m_status}'}",
            "remediation_url": None,
            "found_platforms": [],
            "missing_platforms": list(required_platforms),
        }

    found_platforms = extract_platforms(manifest_data)
    missing_platforms = [p for p in required_platforms if p not in found_platforms]
    if missing_platforms:
        return {
            "image": image_ref,
            "package": pkg,
            "tag": img_tag,
            "status": "missing_platforms",
            "detail": f"Missing required platforms: {', '.join(missing_platforms)} (found: {', '.join(found_platforms) or 'none'})",
            "remediation_url": None,
            "found_platforms": found_platforms,
            "missing_platforms": missing_platforms,
        }

    return {
        "image": image_ref,
        "package": pkg,
        "tag": img_tag,
        "status": "ok",
        "detail": f"Public multi-arch manifest verified ({', '.join(found_platforms)})",
        "remediation_url": None,
        "found_platforms": found_platforms,
        "missing_platforms": [],
    }


def build_arg_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Verify GHCR container images are publicly pullable without authentication."
    )
    parser.add_argument(
        "--repo",
        default=os.environ.get("GITHUB_REPOSITORY") or DEFAULT_REPO,
        help=f"GitHub owner/repo (default: GITHUB_REPOSITORY or {DEFAULT_REPO})",
    )
    parser.add_argument(
        "--tag",
        default="latest",
        help="Release tag to check (default: latest)",
    )
    parser.add_argument(
        "--image",
        action="append",
        dest="images",
        help="Explicit <pkg>:<tag> to check (repeatable; overrides default 5-image list)",
    )
    parser.add_argument(
        "--platforms",
        default=",".join(DEFAULT_PLATFORMS),
        help="Comma-separated required platforms (default: linux/amd64,linux/arm64)",
    )
    parser.add_argument(
        "--retries",
        type=int,
        default=3,
        help="Max attempts for transient HTTP 5xx / network errors (default: 3)",
    )
    parser.add_argument(
        "--timeout",
        type=int,
        default=15,
        help="HTTP request timeout in seconds (default: 15)",
    )
    parser.add_argument(
        "--json-out",
        help="Optional path to write JSON verification report",
    )
    return parser


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = build_arg_parser()
    args = parser.parse_args(argv)

    try:
        owner, repo_name, repo_lower = parse_repo(args.repo)
        required_platforms = parse_platforms(args.platforms)
        image_specs = args.images if args.images else default_images_for_tag(args.tag)
        parsed_images = [parse_image_spec(spec) for spec in image_specs]
    except ValueError as exc:
        print(f"[FAIL] {exc}", file=sys.stderr)
        return 1

    results: List[Dict[str, Any]] = []
    for pkg, img_tag in parsed_images:
        res = check_image(
            owner=owner,
            repo_name=repo_name,
            repo_lower=repo_lower,
            pkg=pkg,
            img_tag=img_tag,
            required_platforms=required_platforms,
            timeout=args.timeout,
            retries=args.retries,
        )
        results.append(res)
        if res["status"] == "ok":
            print(f"[PASS] {res['image']} - {res['detail']}")
        else:
            print(f"[FAIL] {res['image']} ({res['status']}) - {res['detail']}")

    private_results = [r for r in results if r["status"] == "private"]
    if private_results:
        print("\nRemediation: make private GHCR package(s) public in GitHub:")
        print("  Package settings -> Danger Zone -> Change visibility -> Public")
        seen_urls = set()
        for r in private_results:
            url = r.get("remediation_url")
            if url and url not in seen_urls:
                seen_urls.add(url)
                print(f"  - {r['package']}: {url}")

    all_ok = all(r["status"] == "ok" for r in results)

    if args.json_out:
        out_path = Path(args.json_out)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        report = {
            "repo": f"{owner}/{repo_name}",
            "tag": args.tag,
            "platforms": required_platforms,
            "all_ok": all_ok,
            "results": results,
        }
        out_path.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")

    return 0 if all_ok else 1


if __name__ == "__main__":
    sys.exit(main())
