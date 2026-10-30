# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Separate local document assessment with explicit signal accounting."""

import argparse
import contextlib
import copy
import hashlib
import io
import json
import os
import re
from datetime import datetime, timezone
from pathlib import Path
from unittest.mock import patch

from tools.oss_scorecard.run import _write
from tools.oss_scorecard.runtime import PinnedScorer, runtime_guard, verify_source


def document_contract(config):
    inventory = []
    for dim in config["dimensions"]["dimensions"]:
        checks = dim.get("preflight_checks") or dim.get("llm_checks", [])
        if checks:
            inventory.append(
                {
                    "dimension": dim["id"],
                    "source": "preflight_checks" if dim.get("preflight_checks") else "llm_checks fallback",
                    "signals": [check["id"] for check in checks],
                }
            )
    for values in ([d["dimension"] for d in inventory], [s for d in inventory for s in d["signals"]]):
        if (
            not values
            or any(not isinstance(v, str) or not v.strip() for v in values)
            or len(values) != len(set(values))
        ):
            raise ValueError("Empty or ambiguous document signal inventory")
    return inventory


def validate_document_findings(rows, contract):
    """A missing requirement is evaluated FAIL; unparseable evidence is a gap."""
    gaps, quality_missing, seen = [], [], set()
    expected = {d["dimension"]: d["signals"] for d in contract}
    evaluated = 0
    for row in rows:
        identifier = row.get("finding", {}).get("dim_id") if isinstance(row, dict) else None
        if not isinstance(identifier, str) or identifier not in expected or identifier in seen:
            gaps.append({"id": identifier, "reason": "Missing, duplicate, or unexpected dimension identity"})
            continue
        seen.add(identifier)
        try:
            finding, response = row["finding"], row["response"]
            fields = {}
            for key in ("STATUS", "COVERED", "MISSING", "ACTION", "COVERED_SIGNALS", "MISSING_SIGNALS"):
                values = re.findall(r"^" + key + r":[ \t]*(\S[^\n]*)$", response, re.M)
                if len(values) != 1:
                    raise ValueError("Missing or repeated " + key)
                fields[key] = values[0].strip()
            if fields["STATUS"] not in {"PASS", "WARN", "FAIL"}:
                raise ValueError("Invalid status")

            def ids(value):
                return [] if value.lower() == "none" else [s.strip() for s in value.split(",")]

            covered, missing = ids(fields["COVERED_SIGNALS"]), ids(fields["MISSING_SIGNALS"])
            all_ids = covered + missing
            if len(all_ids) != len(set(all_ids)) or set(all_ids) != set(expected[identifier]):
                raise ValueError("Missing, repeated, overlapping, or unexpected signal IDs")
            if fields["STATUS"] == "PASS" and missing:
                raise ValueError("PASS conflicts with missing requirements")
            if (
                finding.get("status") != fields["STATUS"]
                or finding.get("covered_signals") != covered
                or finding.get("missing_signals") != missing
            ):
                raise ValueError("Native finding disagrees with raw response")
            for field in ("covered", "missing", "action"):
                if finding.get(field) != fields[field.upper()]:
                    raise ValueError("Native finding disagrees with raw response text")
            evaluated += len(all_ids)
            quality_missing.extend(missing)
        except (KeyError, TypeError, ValueError) as exc:
            gaps.append({"id": identifier, "reason": str(exc)})
    gaps.extend(
        {"id": identifier, "reason": "Missing document dimension"} for identifier in expected if identifier not in seen
    )
    return {
        "status": "incomplete" if gaps else "complete",
        "gaps": gaps,
        "quality_missing_ids": quality_missing,
        "counts": {"expected": sum(len(v) for v in expected.values()), "evaluated": evaluated},
    }


class DocumentScorer(PinnedScorer):
    def evaluate_document(self, text, dimension):
        if not os.environ.get("NVIDIA_API_KEY") or not os.environ.get("NVIDIA_MODEL"):
            raise ValueError("Document preflight requires approved NVIDIA_API_KEY and NVIDIA_MODEL")
        if verify_source(self.root, self.revision) != self.digest:
            raise ValueError("Scorer source/configuration changed")
        responses = []
        dim = copy.deepcopy(dimension)
        group = "preflight_checks" if dim.get("preflight_checks") else "llm_checks"
        for check in dim[group]:
            # Native prompt asks for IDs but only interpolates each check's text.
            check["check"] = f"[{check['id']}] {check['check']}"
        with runtime_guard(self.inference_url):
            from skill.preflight.checks import score_document
            from skill.scoring.llm import LLMScorer

            original = LLMScorer._call_llm

            def capture(client, *args, **kwargs):
                response = original(client, *args, **kwargs)
                responses.append(response)
                return response

            with patch.object(LLMScorer, "_call_llm", capture):
                finding = score_document(text, dim, self.config.get("llm", {}))
        if verify_source(self.root, self.revision) != self.digest:
            raise ValueError("Scorer source/configuration changed during assessment")
        if len(responses) != 1:
            raise ValueError("Unexpected number of document inference responses")
        return {"finding": finding, "response": responses[0]}

    def render_document(self, rows, name):
        with runtime_guard(self.inference_url):
            from skill.preflight.checks import render_preflight_report

            return render_preflight_report([row["finding"] for row in rows], name)


def assess_document(document, expected_sha256, source, output_dir, scorer_root, *, scorer_revision, backend=None):
    output_dir = Path(output_dir)
    if output_dir.exists() and any(output_dir.iterdir()):
        raise FileExistsError("Use a new or empty document output directory")
    output_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
    manifest = {
        "assessment_kind": "document_preflight",
        "status": "error",
        "exit_code": 1,
        "scorer_revision": scorer_revision,
        "document_source": source,
        "assessed_at": datetime.now(timezone.utc).isoformat(),
        "model": os.environ.get("NVIDIA_MODEL"),
    }
    raw = {"metadata": {}, "dimensions": []}
    verdict = {"status": "error", "gaps": [], "quality_missing_ids": [], "counts": {}}
    diagnostics = io.StringIO()
    try:
        with contextlib.redirect_stdout(diagnostics), contextlib.redirect_stderr(diagnostics):
            data = Path(document).read_bytes()
            if not isinstance(source, str) or not source.strip():
                raise ValueError("Document source is required")
            if (
                not re.fullmatch(r"[0-9a-f]{64}", expected_sha256)
                or hashlib.sha256(data).hexdigest() != expected_sha256
            ):
                raise ValueError("Document content differs from the designated revision")
            text = data.decode("utf-8")
            if not text.strip():
                raise ValueError("Design input is empty")
            backend = backend or DocumentScorer(Path(scorer_root), scorer_revision, output_dir)
            if backend.revision != scorer_revision:
                raise ValueError("Scorer revision differs from requested revision")
            contract = document_contract(backend.config)
            manifest.update(document_sha256=expected_sha256, config_digest=backend.digest)
            raw["metadata"] = {key: value for key, value in manifest.items() if key not in {"status", "exit_code"}}
            _write(output_dir, "contract.json", contract)
            _write(output_dir, "assessment.json", raw)
            for dim in backend.config["dimensions"]["dimensions"]:
                if dim.get("preflight_checks") or dim.get("llm_checks"):
                    raw["dimensions"].append(backend.evaluate_document(text, dim))
                    _write(output_dir, "assessment.json", raw)
            verdict = validate_document_findings(raw["dimensions"], contract)
            _write(output_dir, "coverage.json", verdict)
            report = backend.render_document(raw["dimensions"], Path(document).stem)
            if not isinstance(report, str) or not report.strip():
                raise ValueError("Required document report is empty")
            _write(output_dir, "report.md", report, json_value=False)
            manifest.update(status=verdict["status"], exit_code=0 if verdict["status"] == "complete" else 2)
    except Exception as exc:
        manifest.update(status="error", exit_code=1, error=type(exc).__name__)
        verdict["status"] = "error"
        verdict["gaps"].append({"id": "execution", "reason": type(exc).__name__ + ": " + str(exc)})
    _write(output_dir, "runtime.log", diagnostics.getvalue(), json_value=False)
    _write(output_dir, "coverage.json", verdict)
    manifest["artifacts"] = sorted(p.name for p in output_dir.iterdir()) + ["manifest.json"]
    _write(output_dir, "manifest.json", manifest)
    return manifest


def main(argv=None):
    parser = argparse.ArgumentParser(description="Assess a designated design document locally", allow_abbrev=False)
    parser.add_argument("--document", type=Path, required=True)
    parser.add_argument("--document-sha256", required=True)
    parser.add_argument("--document-source", required=True)
    parser.add_argument("--scorer-root", type=Path, required=True)
    parser.add_argument("--scorer-revision", required=True)
    parser.add_argument("--output-dir", type=Path, required=True)
    args = parser.parse_args(argv)
    result = assess_document(
        args.document,
        args.document_sha256,
        args.document_source,
        args.output_dir,
        args.scorer_root,
        scorer_revision=args.scorer_revision,
    )
    print(json.dumps({"status": result["status"], "exit_code": result["exit_code"], "artifacts": str(args.output_dir)}))
    return result["exit_code"]


if __name__ == "__main__":
    raise SystemExit(main())
