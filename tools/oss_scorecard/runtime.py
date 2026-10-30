# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Adapter for an explicitly supplied scoring installation."""

import hashlib
import os
import re
import subprocess
import sys
from contextlib import ExitStack, contextmanager
from datetime import datetime, timezone
from pathlib import Path
from unittest.mock import patch
from urllib.parse import urlsplit


def check_request(method, url, inference_url):
    """Permit evidence reads and inference only; reject all publication writes."""
    parsed = urlsplit(str(url))
    host = (parsed.hostname or "").lower()
    if parsed.scheme not in {"https", "http"} or parsed.username or parsed.password:
        raise PermissionError("Unsupported evidence URL")
    if host == "slack.com" or host.endswith(".slack.com"):
        raise PermissionError("Slack access is disabled")
    if method.upper() in {"GET", "HEAD", "OPTIONS"}:
        return
    allowed = urlsplit(inference_url.rstrip("/") + "/chat/completions")
    if method.upper() == "POST" and parsed.scheme == "https" and parsed == allowed:
        return
    raise PermissionError("Remote writes are disabled; only configured inference is allowed")


def clean_environment(environment):
    result = {
        key: value
        for key, value in environment.items()
        if not key.startswith("SLACK_") and (not key.startswith("REPORTS_") or key == "REPORTS_REPO_ID")
    }
    result.update(PYTHON_DOTENV_DISABLED="1", PYTHONDONTWRITEBYTECODE="1", MPLBACKEND="Agg")
    return result


def verify_source(root, revision):
    """Require an exact clean checkout; hash its tracked scoring configuration."""
    root = Path(root).resolve()
    if not re.fullmatch(r"[0-9a-f]{40}", revision):
        raise ValueError("Supply the full scorer commit SHA")

    def git(*args):
        return subprocess.run(
            ["git", "-C", str(root), *args], check=True, capture_output=True, text=True
        ).stdout.strip()

    if Path(git("rev-parse", "--show-toplevel")).resolve() != root or git("rev-parse", "HEAD") != revision:
        raise ValueError("Scorer checkout does not match requested revision")
    if git("status", "--porcelain", "--untracked-files=all", "--", "skill", "config"):
        raise ValueError("Scorer source or configuration has local modifications")
    ignored = git("ls-files", "--others", "--ignored", "--exclude-standard", "--", "skill", "config").splitlines()
    if any(p.endswith((".py", ".yml", ".yaml")) for p in ignored):
        raise ValueError("Ignored source/configuration could override the pinned checkout")
    names = git("ls-files", "config").splitlines()
    if not names:
        raise ValueError("Scorer configuration is absent")
    digest = hashlib.sha256()
    for name in sorted(names):
        path = root / name
        if path.is_symlink():
            raise ValueError("Scorer configuration must not contain symlinks")
        digest.update(name.encode() + b"\0" + path.read_bytes() + b"\0")
    return digest.hexdigest()


@contextmanager
def runtime_guard(inference_url):
    """Guard the actual HTTP send boundary, including redirected requests."""
    import dotenv
    import httpx
    import requests

    def wrap(original):
        def send(client, request, *args, **kwargs):
            check_request(request.method, request.url, inference_url)
            return original(client, request, *args, **kwargs)

        return send

    # HTTPX follows redirects below public send(); guard every individual send.
    # Attribute lookup intentionally fails closed for incompatible dependencies.
    original_async = httpx.AsyncClient._send_single_request

    async def async_send(client, request, *args, **kwargs):
        check_request(request.method, request.url, inference_url)
        return await original_async(client, request, *args, **kwargs)

    with ExitStack() as stack:
        stack.enter_context(patch.dict(os.environ, clean_environment(os.environ), clear=True))
        stack.enter_context(patch.object(dotenv, "load_dotenv", return_value=False))
        stack.enter_context(patch.object(requests.Session, "send", wrap(requests.Session.send)))
        stack.enter_context(patch.object(httpx.Client, "_send_single_request", wrap(httpx.Client._send_single_request)))
        stack.enter_context(patch.object(httpx.AsyncClient, "_send_single_request", async_send))
        yield


@contextmanager
def settings_evidence():
    """Require a readable boolean setting before the scorer applies its policy."""
    from skill.providers.github import GitHubProvider

    def private_reporting(provider, org, repo):
        data = provider._get(f"/repos/{org}/{repo}/private-vulnerability-reporting")
        if not isinstance(data, dict) or type(data.get("enabled")) is not bool:
            raise ValueError("Private vulnerability reporting setting is unavailable or malformed")
        return data["enabled"]

    # The pinned provider otherwise turns an unavailable setting into False,
    # which the native policy inverts into PASS. Native signal execution catches
    # this error and retains an unknown result instead. No policy is changed.
    with patch.object(GitHubProvider, "private_vulnerability_reporting_enabled", private_reporting):
        yield


@contextmanager
def readiness_evidence():
    """Retain inference text before the pinned scorer coerces parsing errors to FAIL."""
    from skill import readiness

    original = readiness._run_llm_readiness_check
    original_fetch = readiness._fetch_readiness_files
    fetched_files = None
    lookups = {}

    def fetch(org, repo, provider):
        nonlocal fetched_files
        lookups.clear()

        def track(method, directory):
            def read(org, repo, path, *args, **kwargs):
                try:
                    value = method(org, repo, path, *args, **kwargs)
                    valid = isinstance(value, list) if directory else value is None or isinstance(value, str)
                    if not valid:
                        raise ValueError("Unexpected file lookup result")
                    lookups[path] = "present" if value else "absent_or_empty"
                    return value
                except Exception:
                    lookups[path] = "unavailable"
                    raise

            return read

        with (
            patch.object(provider, "get_file_content", track(provider.get_file_content, False)),
            patch.object(provider, "list_directory", track(provider.list_directory, True)),
        ):
            fetched_files = original_fetch(org, repo, provider)
        return fetched_files

    def checked(org, repo, provider, check, scorer, files):
        responses = []
        called = False
        original_call = scorer._call_llm

        def capture(*args, **kwargs):
            nonlocal called
            called = True
            response = original_call(*args, **kwargs)
            responses.append(response)
            return response

        with patch.object(scorer, "_call_llm", capture):
            result = original(org, repo, provider, check, scorer, files)
        evidence = {"kind": "inference", "responses": responses}
        paths = check.get("paths", [])
        absent = (
            (not files.get(".github/workflows")) if ".github/workflows" in paths else not any(p in files for p in paths)
        )
        relevant = [".github/workflows"] if ".github/workflows" in paths else paths
        verified_absent = files is fetched_files and all(lookups.get(path) == "absent_or_empty" for path in relevant)
        if not called and paths and absent and verified_absent and result.get("passed") is False:
            evidence = {"kind": "required_files_absent", "paths": paths, "lookups": {p: lookups[p] for p in relevant}}
        result["inference_evidence"] = evidence
        return result

    with (
        patch.object(readiness, "_run_llm_readiness_check", checked),
        patch.object(readiness, "_fetch_readiness_files", fetch),
    ):
        yield


class PinnedScorer:
    """Invoke scoring/readiness directly, without publication entry points."""

    def __init__(self, root, revision, output_dir):
        import yaml
        from tools.oss_scorecard.run import build_contract

        self.root = root.resolve()
        self.revision = revision
        self.digest = verify_source(self.root, revision)
        existing = sys.modules.get("skill")
        if existing and self.root not in Path(existing.__file__).resolve().parents:
            raise ValueError("Another scorer installation is already imported")
        sys.dont_write_bytecode = True
        sys.path.insert(0, str(self.root))
        # dotenv is disabled before importing any scorer modules.
        with runtime_guard("https://unused.invalid/v1"):
            from skill import config_loader
            from skill.scoring.llm import _NVIDIA_BASE_URL

            self.config = config_loader.load()
        self.inference_url = os.environ.get("NVIDIA_BASE_URL", _NVIDIA_BASE_URL)
        if urlsplit(self.inference_url).scheme != "https":
            raise ValueError("Inference endpoint must use HTTPS")
        checks = yaml.safe_load((self.root / "config/readiness.yml").read_text())["checks"]
        self.contract = build_contract(self.config, checks, revision, self.digest)
        age = int(os.environ.get("OPENSSF_STORE_MAX_AGE_DAYS", "5"))
        if age <= 0:
            raise ValueError("OpenSSF maximum age must be positive")
        self.contract["openssf_max_age_days"] = age
        self.output_dir = output_dir

    def assess(self, repo, mode):
        if mode == "full" and not os.environ.get("NVIDIA_API_KEY"):
            raise ValueError("Full assessment requires NVIDIA_API_KEY in the invoking environment")
        if verify_source(self.root, self.revision) != self.digest:
            raise ValueError("Scorer configuration changed after contract generation")
        org, name = repo.split("/")
        with runtime_guard(self.inference_url), settings_evidence():
            from skill import openssf_store
            from skill.readiness import run_readiness_checks
            from skill.scoring.scorer import Scorer

            reader = None
            if openssf_store.enabled() and os.environ.get("GITLAB_PERSONAL_ACCESS_TOKEN"):
                from skill.publisher import Publisher

                store = Publisher(self.config["publisher"], reports_repo_id=os.environ.get("REPORTS_REPO_ID"))
                reader = store.read_text
            openssf_store.configure(reader)
            scorer = Scorer(self.config, provider_key="github", api_only=mode != "full")
            if mode == "readiness":
                result = {
                    "org": org,
                    "repo": name,
                    "commit_sha": scorer.provider.get_head_sha(org, name),
                    "api_only": False,
                    "scores": {},
                    "signals": {},
                    "bonus": {},
                    "waivers": [],
                    **{
                        key + "_signal_ids": []
                        for key in (
                            "unknown",
                            "not_scanned",
                            "missing_openssf",
                            "inconclusive",
                            "hidden",
                            "not_applicable",
                            "waived",
                        )
                    },
                }
            else:
                result = scorer.score_repo(org, name)
            with readiness_evidence():
                readiness = run_readiness_checks(org, name, scorer.provider)
            evidence = {}
            if mode != "readiness":
                source = scorer.provider.openssf_scorecard_source(org, name)
                data = scorer.provider.openssf_scorecard(org, name) or {}
                stored = openssf_store.lookup(org, name) if source == "store" else None
                detail = scorer.provider.openssf_scorecard_detail(org, name)
                scan_date = (stored or {}).get("scanned_at") or data.get("date") or detail.get("date", "")
                if re.fullmatch(r"\d{4}-\d{2}-\d{2}", scan_date):
                    scan_date += "T00:00:00+00:00"
                scanned_repo = data.get("repo", {})
                evidence = {
                    "source": source,
                    "repository": (stored or {}).get("repo")
                    or str(scanned_repo.get("name", "")).removeprefix("github.com/"),
                    "payload_repository": str(scanned_repo.get("name", "")).removeprefix("github.com/"),
                    "scanned_at": scan_date,
                    "commit": scanned_repo.get("commit", ""),
                    "version": detail.get("version", ""),
                }
            if verify_source(self.root, self.revision) != self.digest:
                raise ValueError("Scorer source/configuration changed during assessment")
            return {
                "assessment": result,
                "readiness": readiness,
                "openssf": evidence,
                "metadata": {
                    "repository": repo,
                    "commit": result["commit_sha"],
                    "scorer_revision": self.revision,
                    "config_digest": self.digest,
                    "assessed_at": datetime.now(timezone.utc).isoformat(),
                    "mode": mode,
                    "model": scorer.llm.model if scorer.llm else None,
                },
            }

    def render(self, raw):
        with runtime_guard(self.inference_url):
            from skill.formatters.markdown import MarkdownFormatter
            from skill.readiness import render_readiness_report
            from skill.reporting.report import build_report_data

            result = raw["assessment"]
            report = ""
            if raw["metadata"]["mode"] != "readiness":
                report = MarkdownFormatter().format(build_report_data(result, self.config, []))
            return report + "\n\n" + render_readiness_report(result["org"], result["repo"], raw["readiness"])
