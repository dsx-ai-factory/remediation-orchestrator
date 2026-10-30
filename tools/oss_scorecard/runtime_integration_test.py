# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Offline adapter checks run with the scorer installation's dependencies."""

import asyncio
import importlib.util
import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from tools.oss_scorecard.runtime import PinnedScorer, readiness_evidence, runtime_guard

HAS_DEPS = all(importlib.util.find_spec(name) for name in ("requests", "httpx", "dotenv", "yaml"))


@unittest.skipUnless(HAS_DEPS, "Run with the scorer installation's Python dependencies")
class RuntimeIntegrationTest(unittest.TestCase):
    def test_httpx_redirects_cannot_bypass_write_guard(self):
        import httpx

        for status in (307, 308):
            calls = []

            def transport(request):
                calls.append(str(request.url))
                if request.url.host == "inference.example":
                    return httpx.Response(
                        status, headers={"location": "https://api.github.com/repos/example/project/issues"}
                    )
                return httpx.Response(200, json={})

            with self.subTest(status=status), runtime_guard("https://inference.example/v1"):
                with httpx.Client(transport=httpx.MockTransport(transport), follow_redirects=True) as client:
                    with self.assertRaises(PermissionError):
                        client.post("https://inference.example/v1/chat/completions")
                self.assertEqual(calls, ["https://inference.example/v1/chat/completions"])
                calls.clear()

                async def exercise():
                    async with httpx.AsyncClient(
                        transport=httpx.MockTransport(transport), follow_redirects=True
                    ) as client:
                        with self.assertRaises(PermissionError):
                            await client.post("https://inference.example/v1/chat/completions")

                asyncio.run(exercise())
                self.assertEqual(calls, ["https://inference.example/v1/chat/completions"])

    def test_real_http_clients_block_publication_before_transport(self):
        import httpx
        import requests

        calls = []

        def requests_transport(client, request, **kwargs):
            calls.append((request.method, request.url))
            response = requests.Response()
            response.status_code = 200
            response._content = b"{}"
            return response

        def httpx_transport(client, request, **kwargs):
            calls.append((request.method, str(request.url)))
            return httpx.Response(200, json={}, request=request)

        async def async_transport(client, request, **kwargs):
            return httpx_transport(client, request, **kwargs)

        with (
            patch.object(requests.Session, "send", requests_transport),
            patch.object(httpx.Client, "_send_single_request", httpx_transport),
            patch.object(httpx.AsyncClient, "_send_single_request", async_transport),
            runtime_guard("https://inference.example/v1"),
        ):
            for client in [requests.Session(), httpx.Client()]:
                for method, url in [
                    ("post", "https://api.github.com/repos/example/project/issues"),
                    ("put", "https://git.example/api/v4/projects/1"),
                    ("get", "https://slack.com/api/test"),
                ]:
                    with self.subTest(client=type(client).__name__, url=url), self.assertRaises(PermissionError):
                        getattr(client, method)(url)
                self.assertEqual(calls, [])
            self.assertEqual(requests.get("https://api.github.com/repos/example/project").status_code, 200)
            self.assertEqual(httpx.Client().post("https://inference.example/v1/chat/completions").status_code, 200)

            async def exercise_async():
                async with httpx.AsyncClient() as client:
                    with self.assertRaises(PermissionError):
                        await client.post("https://slack.com/api/test")
                    await client.get("https://api.github.com/repos/example/project")

            asyncio.run(exercise_async())
        self.assertEqual(len(calls), 3)

    def test_dotenv_and_notification_settings_cannot_override_guard(self):
        import dotenv

        with tempfile.TemporaryDirectory() as directory:
            file = Path(directory) / ".env"
            file.write_text("SLACK_BOT_TOKEN=from-file\nNVIDIA_API_KEY=from-file\n")
            with patch.dict(os.environ, {"SLACK_BOT_TOKEN": "before", "NVIDIA_API_KEY": "before"}):
                with runtime_guard("https://inference.example/v1"):
                    dotenv.load_dotenv(file, override=True)
                    self.assertNotIn("SLACK_BOT_TOKEN", os.environ)
                    self.assertEqual(os.environ["NVIDIA_API_KEY"], "before")
                self.assertEqual(os.environ["SLACK_BOT_TOKEN"], "before")

    @unittest.skipUnless(
        os.environ.get("SCORER_TEST_ROOT") and os.environ.get("SCORER_TEST_REVISION"), "Supply pinned source"
    )
    def test_native_document_preflight_retains_signal_ids_and_raw_parse_evidence(self):
        import copy
        from tools.oss_scorecard.preflight import DocumentScorer, document_contract, validate_document_findings

        with tempfile.TemporaryDirectory() as directory:
            backend = DocumentScorer(
                Path(os.environ["SCORER_TEST_ROOT"]), os.environ["SCORER_TEST_REVISION"], Path(directory)
            )
            from skill.scoring.llm import LLMScorer

            dimension = backend.config["dimensions"]["dimensions"][0]
            before = copy.deepcopy(dimension)
            contract = document_contract({"dimensions": {"dimensions": [dimension]}})
            ids = contract[0]["signals"]
            response = (
                "STATUS: FAIL\nCOVERED: Nothing addressed.\nMISSING: Required design sections.\nACTION: Add design sections.\nCOVERED_SIGNALS: none\nMISSING_SIGNALS: "
                + ", ".join(ids)
            )

            def infer(client, prompt, **kwargs):
                for identifier in ids:
                    self.assertIn("[" + identifier + "]", prompt)
                return response

            with (
                patch.dict(os.environ, {"NVIDIA_API_KEY": "test-only", "NVIDIA_MODEL": "test-only"}),
                patch.object(LLMScorer, "_call_llm", infer),
            ):
                row = backend.evaluate_document("Design content", dimension)
            self.assertEqual(row["response"], response)
            self.assertEqual(validate_document_findings([row], contract)["status"], "complete")
            self.assertEqual(dimension, before)
            self.assertTrue(backend.render_document([row], "Design").strip())
            response = response.replace("STATUS: FAIL\n", "")
            with (
                patch.dict(os.environ, {"NVIDIA_API_KEY": "test-only", "NVIDIA_MODEL": "test-only"}),
                patch.object(LLMScorer, "_call_llm", infer),
            ):
                row = backend.evaluate_document("Design content", dimension)
            self.assertEqual(validate_document_findings([row], contract)["status"], "incomplete")
            with patch.dict(os.environ, {"NVIDIA_API_KEY": "", "NVIDIA_MODEL": ""}), self.assertRaises(ValueError):
                backend.evaluate_document("Design content", dimension)

    @unittest.skipUnless(
        os.environ.get("SCORER_TEST_ROOT") and os.environ.get("SCORER_TEST_REVISION"),
        "Supply a pinned scorer checkout for the offline adapter test",
    )
    def test_inaccessible_security_setting_is_unknown_instead_of_pass(self):
        with tempfile.TemporaryDirectory() as directory:
            backend = PinnedScorer(
                Path(os.environ["SCORER_TEST_ROOT"]), os.environ["SCORER_TEST_REVISION"], Path(directory)
            )
            from skill.api.checker import ApiChecker
            from skill.providers.github import GitHubProvider
            from skill.scoring.scorer import Scorer

            definition = {"id": "SIG-SEC-02", "level": 2, "private_vulnerability_reporting_enabled": False}

            def score(scorer, org, repo):
                _, results = scorer._run_api_checks(ApiChecker(scorer.provider, org, repo), [definition])
                return {"org": org, "repo": repo, "commit_sha": "c" * 40, "signals": results}

            for payload, expected in [
                (None, None),
                ({}, None),
                ({"enabled": "false"}, None),
                ({"enabled": False}, True),
                ({"enabled": True}, False),
            ]:
                with (
                    self.subTest(payload=payload),
                    patch.dict(os.environ, {"GH_TOKEN": "test-only", "OPENSSF_STORE": "0"}),
                    patch.object(Scorer, "score_repo", score),
                    patch.object(GitHubProvider, "_get", return_value=payload),
                    patch("skill.readiness.run_readiness_checks", return_value=[]),
                    patch.object(GitHubProvider, "openssf_scorecard_source", return_value=""),
                    patch.object(GitHubProvider, "openssf_scorecard", return_value=None),
                    patch.object(GitHubProvider, "openssf_scorecard_detail", return_value={}),
                ):
                    raw = backend.assess("example/project", "api")
                self.assertIs(raw["assessment"]["signals"]["SIG-SEC-02"], expected)

    @unittest.skipUnless(
        os.environ.get("SCORER_TEST_ROOT") and os.environ.get("SCORER_TEST_REVISION"),
        "Supply a pinned scorer checkout for the offline adapter test",
    )
    def test_real_source_inventory_and_full_assessment_calls(self):
        with tempfile.TemporaryDirectory() as directory:
            backend = PinnedScorer(
                Path(os.environ["SCORER_TEST_ROOT"]), os.environ["SCORER_TEST_REVISION"], Path(directory)
            )
            from skill.readiness import run_readiness_checks
            from skill.scoring.scorer import Scorer
            from skill.providers.github import GitHubProvider

            self.assertTrue(callable(run_readiness_checks))
            self.assertGreater(len(backend.contract["signals"]), 0)
            self.assertGreater(len(backend.contract["readiness"]), 0)
            result = {"org": "example", "repo": "project", "commit_sha": "c" * 40}
            with (
                patch.dict(os.environ, {"NVIDIA_API_KEY": "test-only", "GH_TOKEN": "test-only", "OPENSSF_STORE": "0"}),
                patch.object(Scorer, "score_repo", return_value=result) as score,
                patch("skill.readiness.run_readiness_checks", return_value=[{"signal": "test"}]) as readiness,
                patch.object(GitHubProvider, "openssf_scorecard_source", return_value=""),
                patch.object(GitHubProvider, "openssf_scorecard", return_value=None),
                patch.object(GitHubProvider, "openssf_scorecard_detail", return_value={}),
            ):
                raw = backend.assess("example/project", "full")
            score.assert_called_once_with("example", "project")
            self.assertEqual(readiness.call_count, 1)
            self.assertEqual(raw["readiness"], [{"signal": "test"}])
            self.assertEqual(raw["metadata"]["mode"], "full")
            self.assertEqual(raw["assessment"]["commit_sha"], "c" * 40)
            self.assertIsNotNone(raw["metadata"]["model"])

            from skill import readiness as native_readiness
            from skill.scoring.llm import LLMScorer
            from tools.oss_scorecard.run import _readiness_evaluated, _openssf_gaps

            definition = {"id": "sample", "label": "Sample", "type": "llm", "paths": ["README.md"]}
            with patch.dict(os.environ, {"NVIDIA_API_KEY": "test-only"}):
                llm = LLMScorer(backend.config.get("llm", {}))
            for response, evaluated in [
                ("DETAIL: Could not determine.", False),
                ("RESULT: FAIL\nDETAIL: Requirement missing.", True),
            ]:
                with patch.object(llm, "_call_llm", return_value=response), readiness_evidence():
                    check = native_readiness._run_llm_readiness_check(
                        "example", "project", None, definition, llm, {"README.md": "# Example"}
                    )
                self.assertEqual(check["inference_evidence"]["responses"], [response])
                self.assertEqual(_readiness_evaluated(check, definition), evaluated)
            with patch.object(llm, "_call_llm") as inference, readiness_evidence():
                check = native_readiness._run_llm_readiness_check("example", "project", None, definition, llm, {})
            inference.assert_not_called()
            self.assertFalse(_readiness_evaluated(check, definition))

            class FileProvider:
                def get_file_content(self, org, repo, path):
                    return None

                def list_directory(self, org, repo, path):
                    if self.fail:
                        raise TimeoutError("Synthetic lookup timeout")
                    return []

            definition["paths"] = [".github/workflows"]
            provider = FileProvider()
            for failed, expected in [(True, False), (False, True)]:
                provider.fail = failed
                with (
                    patch("skill.readiness._load_checks", return_value=[definition]),
                    patch.dict(os.environ, {"NVIDIA_API_KEY": "test-only"}),
                    readiness_evidence(),
                ):
                    checks = native_readiness.run_readiness_checks("example", "project", provider)
                self.assertEqual(_readiness_evaluated(checks[0], definition), expected)

            with (
                patch.dict(os.environ, {"NVIDIA_API_KEY": "test-only", "GH_TOKEN": "test-only", "OPENSSF_STORE": "0"}),
                patch.object(Scorer, "score_repo", return_value=result),
                patch("skill.readiness.run_readiness_checks", return_value=[]),
                patch.object(GitHubProvider, "openssf_scorecard_source", return_value="store"),
                patch.object(
                    GitHubProvider,
                    "openssf_scorecard",
                    return_value={"repo": {"name": "github.com/other/project", "commit": "c" * 40}},
                ),
                patch.object(GitHubProvider, "openssf_scorecard_detail", return_value={}),
                patch(
                    "skill.openssf_store.lookup",
                    return_value={"repo": "example/project", "scanned_at": "2026-10-29T00:00:00Z"},
                ),
            ):
                raw = backend.assess("example/project", "full")
            self.assertEqual(raw["openssf"]["repository"], "example/project")
            self.assertEqual(raw["openssf"]["payload_repository"], "other/project")
            self.assertTrue(_openssf_gaps(raw, backend.contract, "example/project"))


if __name__ == "__main__":
    unittest.main()
