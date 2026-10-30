# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import copy
import unittest

from tools.oss_scorecard.coverage import validate_assessment

REPO = "example/project"
REVISION = "a" * 40
DIGEST = "b" * 64


def fixture():
    contract = {
        "scorer_revision": REVISION,
        "config_digest": DIGEST,
        "dimensions": ["documentation", "security"],
        "signals": [
            {"id": "DOC-1", "dimension": "documentation", "type": "api", "bonus": False},
            {"id": "DOC-2", "dimension": "documentation", "type": "llm", "bonus": False},
            {"id": "SEC-1", "dimension": "security", "type": "api", "bonus": False},
            {"id": "SEC-B", "dimension": "security", "type": "api", "bonus": True},
        ],
        "readiness": ["license", "history"],
    }
    assessment = {
        "repository": REPO,
        "commit": "c" * 40,
        "assessed_at": "2026-10-29T20:00:00+00:00",
        "scorer_revision": REVISION,
        "config_digest": DIGEST,
        "mode": "full",
        "dimensions": ["documentation", "security"],
        "signals": [dict(s, value=True) for s in contract["signals"]],
        "readiness": [{"id": "license", "value": True}, {"id": "history", "value": True}],
        "exceptions": {
            key: []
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
        "not_applicable_evidence": {},
        "waivers": [],
    }
    return assessment, contract


class CoverageTest(unittest.TestCase):
    def check(self, assessment, contract, mode="full"):
        return validate_assessment(assessment, contract, REPO, mode)

    def test_complete_assessment_counts_bonus_and_readiness(self):
        assessment, contract = fixture()
        result = self.check(assessment, contract)
        self.assertEqual(result["status"], "complete")
        self.assertEqual(result["counts"]["evaluated_signals"], 4)
        self.assertEqual(result["counts"]["evaluated_readiness"], 2)

    def test_quality_failure_is_evaluated_coverage(self):
        assessment, contract = fixture()
        assessment["signals"][1]["value"] = False
        assessment["readiness"][0]["value"] = False
        result = self.check(assessment, contract)
        self.assertEqual(result["status"], "complete")
        self.assertEqual(result["quality_failure_ids"], ["DOC-2", "readiness:license"])

    def test_unresolved_evidence_overrides_upstream_complete_and_boolean(self):
        for field in ["unknown", "not_scanned", "missing_openssf", "inconclusive", "hidden", "waived"]:
            for value in [None, True, False]:
                with self.subTest(field=field, value=value):
                    assessment, contract = fixture()
                    assessment["complete"] = True
                    assessment["signals"][2]["value"] = value
                    assessment["exceptions"][field] = ["SEC-1"]
                    result = self.check(assessment, contract)
                    self.assertEqual(result["status"], "incomplete")
                    self.assertIn("SEC-1", [g["id"] for g in result["gaps"]])
                    self.assertNotIn("SEC-1", result["quality_failure_ids"])

    def test_missing_regular_bonus_readiness_and_dimension_cannot_pass(self):
        for group, index, gap in [
            ("signals", 0, "DOC-1"),
            ("signals", 3, "SEC-B"),
            ("readiness", 1, "readiness:history"),
            ("dimensions", 1, "dimension:security"),
        ]:
            with self.subTest(group=group, index=index):
                assessment, contract = fixture()
                del assessment[group][index]
                result = self.check(assessment, contract)
                self.assertEqual(result["status"], "incomplete")
                self.assertIn(gap, [g["id"] for g in result["gaps"]])

    def test_metadata_mismatch_and_malformed_metadata_cannot_pass(self):
        for field, value in [
            ("repository", "example/other"),
            ("commit", None),
            ("commit", "main"),
            ("assessed_at", "yesterday"),
            ("assessed_at", "2026-10-29"),
            ("scorer_revision", "d" * 40),
            ("config_digest", "e" * 64),
        ]:
            with self.subTest(field=field):
                assessment, contract = fixture()
                assessment[field] = value
                result = self.check(assessment, contract)
                self.assertIn(result["status"], ["error", "incomplete"])

    def test_duplicates_unexpected_ids_and_wrong_types_cannot_pass(self):
        for variant in [
            "duplicate",
            "unexpected",
            "wrong_dimension",
            "wrong_type",
            "wrong_bonus",
            "string_value",
            "integer_value",
            "readiness_duplicate",
            "readiness_error",
        ]:
            with self.subTest(variant=variant):
                assessment, contract = fixture()
                if variant == "duplicate":
                    assessment["signals"].append(copy.deepcopy(assessment["signals"][0]))
                elif variant == "unexpected":
                    assessment["signals"][0]["id"] = "UNEXPECTED"
                elif variant == "wrong_dimension":
                    assessment["signals"][0]["dimension"] = "security"
                elif variant == "wrong_type":
                    assessment["signals"][0]["type"] = "llm"
                elif variant == "wrong_bonus":
                    assessment["signals"][0]["bonus"] = True
                elif variant == "string_value":
                    assessment["signals"][0]["value"] = "PASS"
                elif variant == "integer_value":
                    assessment["signals"][0]["value"] = 1
                elif variant == "readiness_duplicate":
                    assessment["readiness"].append(copy.deepcopy(assessment["readiness"][0]))
                else:
                    assessment["readiness"][0]["error"] = "check unavailable"
                self.assertIn(self.check(assessment, contract)["status"], ["error", "incomplete"])

    def test_documented_not_applicable_is_separate_from_evaluated(self):
        assessment, contract = fixture()
        assessment["signals"][2]["value"] = None
        assessment["exceptions"]["not_applicable"] = ["SEC-1"]
        assessment["not_applicable_evidence"]["SEC-1"] = {
            "reason": "No artifact of this type",
            "source": "repository tree at declared commit",
        }
        result = self.check(assessment, contract)
        self.assertEqual(result["status"], "complete_with_exceptions")
        self.assertEqual(result["counts"]["evaluated_signals"], 3)
        self.assertEqual(result["counts"]["not_applicable_signals"], 1)

    def test_unsupported_or_conflicting_exclusion_is_incomplete(self):
        for variant in ["missing_evidence", "empty_source", "resolved_value", "conflicting", "unknown_id"]:
            with self.subTest(variant=variant):
                assessment, contract = fixture()
                assessment["signals"][2]["value"] = None
                assessment["exceptions"]["not_applicable"] = ["SEC-1"]
                assessment["not_applicable_evidence"]["SEC-1"] = {
                    "reason": "Not applicable",
                    "source": "documented evidence",
                }
                if variant == "missing_evidence":
                    assessment["not_applicable_evidence"] = {}
                elif variant == "empty_source":
                    assessment["not_applicable_evidence"]["SEC-1"]["source"] = ""
                elif variant == "resolved_value":
                    assessment["signals"][2]["value"] = True
                elif variant == "conflicting":
                    assessment["exceptions"]["inconclusive"] = ["SEC-1"]
                else:
                    assessment["exceptions"]["not_applicable"] = ["TYPO"]
                self.assertEqual(self.check(assessment, contract)["status"], "incomplete")

    def test_waiver_metadata_does_not_grant_coverage(self):
        assessment, contract = fixture()
        assessment["signals"][2]["value"] = None
        assessment["exceptions"]["waived"] = ["SEC-1"]
        assessment["waivers"] = [
            {
                "signal_id": "SEC-1",
                "approver": "owner",
                "expires_at": "2026-11-01",
                "justification": "Tracked separately",
            }
        ]
        result = self.check(assessment, contract)
        self.assertEqual(result["status"], "incomplete")
        self.assertEqual(result["counts"]["waived_signals"], 1)

    def test_limited_modes_cannot_claim_full_coverage(self):
        for mode in ["api", "readiness"]:
            assessment, contract = fixture()
            assessment["mode"] = mode
            self.assertEqual(self.check(assessment, contract, mode)["status"], "limited")
            self.assertIn(self.check(assessment, contract)["status"], ["error", "incomplete"])

    def test_malformed_input_and_contract_fail_closed(self):
        assessment, contract = fixture()
        for broken in [
            None,
            [],
            {},
            {**assessment, "signals": None},
            {**assessment, "exceptions": {"unknown": "DOC-1"}},
        ]:
            with self.subTest(broken=broken):
                self.assertEqual(self.check(broken, contract)["status"], "error")
        for broken in [
            None,
            {},
            {**contract, "signals": []},
            {**contract, "dimensions": []},
            {**contract, "readiness": []},
            {**contract, "signals": contract["signals"] * 2},
        ]:
            with self.subTest(contract=broken):
                self.assertEqual(self.check(assessment, broken)["status"], "error")

    def test_validation_does_not_mutate_input(self):
        assessment, contract = fixture()
        before = copy.deepcopy((assessment, contract))
        self.check(assessment, contract)
        self.assertEqual((assessment, contract), before)

    def test_explicit_errors_cannot_be_hidden_by_exclusions_or_falsey_values(self):
        for group in ["signals", "readiness"]:
            for error in ["check failed to execute", "", False, 0, [], {}]:
                for excluded in [False, True]:
                    with self.subTest(group=group, error=error, excluded=excluded):
                        assessment, contract = fixture()
                        assessment[group][0]["error"] = error
                        if excluded and group == "signals":
                            assessment["signals"][0]["value"] = None
                            assessment["exceptions"]["not_applicable"] = ["DOC-1"]
                            assessment["not_applicable_evidence"]["DOC-1"] = {
                                "reason": "No applicable files",
                                "source": "tree scan",
                            }
                        self.assertIn(self.check(assessment, contract)["status"], ["incomplete", "error"])


if __name__ == "__main__":
    unittest.main()
