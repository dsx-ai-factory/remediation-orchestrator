# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Local-only assessment orchestration."""

import argparse
import contextlib
import io
import json
import os
import re
from datetime import datetime
from pathlib import Path

from tools.oss_scorecard.coverage import validate_assessment

DEFAULT_REPO = "dsx-ai-factory/remediation-orchestrator"
_LISTS = {
    name: name + "_signal_ids"
    for name in ("unknown", "not_scanned", "missing_openssf", "inconclusive", "hidden", "not_applicable", "waived")
}


def build_contract(config, readiness, revision, digest):
    """Build the expected inventory from the verified scorer configuration."""
    dimensions = config["dimensions"]["dimensions"]
    signals = []
    applicability = {}
    document_signals = []
    openssf_required = False
    for dim in dimensions:
        applicability.update(dim.get("signal_applicability", {}))
        document_signals.extend(check["id"] for check in dim["preflight_checks"])
        for group, kind, bonus in [
            ("api_checks", "api", False),
            ("llm_checks", "llm", False),
            ("bonus_checks", None, True),
        ]:
            for check in dim[group]:
                signals.append(
                    {
                        "id": check["id"],
                        "dimension": dim["id"],
                        "type": kind or ("llm" if "check" in check else "api"),
                        "bonus": bonus,
                    }
                )
                openssf_required |= "openssf_scorecard_check" in check
    for ids in [
        [dim["id"] for dim in dimensions],
        [s["id"] for s in signals],
        [c["id"] for c in readiness],
        document_signals,
    ]:
        if any(not isinstance(i, str) or not i for i in ids) or len(set(ids)) != len(ids):
            raise ValueError("Duplicate or invalid configured identifiers")
    pairs = [(c["signal"], c["label"]) for c in readiness]
    if len(set(pairs)) != len(pairs) or not signals or not readiness:
        raise ValueError("Missing or ambiguous configured checks")
    return {
        "scorer_revision": revision,
        "config_digest": digest,
        "dimensions": [dim["id"] for dim in dimensions],
        "signals": signals,
        "readiness": [c["id"] for c in readiness],
        "readiness_definitions": readiness,
        "applicability": applicability,
        "document_signals": document_signals,
        "openssf_required": openssf_required,
        "openssf_max_age_days": 5,
    }


def normalize_result(raw, contract):
    """Adapt native results without dropping unexpected identities or gaps."""
    result = raw["assessment"]
    normalized = dict(raw["metadata"])
    normalized.update(repository=result["org"] + "/" + result["repo"], commit=result["commit_sha"])
    if type(result["api_only"]) is not bool:
        raise ValueError("Invalid API-only mode marker")
    if result["api_only"]:
        normalized["mode"] = "api"
    normalized["dimensions"] = list(result["scores"])
    specs = {s["id"]: s for s in contract["signals"]}
    rows = []
    for group, bonus in [("signals", False), ("bonus", True)]:
        for dimension, values in result[group].items():
            for identifier, value in values.items():
                rows.append(
                    {
                        "id": identifier,
                        "dimension": dimension,
                        "type": specs.get(identifier, {}).get("type", "unknown"),
                        "bonus": bonus,
                        "value": value,
                    }
                )
    normalized["signals"] = rows
    normalized["exceptions"] = {name: result[field] for name, field in _LISTS.items()}
    normalized["waivers"] = result["waivers"]
    normalized["not_applicable_evidence"] = {}
    by_id = {s["id"]: s for s in rows}
    for identifier in normalized["exceptions"]["not_applicable"]:
        rule = contract["applicability"].get(identifier)
        if not isinstance(rule, dict) or rule.get("equals") is not True:
            continue
        dependency = rule.get("signal")
        excluded_dependency = any(dependency in ids for ids in normalized["exceptions"].values())
        if by_id.get(dependency, {}).get("value") is False and not excluded_dependency:
            normalized["not_applicable_evidence"][identifier] = {
                "reason": f"Configured prerequisite {dependency} evaluated FALSE",
                "source": f"scorer {contract['scorer_revision']}, config {contract['config_digest']}, declared commit {normalized['commit']}",
            }
    definitions = {(c["signal"], c["label"]): c for c in contract["readiness_definitions"]}
    normalized["readiness"] = []
    for check in raw["readiness"]:
        definition = definitions.get((check["signal"], check["label"]))
        record = {"id": definition["id"] if definition else "unexpected:" + check["label"], "value": check["passed"]}
        detail = check.get("detail")
        if check.get("error") is not None:
            record["error"] = check["error"]
        elif isinstance(detail, str) and ("skipped" in detail.lower() or detail.startswith("LLM check failed:")):
            record["error"] = "Readiness check was skipped or could not execute"
        elif definition and definition["type"] == "llm" and not _readiness_evaluated(check, definition):
            record["error"] = "Readiness inference returned no parseable evidence"
        normalized["readiness"].append(record)
    return normalized


def _readiness_evaluated(check, definition):
    evidence = check.get("inference_evidence")
    if not isinstance(evidence, dict):
        return False
    if evidence.get("kind") == "required_files_absent":
        paths = definition.get("paths", [])
        relevant = [".github/workflows"] if ".github/workflows" in paths else paths
        return (
            bool(paths)
            and evidence.get("paths") == paths
            and evidence.get("lookups") == {p: "absent_or_empty" for p in relevant}
            and check["passed"] is False
        )
    responses = evidence.get("responses")
    if evidence.get("kind") != "inference" or not isinstance(responses, list) or len(responses) != 1:
        return False
    response = responses[0]
    if not isinstance(response, str):
        return False
    values = re.findall(r"^RESULT:[ \t]*(PASS|FAIL)[ \t]*$", response, re.I | re.M)
    details = re.findall(r"^DETAIL:[ \t]*(\S[^\n]*)$", response, re.M)
    return len(values) == 1 and len(details) == 1 and check["passed"] is (values[0].upper() == "PASS")


def _openssf_gaps(raw, contract, repo):
    if not contract["openssf_required"]:
        return []
    evidence = raw.get("openssf", {})
    reason = None
    if (
        evidence.get("source") not in {"store", "cli"}
        or evidence.get("repository") != repo
        or evidence.get("payload_repository") != repo
    ):
        reason = "Missing or mismatched OpenSSF source/repository"
    elif not isinstance(evidence.get("commit"), str) or not re.fullmatch(
        r"(?:[0-9a-f]{40}|[0-9a-f]{64})", evidence["commit"]
    ):
        reason = "OpenSSF assessed revision is unavailable"
    else:
        try:
            assessed = datetime.fromisoformat(raw["metadata"]["assessed_at"].replace("Z", "+00:00"))
            scanned = datetime.fromisoformat(evidence["scanned_at"].replace("Z", "+00:00"))
            age = (assessed - scanned).total_seconds()
            if (
                scanned.utcoffset() is None
                or assessed.utcoffset() is None
                or age < -300
                or age >= contract["openssf_max_age_days"] * 86400
            ):
                reason = "OpenSSF evidence is stale or future-dated"
        except (KeyError, TypeError, ValueError):
            reason = "OpenSSF freshness cannot be verified"
    return [{"id": "openssf", "reason": reason}] if reason else []


def _redact(text):
    for name, value in os.environ.items():
        if value and ("TOKEN" in name or "API_KEY" in name or "PASSWORD" in name):
            text = text.replace(value, "[REDACTED]")
    return text


def _write(directory, name, value, *, json_value=True):
    def redact_value(item):
        if isinstance(item, str):
            return _redact(item)
        if isinstance(item, dict):
            return {redact_value(key): redact_value(val) for key, val in item.items()}
        if isinstance(item, (list, tuple)):
            return [redact_value(val) for val in item]
        return item

    text = (
        json.dumps(redact_value(value), indent=2, sort_keys=True, allow_nan=False) + "\n"
        if json_value
        else _redact(value)
    )
    path = directory / name
    path.write_text(text, encoding="utf-8")
    path.chmod(0o600)


def _coverage_report(coverage, metadata):
    """Render the project verdict without inheriting native coverage claims."""
    counts = coverage.get("counts", {})
    lines = [
        "# Assessment coverage",
        "",
        f"**Repository:** {metadata.get('repository', 'unavailable')}",
        f"**Declared commit:** `{metadata.get('commit', 'unavailable')}`",
        f"**Mode:** {metadata.get('mode', 'unavailable')}",
        f"**Coverage:** {coverage['status']}",
        "",
        "| Checks | Evaluated / expected |",
        "| --- | --- |",
        f"| Repository signals | {counts.get('evaluated_signals', 0)} / {counts.get('expected_signals', 'unavailable')} |",
        f"| Readiness | {counts.get('evaluated_readiness', 0)} / {counts.get('expected_readiness', 'unavailable')} |",
        "",
        f"Supported not-applicable signals: {counts.get('not_applicable_signals', 0)} (separate from evaluated checks).",
        "",
        "The expected inventory includes deferred checks. A quality failure is an evaluated check; "
        "missing, skipped, and unresolved checks remain coverage gaps. Limited mode never establishes full coverage.",
        "",
        "## Quality failures",
        "",
    ]
    lines.extend(f"- `{identifier}`" for identifier in coverage.get("quality_failure_ids", []))
    if not coverage.get("quality_failure_ids"):
        lines.append("None among the evaluated checks.")
    lines.extend(["", "## Coverage gaps", ""])
    lines.extend(f"- `{gap['id']}`: {gap['reason']}" for gap in coverage.get("gaps", []))
    if not coverage.get("gaps"):
        lines.append("No gaps detected in this assessment mode.")
    lines.extend(
        [
            "",
            "## Scorer diagnostics",
            "",
            "[Native scorer report](scorer-report.md) preserves supplementary scoring details. "
            "Its completeness, exclusion, and readiness labels use the scorer's own rules; "
            "the project coverage verdict and gap list above are authoritative.",
        ]
    )
    return "\n".join(lines) + "\n"


def assess_repository(repo, output_dir, scorer_root, mode="full", *, scorer_revision, backend=None):
    """Write local artifacts; incomplete assessments and execution errors fail."""
    output_dir = Path(output_dir)
    if output_dir.exists() and any(output_dir.iterdir()):
        raise FileExistsError("Use a new or empty output directory for each assessment")
    output_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
    manifest = {"status": "error", "exit_code": 1, "repository": repo, "mode": mode, "scorer_revision": scorer_revision}
    coverage = {"status": "error", "gaps": [], "quality_failure_ids": [], "counts": {}}
    diagnostics = io.StringIO()
    try:
        with contextlib.redirect_stdout(diagnostics), contextlib.redirect_stderr(diagnostics):
            if mode not in {"full", "api", "readiness"} or not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo):
                raise ValueError("Invalid repository or assessment mode")
            if backend is None:
                from tools.oss_scorecard.runtime import PinnedScorer

                backend = PinnedScorer(Path(scorer_root), scorer_revision, output_dir)
            if backend.contract["scorer_revision"] != scorer_revision:
                raise ValueError("Scorer revision differs from the requested revision")
            _write(output_dir, "contract.json", backend.contract)
            raw = backend.assess(repo, mode)
            _write(output_dir, "assessment.json", raw)
            normalized = normalize_result(raw, backend.contract)
            coverage = validate_assessment(normalized, backend.contract, repo, mode)
            gaps = _openssf_gaps(raw, backend.contract, repo)
            if gaps:
                coverage["gaps"].extend(gaps)
                if coverage["status"] in {"complete", "complete_with_exceptions"}:
                    coverage["status"] = "incomplete"
            _write(output_dir, "coverage.json", coverage)
            manifest.update(
                {
                    key: normalized.get(key)
                    for key in ("repository", "commit", "assessed_at", "scorer_revision", "config_digest")
                }
            )
            manifest["openssf"] = raw.get("openssf", {})
            report = backend.render(raw)
            if not isinstance(report, str) or not report.strip():
                raise ValueError("Required Markdown report is empty")
            _write(output_dir, "scorer-report.md", report, json_value=False)
            _write(output_dir, "report.md", _coverage_report(coverage, normalized), json_value=False)
            status = coverage["status"]
            manifest.update(
                status=status,
                exit_code=0 if status in {"complete", "complete_with_exceptions"} else 1 if status == "error" else 2,
            )
    except Exception as exc:
        manifest.update(status="error", exit_code=1, error=type(exc).__name__)
        coverage["status"] = "error"
        coverage["gaps"].append({"id": "execution", "reason": type(exc).__name__ + ": " + str(exc)})
    _write(output_dir, "runtime.log", diagnostics.getvalue(), json_value=False)
    _write(output_dir, "coverage.json", coverage)
    manifest["artifacts"] = sorted(p.name for p in output_dir.iterdir()) + ["manifest.json"]
    _write(output_dir, "manifest.json", manifest)
    return manifest


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="Assess this project locally without publication or notifications", allow_abbrev=False
    )
    parser.add_argument("--scorer-root", type=Path, required=True)
    parser.add_argument("--scorer-revision", required=True)
    parser.add_argument("--output-dir", type=Path, required=True)
    parser.add_argument("--mode", choices=("full", "api", "readiness"), default="full")
    args = parser.parse_args(argv)
    result = assess_repository(
        DEFAULT_REPO, args.output_dir, args.scorer_root, args.mode, scorer_revision=args.scorer_revision
    )
    print(json.dumps({"status": result["status"], "exit_code": result["exit_code"], "artifacts": str(args.output_dir)}))
    return result["exit_code"]
