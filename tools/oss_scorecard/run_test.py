# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import copy
import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from tools.oss_scorecard.run import assess_repository, build_contract, normalize_result
from tools.oss_scorecard.runtime import check_request, clean_environment
from tools.oss_scorecard import runtime

REPO = "example/project"
REVISION = "a" * 40
DIGEST = "b" * 64


def inputs():
    config = {
        "dimensions": {
            "dimensions": [
                {
                    "id": "security",
                    "api_checks": [{"id": "SEC-1", "level": 1, "file_exists": ["SECURITY.md"]}],
                    "llm_checks": [{"id": "SEC-2", "level": 2, "check": "security_quality"}],
                    "bonus_checks": [{"id": "SEC-B", "level": "bonus", "file_exists": ["extra.txt"]}],
                    "signal_applicability": {"SEC-2": {"signal": "SEC-1", "equals": True}},
                    "preflight_checks": [{"id": "SEC-P", "type": "preflight"}],
                }
            ]
        }
    }
    checks = [{"id": "license", "signal": "GOV-1", "label": "License present", "type": "file"}]
    raw = {
        "assessment": {
            "org": "example",
            "repo": "project",
            "commit_sha": "c" * 40,
            "api_only": False,
            "signals": {"security": {"SEC-1": True, "SEC-2": False}},
            "bonus": {"security": {"SEC-B": True}},
            "scores": {"security": 2},
            "unknown_signal_ids": [],
            "not_scanned_signal_ids": [],
            "missing_openssf_signal_ids": [],
            "inconclusive_signal_ids": [],
            "hidden_signal_ids": [],
            "not_applicable_signal_ids": [],
            "waived_signal_ids": [],
            "waivers": [],
            "complete": True,
        },
        "readiness": [{"signal": "GOV-1", "label": "License present", "passed": True, "detail": "LICENSE found"}],
        "metadata": {
            "repository": REPO,
            "commit": "c" * 40,
            "scorer_revision": REVISION,
            "config_digest": DIGEST,
            "assessed_at": "2026-10-29T20:00:00+00:00",
            "mode": "full",
        },
        "openssf": {
            "source": "store",
            "repository": REPO,
            "payload_repository": REPO,
            "scanned_at": "2026-10-28T20:00:00+00:00",
            "commit": "d" * 40,
            "version": "test",
        },
    }
    return config, checks, raw


class FakeScorer:
    def __init__(self):
        config, readiness, self.raw = inputs()
        self.contract = build_contract(config, readiness, REVISION, DIGEST)
        self.report = "# Assessment\n\nSecurity quality: FAIL.\n"
        self.render_error = False

    def assess(self, repo, mode):
        result = copy.deepcopy(self.raw)
        result["metadata"]["mode"] = mode
        result["assessment"]["api_only"] = mode == "api"
        return result

    def render(self, raw):
        if self.render_error:
            raise RuntimeError("Report failed")
        return self.report


class RunTest(unittest.TestCase):
    def execute(self, backend, directory, mode="full"):
        return assess_repository(REPO, Path(directory), Path("unused"), mode, scorer_revision=REVISION, backend=backend)

    def test_contract_includes_bonus_and_separates_document_checks(self):
        config, checks, _ = inputs()
        result = build_contract(config, checks, REVISION, DIGEST)
        self.assertEqual([s["id"] for s in result["signals"]], ["SEC-1", "SEC-2", "SEC-B"])
        self.assertEqual(result["readiness"], ["license"])
        self.assertEqual(result["document_signals"], ["SEC-P"])

    def test_contract_rejects_duplicate_signal_and_readiness_identities(self):
        for duplicate in ["signal", "readiness"]:
            config, checks, _ = inputs()
            if duplicate == "signal":
                config["dimensions"]["dimensions"][0]["llm_checks"][0]["id"] = "SEC-1"
            else:
                checks.append(copy.deepcopy(checks[0]))
            with self.assertRaises(ValueError):
                build_contract(config, checks, REVISION, DIGEST)

    def test_adapter_keeps_raw_identity_and_unexpected_signals(self):
        config, checks, raw = inputs()
        raw["assessment"]["repo"] = "other"
        raw["assessment"]["signals"]["security"]["TYPO"] = True
        contract = build_contract(config, checks, REVISION, DIGEST)
        result = normalize_result(raw, contract)
        self.assertEqual(result["repository"], "example/other")
        self.assertIn("TYPO", [s["id"] for s in result["signals"]])

    def test_applicability_must_be_bound_to_configured_dependency(self):
        config, checks, raw = inputs()
        contract = build_contract(config, checks, REVISION, DIGEST)
        raw["assessment"]["signals"]["security"]["SEC-2"] = None
        raw["assessment"]["not_applicable_signal_ids"] = ["SEC-2"]
        self.assertNotIn("SEC-2", normalize_result(raw, contract)["not_applicable_evidence"])
        raw["assessment"]["signals"]["security"]["SEC-1"] = False
        self.assertIn("SEC-2", normalize_result(raw, contract)["not_applicable_evidence"])

    def test_valid_full_run_preserves_artifacts_and_quality_failure(self):
        with tempfile.TemporaryDirectory() as directory:
            backend = FakeScorer()
            result = self.execute(backend, directory)
            self.assertEqual(result["exit_code"], 0)
            self.assertEqual(result["status"], "complete")
            for name in ["assessment.json", "report.md", "coverage.json", "manifest.json"]:
                self.assertTrue((Path(directory) / name).read_text().strip())
            raw = json.loads((Path(directory) / "assessment.json").read_text())
            self.assertEqual(raw, backend.raw)
            coverage = json.loads((Path(directory) / "coverage.json").read_text())
            self.assertEqual(coverage["quality_failure_ids"], ["SEC-2"])
            self.assertEqual(result["repository"], REPO)
            self.assertEqual(result["commit"], "c" * 40)

    def test_missing_report_or_render_error_preserves_diagnostics_and_fails(self):
        for case in ["empty", "exception"]:
            with self.subTest(case=case), tempfile.TemporaryDirectory() as directory:
                backend = FakeScorer()
                backend.report = "  "
                backend.render_error = case == "exception"
                result = self.execute(backend, directory)
                self.assertEqual(result["exit_code"], 1)
                self.assertEqual(result["status"], "error")
                self.assertTrue((Path(directory) / "assessment.json").exists())
                self.assertTrue((Path(directory) / "coverage.json").exists())

    def test_report_separates_coverage_gaps_from_quality_and_native_diagnostics(self):
        with tempfile.TemporaryDirectory() as directory:
            backend = FakeScorer()
            backend.report = "# Native report\n\nAll checks passed.\n"
            backend.raw["assessment"]["missing_openssf_signal_ids"] = ["SEC-1"]
            backend.raw["readiness"][0].update(passed=False, detail="LLM check failed: unavailable")
            result = self.execute(backend, directory, mode="api")
            report = (Path(directory) / "report.md").read_text()
            self.assertIn("**Coverage:** limited", report)
            self.assertIn("2 / 3", report)
            self.assertIn("0 / 1", report)
            quality, gaps = report.split("## Quality failures", 1)[1].split("## Coverage gaps", 1)
            self.assertIn("SEC-2", quality)
            self.assertNotIn("readiness:license", quality)
            self.assertIn("readiness:license", gaps)
            self.assertIn("SEC-1", gaps)
            self.assertNotIn("All checks passed", report)
            self.assertIn("scorer-report.md", report)
            self.assertIn("scorer-report.md", result["artifacts"])
            self.assertEqual((Path(directory) / "scorer-report.md").read_text(), backend.report)

    def test_existing_output_is_never_reused_as_current_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            p = Path(directory) / "report.md"
            p.write_text("old report")
            with self.assertRaises(FileExistsError):
                self.execute(FakeScorer(), directory)
            self.assertEqual(p.read_text(), "old report")

    def test_mode_and_gaps_determine_exit_not_upstream_complete(self):
        for mode in ["full", "api", "readiness"]:
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as directory:
                backend = FakeScorer()
                backend.raw["assessment"]["missing_openssf_signal_ids"] = ["SEC-1"]
                result = self.execute(backend, directory, mode)
                self.assertEqual(result["exit_code"], 2)
                self.assertEqual(result["status"], "incomplete" if mode == "full" else "limited")

    def test_openssf_freshness_and_identity_are_not_inferred_from_success(self):
        for case in ["missing", "stale", "future", "wrong_repo", "unknown_source", "missing_revision"]:
            with self.subTest(case=case), tempfile.TemporaryDirectory() as directory:
                backend = FakeScorer()
                backend.contract["openssf_required"] = True
                if case == "missing":
                    backend.raw["openssf"] = {}
                elif case == "stale":
                    backend.raw["openssf"]["scanned_at"] = "2026-10-01T00:00:00+00:00"
                elif case == "future":
                    backend.raw["openssf"]["scanned_at"] = "2026-11-01T00:00:00+00:00"
                elif case == "wrong_repo":
                    backend.raw["openssf"]["repository"] = "other/repo"
                elif case == "unknown_source":
                    backend.raw["openssf"]["source"] = ""
                else:
                    backend.raw["openssf"]["commit"] = ""
                result = self.execute(backend, directory)
                self.assertEqual(result["exit_code"], 2)
                self.assertEqual(result["status"], "incomplete")

    def test_openssf_may_describe_different_commit_if_provenance_is_disclosed(self):
        with tempfile.TemporaryDirectory() as directory:
            backend = FakeScorer()
            backend.contract["openssf_required"] = True
            result = self.execute(backend, directory)
            self.assertEqual(result["exit_code"], 0)
            self.assertEqual(result["openssf"]["commit"], "d" * 40)

    def test_openssf_conflicting_payload_and_invalid_revision_are_gaps(self):
        for field, value in [("payload_repository", "other/project"), ("commit", "a" * 41), ("commit", "a" * 63)]:
            with self.subTest(field=field, value=value), tempfile.TemporaryDirectory() as directory:
                backend = FakeScorer()
                backend.contract["openssf_required"] = True
                backend.raw["openssf"][field] = value
                self.assertEqual(self.execute(backend, directory)["status"], "incomplete")

    def test_readiness_llm_requires_parseable_evidence(self):
        for response in [
            None,
            "DETAIL: Could not determine.",
            "RESULT: PASSING\nDETAIL: Bad token.",
            "RESULT: PASS\nRESULT: FAIL\nDETAIL: Contradiction.",
            "RESULT: PASS\nDETAIL: Wrong boolean.",
        ]:
            with self.subTest(response=response), tempfile.TemporaryDirectory() as directory:
                backend = FakeScorer()
                backend.contract["readiness_definitions"][0]["type"] = "llm"
                check = backend.raw["readiness"][0]
                check.update(passed=False, detail="Could not determine.")
                if response is not None:
                    check["inference_evidence"] = {"kind": "inference", "responses": [response]}
                self.assertEqual(self.execute(backend, directory)["status"], "incomplete")

    def test_readiness_resolved_fail_and_absent_required_files_are_evaluated(self):
        for evidence in [
            {"kind": "inference", "responses": ["RESULT: FAIL\nDETAIL: Requirement missing."]},
            {"kind": "required_files_absent", "paths": ["README.md"], "lookups": {"README.md": "absent_or_empty"}},
        ]:
            with self.subTest(evidence=evidence), tempfile.TemporaryDirectory() as directory:
                backend = FakeScorer()
                definition = backend.contract["readiness_definitions"][0]
                definition.update(type="llm", paths=["README.md"])
                backend.raw["readiness"][0].update(
                    passed=False, detail="Requirement missing.", inference_evidence=evidence
                )
                self.assertEqual(self.execute(backend, directory)["status"], "complete")

    def test_json_redaction_handles_escaped_secrets_without_corrupting_json(self):
        secret = 'synthetic-"quoted"-\\password\nwith-newline'
        with tempfile.TemporaryDirectory() as directory, patch.dict(os.environ, {"AUDIT_PASSWORD": secret}):
            backend = FakeScorer()
            backend.raw["assessment"]["extra"] = {secret: ["prefix " + secret]}
            self.execute(backend, directory)
            saved = json.loads((Path(directory) / "assessment.json").read_text())
            self.assertEqual(saved["assessment"]["extra"], {"[REDACTED]": ["prefix [REDACTED]"]})

    def test_readiness_skips_and_inference_errors_are_coverage_gaps(self):
        for detail in ["LLM check failed: unavailable", "Commit activity data unavailable — skipped"]:
            with self.subTest(detail=detail), tempfile.TemporaryDirectory() as directory:
                backend = FakeScorer()
                backend.raw["readiness"][0]["detail"] = detail
                self.assertEqual(self.execute(backend, directory)["exit_code"], 2)

    def test_artifacts_redact_environment_credentials(self):
        with (
            tempfile.TemporaryDirectory() as directory,
            patch.dict(os.environ, {"NVIDIA_API_KEY": "sensitive-test-credential"}),
        ):
            backend = FakeScorer()
            backend.report += " sensitive-test-credential"
            backend.raw["assessment"]["justifications"] = {"security": "sensitive-test-credential"}
            self.execute(backend, directory)
            for file in Path(directory).iterdir():
                self.assertNotIn("sensitive-test-credential", file.read_text())

    def test_network_policy_blocks_slack_and_provider_writes(self):
        endpoint = "https://inference.example/v1"
        for method, url in [
            ("GET", "https://slack.com/api/test"),
            ("POST", "https://hooks.slack.com/services/test"),
            ("POST", "https://api.github.com/repos/example/project/issues"),
            ("PUT", "https://git.example/api/v4/projects/1"),
            ("POST", "https://inference.example/v1/files"),
            ("POST", "http://inference.example/v1/chat/completions"),
            ("POST", "https://inference.example.attacker/v1/chat/completions"),
        ]:
            with self.subTest(method=method, url=url), self.assertRaises(PermissionError):
                check_request(method, url, endpoint)
        for method, url in [
            ("GET", "https://api.github.com/repos/example/project"),
            ("GET", "https://git.example/api/v4/projects/1"),
            ("POST", "https://inference.example/v1/chat/completions"),
        ]:
            check_request(method, url, endpoint)

    def test_environment_blocks_notification_and_dotenv_but_keeps_read_access(self):
        original = {
            "SLACK_BOT_TOKEN": "secret",
            "REPORTS_REPO_ID": "123",
            "REPORTS_DESTINATION": "remote",
            "NVIDIA_API_KEY": "key",
            "GITLAB_PERSONAL_ACCESS_TOKEN": "read",
            "PYTHON_DOTENV_DISABLED": "0",
        }
        result = clean_environment(original)
        self.assertNotIn("SLACK_BOT_TOKEN", result)
        self.assertNotIn("REPORTS_DESTINATION", result)
        self.assertEqual(result["REPORTS_REPO_ID"], "123")
        self.assertEqual(result["NVIDIA_API_KEY"], "key")
        self.assertEqual(result["PYTHON_DOTENV_DISABLED"], "1")
        self.assertEqual(original["PYTHON_DOTENV_DISABLED"], "0")

    def test_source_verification_rejects_revision_drift_and_local_changes(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "config").mkdir()
            (root / "skill").mkdir()
            (root / "config" / "dimensions.yml").write_text("dimensions: []\n")
            (root / "skill" / "config_loader.py").write_text("# fixture\n")

            def git(*args):
                return subprocess.run(
                    ["git", "-C", directory, *args], check=True, capture_output=True, text=True
                ).stdout.strip()

            git("init", "-q")
            git("add", ".")
            git(
                "-c",
                "user.name=Test",
                "-c",
                "user.email=test@example.org",
                "-c",
                "commit.gpgsign=false",
                "commit",
                "-qm",
                "fixture",
            )
            revision = git("rev-parse", "HEAD")
            digest = runtime.verify_source(root, revision)
            self.assertRegex(digest, r"^[0-9a-f]{64}$")
            with self.assertRaises(ValueError):
                runtime.verify_source(root, "f" * 40)
            (root / "skill" / "config_loader.py").write_text("# changed\n")
            with self.assertRaises(ValueError):
                runtime.verify_source(root, revision)
            (root / "skill" / "config_loader.py").write_text("# fixture\n")
            (root / "skill" / "extra.py").write_text("# untracked source\n")
            with self.assertRaises(ValueError):
                runtime.verify_source(root, revision)


if __name__ == "__main__":
    unittest.main()
