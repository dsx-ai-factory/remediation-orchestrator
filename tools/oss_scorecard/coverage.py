# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Coverage validation, independent of the scoring runtime."""

import re
from datetime import datetime

_EXCEPTIONS = frozenset(
    {"unknown", "not_scanned", "missing_openssf", "inconclusive", "hidden", "not_applicable", "waived"}
)


def _strings(value, *, nonempty=False):
    if not isinstance(value, list) or (nonempty and not value):
        raise ValueError("Expected a nonempty list" if nonempty else "Expected a list")
    if any(not isinstance(item, str) or not item.strip() for item in value) or len(set(value)) != len(value):
        raise ValueError("Expected unique nonempty identifiers")
    return value


def _records(value, *, nonempty=False):
    if not isinstance(value, list) or (nonempty and not value) or any(not isinstance(item, dict) for item in value):
        raise ValueError("Expected a list of records")
    _strings([item["id"] for item in value], nonempty=nonempty)
    return {item["id"]: item for item in value}


def _nonblank(value):
    return isinstance(value, str) and bool(value.strip())


def _timestamp(value):
    if not isinstance(value, str):
        return False
    try:
        return datetime.fromisoformat(value.replace("Z", "+00:00")).utcoffset() is not None
    except ValueError:
        return False


def _validate(assessment, contract, expected_repo, mode):
    if not isinstance(assessment, dict) or not isinstance(contract, dict):
        raise ValueError("Assessment and contract must be objects")
    if mode not in {"full", "api", "readiness"} or not _nonblank(expected_repo):
        raise ValueError("Invalid mode or expected repository")
    dimensions = _strings(contract["dimensions"], nonempty=True)
    expected = _records(contract["signals"], nonempty=True)
    expected_readiness = _strings(contract["readiness"], nonempty=True)
    for spec in expected.values():
        if spec["dimension"] not in dimensions or spec["type"] not in {"api", "llm"} or type(spec["bonus"]) is not bool:
            raise ValueError("Invalid contract signal")
    for field, size in [("scorer_revision", 40), ("config_digest", 64)]:
        if not isinstance(contract[field], str) or not re.fullmatch(r"[0-9a-f]{" + str(size) + "}", contract[field]):
            raise ValueError("Invalid contract provenance")
    observed_dimensions = _strings(assessment["dimensions"])
    observed = _records(assessment["signals"])
    readiness = _records(assessment["readiness"])
    exceptions = assessment["exceptions"]
    if not isinstance(exceptions, dict) or set(exceptions) != _EXCEPTIONS:
        raise ValueError("Missing or unrecognized exception categories")
    exceptions = {name: _strings(ids) for name, ids in exceptions.items()}
    evidence = assessment["not_applicable_evidence"]
    waivers = assessment["waivers"]
    if not isinstance(evidence, dict) or not isinstance(waivers, list) or any(not isinstance(w, dict) for w in waivers):
        raise ValueError("Invalid exception evidence")

    gaps = []
    quality_failures = []
    counts = {
        "expected_signals": len(expected),
        "evaluated_signals": 0,
        "not_applicable_signals": 0,
        "waived_signals": len(exceptions["waived"]),
        "expected_readiness": len(expected_readiness),
        "evaluated_readiness": 0,
    }

    def gap(identifier, reason):
        gaps.append({"id": identifier, "reason": reason})

    for field, want in [
        ("repository", expected_repo),
        ("mode", mode),
        ("scorer_revision", contract["scorer_revision"]),
        ("config_digest", contract["config_digest"]),
    ]:
        if assessment.get(field) != want:
            gap(field, "Missing or mismatched assessment metadata")
    if not isinstance(assessment.get("commit"), str) or not re.fullmatch(
        r"(?:[0-9a-f]{40}|[0-9a-f]{64})", assessment["commit"]
    ):
        gap("commit", "Missing or invalid declared commit")
    if not _timestamp(assessment.get("assessed_at")):
        gap("assessed_at", "Missing or invalid assessment timestamp with timezone")
    for dim in sorted(set(dimensions) ^ set(observed_dimensions)):
        gap("dimension:" + dim, "Missing or unexpected dimension")
    for identifier in sorted(set(observed) - set(expected)):
        gap(identifier, "Unexpected signal")
    for name, identifiers in exceptions.items():
        for identifier in identifiers:
            if identifier not in expected:
                gap(identifier, "Unexpected identifier in " + name)
    for identifier in evidence:
        if identifier not in exceptions["not_applicable"]:
            gap(identifier, "Applicability evidence without corresponding exclusion")
    for waiver in waivers:
        if waiver.get("signal_id") not in exceptions["waived"]:
            gap(str(waiver.get("signal_id")), "Waiver metadata without corresponding exclusion")

    for identifier, spec in expected.items():
        result = observed.get(identifier)
        if result is None:
            gap(identifier, "Missing signal")
            continue
        if any(
            result.get(field) != spec[field] or type(result.get(field)) is not type(spec[field])
            for field in ("dimension", "type", "bonus")
        ):
            gap(identifier, "Signal identity/type does not match contract")
            continue
        if "value" not in result or (result["value"] is not None and type(result["value"]) is not bool):
            gap(identifier, "Signal result is not boolean or null")
            continue
        if result.get("error") is not None:
            gap(identifier, "Signal carries an execution error or malformed error field")
            continue
        categories = sorted(name for name, ids in exceptions.items() if identifier in ids)
        if categories:
            if categories == ["not_applicable"] and result["value"] is None:
                support = evidence.get(identifier)
                if isinstance(support, dict) and all(_nonblank(support.get(field)) for field in ("reason", "source")):
                    counts["not_applicable_signals"] += 1
                    continue
            gap(identifier, "Unresolved or unsupported exclusion: " + ", ".join(categories))
            continue
        if result["value"] is None:
            gap(identifier, "Signal was not evaluated")
        else:
            counts["evaluated_signals"] += 1
            if result["value"] is False:
                quality_failures.append(identifier)

    for identifier in sorted(set(readiness) - set(expected_readiness)):
        gap("readiness:" + identifier, "Unexpected readiness check")
    for identifier in expected_readiness:
        result = readiness.get(identifier)
        if result is None or type(result.get("value")) is not bool or result.get("error") is not None:
            gap("readiness:" + identifier, "Missing or unresolved readiness check")
        else:
            counts["evaluated_readiness"] += 1
            if result["value"] is False:
                quality_failures.append("readiness:" + identifier)
    if gaps:
        status = "incomplete"
    elif counts["not_applicable_signals"]:
        status = "complete_with_exceptions"
    else:
        status = "complete"
    if mode != "full":
        status = "limited"
    return {
        "status": status,
        "quality_failure_ids": sorted(quality_failures),
        "gaps": sorted(gaps, key=lambda g: (g["id"], g["reason"])),
        "counts": counts,
        "exceptions": exceptions,
    }


def validate_assessment(assessment: dict, contract: dict, expected_repo: str, mode: str) -> dict:
    """Return coverage separately from quality results."""
    try:
        return _validate(assessment, contract, expected_repo, mode)
    except (KeyError, TypeError, ValueError) as exc:
        return {
            "status": "error",
            "gaps": [{"id": "schema", "reason": str(exc)}],
            "quality_failure_ids": [],
            "counts": {},
            "exceptions": {},
        }
