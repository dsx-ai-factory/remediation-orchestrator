# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import copy
import hashlib
import json
import tempfile
import unittest
from pathlib import Path

from tools.oss_scorecard.preflight import assess_document, document_contract, validate_document_findings

REVISION = "a" * 40
CONFIG = {
    "dimensions": {
        "dimensions": [
            {
                "id": "design",
                "preflight_checks": [{"id": "DOC-1", "check": "scope"}, {"id": "DOC-2", "check": "ownership"}],
                "llm_checks": [],
            },
            {"id": "agent", "preflight_checks": [], "llm_checks": [{"id": "AGENT-1", "check": "agent context"}]},
            {"id": "branch", "preflight_checks": [], "llm_checks": []},
        ]
    }
}


def row(dimension="design", covered=("DOC-1",), missing=("DOC-2",), status="WARN"):
    response = "\n".join(
        [
            f"STATUS: {status}",
            "COVERED: Scope documented.",
            "MISSING: Ownership missing.",
            "ACTION: Name an owner.",
            "COVERED_SIGNALS: " + (", ".join(covered) or "none"),
            "MISSING_SIGNALS: " + (", ".join(missing) or "none"),
        ]
    )
    return {
        "response": response,
        "finding": {
            "dim_id": dimension,
            "status": status,
            "covered": "Scope documented.",
            "missing": "Ownership missing.",
            "action": "Name an owner.",
            "covered_signals": list(covered),
            "missing_signals": list(missing),
        },
    }


class FakeDocumentScorer:
    config = CONFIG
    revision = REVISION
    digest = "b" * 64

    def evaluate_document(self, text, dimension):
        checks = dimension.get("preflight_checks") or dimension["llm_checks"]
        return row(dimension["id"], (), [c["id"] for c in checks], "FAIL")

    def render_document(self, rows, name):
        return "# Document preflight\nAll requirements missing.\n"


class PreflightTest(unittest.TestCase):
    def test_inventory_keeps_native_fallback_separate(self):
        contract = document_contract(CONFIG)
        self.assertEqual(
            contract,
            [
                {"dimension": "design", "source": "preflight_checks", "signals": ["DOC-1", "DOC-2"]},
                {"dimension": "agent", "source": "llm_checks fallback", "signals": ["AGENT-1"]},
            ],
        )

    def test_quality_failure_is_evaluated_document_coverage(self):
        result = validate_document_findings([row(), row("agent", (), ("AGENT-1",), "FAIL")], document_contract(CONFIG))
        self.assertEqual(result["status"], "complete")
        self.assertEqual(result["quality_missing_ids"], ["DOC-2", "AGENT-1"])
        self.assertEqual(result["counts"]["evaluated"], 3)

    def test_missing_duplicate_and_unexpected_dimensions_fail(self):
        for rows in [[row()], [row(), row()], [row(), row("other", (), ("AGENT-1",), "FAIL")]]:
            with self.subTest(rows=rows):
                self.assertEqual(validate_document_findings(rows, document_contract(CONFIG))["status"], "incomplete")

    def test_malformed_and_conflicting_raw_responses_do_not_become_fail_evidence(self):
        baseline = [row(), row("agent", (), ("AGENT-1",), "FAIL")]
        for changed in [
            row()["response"].replace("STATUS: WARN\n", ""),
            row()["response"].replace("STATUS: WARN", "STATUS: WARNING"),
            row()["response"] + "\nSTATUS: FAIL",
            row()["response"].replace("MISSING_SIGNALS: DOC-2", "MISSING_SIGNALS: DOC-1, DOC-2"),
            row()["response"].replace("MISSING_SIGNALS: DOC-2", "MISSING_SIGNALS: TYPO"),
            row()["response"].replace("COVERED_SIGNALS: DOC-1", "COVERED_SIGNALS: DOC-1, DOC-1"),
            row()["response"].replace("MISSING_SIGNALS: DOC-2", "MISSING_SIGNALS: none"),
            row()["response"].replace("STATUS: WARN", "STATUS: PASS"),
        ]:
            with self.subTest(response=changed):
                rows = copy.deepcopy(baseline)
                rows[0]["response"] = changed
                self.assertEqual(validate_document_findings(rows, document_contract(CONFIG))["status"], "incomplete")

    def test_native_findings_must_match_preserved_response(self):
        rows = [row(), row("agent", (), ("AGENT-1",), "FAIL")]
        rows[0]["finding"]["covered_signals"] = ["DOC-1", "DOC-2"]
        self.assertEqual(validate_document_findings(rows, document_contract(CONFIG))["status"], "incomplete")

    def test_contract_rejects_ambiguous_ids(self):
        config = copy.deepcopy(CONFIG)
        config["dimensions"]["dimensions"][1]["llm_checks"][0]["id"] = "DOC-1"
        with self.assertRaises(ValueError):
            document_contract(config)

    def execute(self, root, backend=None, expected=None):
        doc = Path(root) / "design.txt"
        doc.write_text("Design snapshot")
        digest = hashlib.sha256(doc.read_bytes()).hexdigest()
        return assess_document(
            doc,
            expected or digest,
            "approved design snapshot",
            Path(root) / "results",
            Path("unused"),
            scorer_revision=REVISION,
            backend=backend or FakeDocumentScorer(),
        )

    def test_document_identity_and_separate_artifacts_are_preserved(self):
        with tempfile.TemporaryDirectory() as directory:
            result = self.execute(directory)
            self.assertEqual(result["status"], "complete")
            self.assertEqual(result["assessment_kind"], "document_preflight")
            self.assertEqual(result["document_sha256"], hashlib.sha256(b"Design snapshot").hexdigest())
            output = Path(directory) / "results"
            for name in ("assessment.json", "report.md", "coverage.json", "manifest.json", "contract.json"):
                self.assertTrue((output / name).read_text().strip())
            self.assertEqual(
                json.loads((output / "coverage.json").read_text())["quality_missing_ids"], ["DOC-1", "DOC-2", "AGENT-1"]
            )

    def test_input_drift_and_revision_mismatch_prevent_scoring(self):
        class NoCalls(FakeDocumentScorer):
            def evaluate_document(self, *args):
                raise AssertionError("Must not assess")

        for bad in ("document", "revision"):
            with self.subTest(bad=bad), tempfile.TemporaryDirectory() as directory:
                backend = NoCalls()
                if bad == "revision":
                    backend.revision = "c" * 40
                result = self.execute(directory, backend, "d" * 64 if bad == "document" else None)
                self.assertEqual(result["exit_code"], 1)
                self.assertEqual(result["error"], "ValueError")

    def test_partial_results_survive_later_execution_failure(self):
        class FailsLater(FakeDocumentScorer):
            def evaluate_document(self, text, dimension):
                if dimension["id"] == "agent":
                    raise RuntimeError("Synthetic inference error")
                return super().evaluate_document(text, dimension)

        with tempfile.TemporaryDirectory() as directory:
            result = self.execute(directory, FailsLater())
            self.assertEqual(result["exit_code"], 1)
            saved = json.loads((Path(directory) / "results/assessment.json").read_text())
            self.assertEqual(len(saved["dimensions"]), 1)

    def test_report_failure_cannot_return_complete(self):
        class EmptyReport(FakeDocumentScorer):
            def render_document(self, *args):
                return ""

        with tempfile.TemporaryDirectory() as directory:
            self.assertEqual(self.execute(directory, EmptyReport())["exit_code"], 1)

    def test_existing_artifacts_are_never_reused(self):
        with tempfile.TemporaryDirectory() as directory:
            self.execute(directory)
            with self.assertRaises(FileExistsError):
                self.execute(directory)


if __name__ == "__main__":
    unittest.main()
