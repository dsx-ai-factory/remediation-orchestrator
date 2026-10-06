#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Remediation Orchestrator dependency license gate.

Reads a Trivy license report (JSON), maps Trivy's license categories to OSRB
buckets, applies tools/license_check/allowlist.json, and fails on any weak or
strong copyleft or proprietary dependency that is not allow-listed. Interim
gate until the program is onboarded to Black Duck/nSpect.

Allow-list entries are matched by package name (glob); the "<ecosystem>:"
prefix is documentation only.

Exit codes: 0 = pass, 1 = violations found, 2 = usage/environment error.
"""

from __future__ import annotations

import argparse
import fnmatch
import json
import os
import sys

# Trivy lumps LGPL under "restricted" with GPL/AGPL; the gate blocks both.
TRIVY_CATEGORY_TO_OSRB = {
    "forbidden": "proprietary",
    "restricted": "strong copyleft",
    "reciprocal": "weak copyleft",
    "notice": "permissive",
    "permissive": "permissive",
    "unencumbered": "public domain",
    "unknown": "unknown",
    "": "unknown",
}

BLOCKED_CATEGORIES = {"weak copyleft", "strong copyleft", "proprietary"}

CATEGORY_RANK = {
    "public domain": 0,
    "permissive": 1,
    "weak copyleft": 2,
    "strong copyleft": 3,
    "proprietary": 4,
    "unknown": 5,
}


def rank(cat: str) -> int:
    return CATEGORY_RANK.get(cat, 5)


def load_trivy_report(path: str | None):
    """Load a Trivy JSON report from a file path or stdin ('-' / None)."""
    if path in (None, "-"):
        data = sys.stdin.read()
    else:
        with open(path, errors="ignore") as fh:
            data = fh.read()
    if not data.strip():
        raise ValueError("empty Trivy report")
    return json.loads(data)


def extract_rows(report) -> list[dict]:
    rows: list[dict] = []
    seen: set[tuple] = set()
    for result in report.get("Results", []) or []:
        target = result.get("Target", "")
        cls = result.get("Class", "")
        for lic in result.get("Licenses", []) or []:
            name = (lic.get("Name") or "").strip()
            category = (lic.get("Category") or "").strip().lower()
            pkg = (lic.get("PkgName") or lic.get("FilePath") or "").strip()
            osrb = TRIVY_CATEGORY_TO_OSRB.get(category, "unknown")
            key = (pkg, name, osrb)
            if key in seen:
                continue
            seen.add(key)
            rows.append(
                {
                    "name": pkg or "(unnamed)",
                    "license": name or "UNKNOWN",
                    "trivy_category": category or "unknown",
                    "category": osrb,
                    "class": cls,
                    "target": target,
                }
            )
    return rows


def load_allowlist(repo_root: str, allowlist_file: str | None) -> list[str]:
    """Return allow-list name globs, stripping any '<ecosystem>:' prefix."""
    candidates = []
    if allowlist_file:
        candidates.append(allowlist_file)
    candidates.append(os.path.join(repo_root, "tools", "license_check", "allowlist.json"))
    patterns: list[str] = []
    for path in candidates:
        if path and os.path.isfile(path):
            try:
                data = json.load(open(path))
            except Exception as e:  # noqa: BLE001
                print(f"WARNING: could not read allowlist {path}: {e}", file=sys.stderr)
                continue
            entries = data.get("allow", data if isinstance(data, list) else [])
            for entry in entries:
                name = entry.split(":", 1)[1] if ":" in entry else entry
                patterns.append(name)
            break
    return patterns


def is_allowlisted(row: dict, patterns: list[str]) -> bool:
    return any(fnmatch.fnmatch(row["name"], pat) for pat in patterns)


def _fmt(rows: list[dict]) -> str:
    width = max((len(r["name"]) for r in rows), default=10)
    lines = []
    for r in sorted(rows, key=lambda x: (x["name"].lower(), x["license"])):
        lines.append(f"  {r['name']:<{width}}  {r['category']:<14} {r['license']} ({r['trivy_category']})")
    return "\n".join(lines)


def _print_human(rows, violations, unknowns, report):
    counts: dict[str, int] = {}
    for r in rows:
        counts[r["category"]] = counts.get(r["category"], 0) + 1
    print("== Maestro license gate (Trivy) ==")
    print(f"scanned {len(rows)} dependency license(s)")
    for cat in sorted(counts, key=rank):
        print(f"  {cat:<16}: {counts[cat]}")
    print()

    if report:
        print("-- full classification --")
        print(_fmt(rows))
        print()

    if unknowns:
        print(f"-- {len(unknowns)} dependency(ies) with UNKNOWN license (not failing unless --fail-on-unknown) --")
        print(_fmt(unknowns))
        print()

    if violations:
        print(
            f"FAIL: {len(violations)} new copyleft/proprietary dependency(ies) "
            f"(weak/strong copyleft or proprietary, not allow-listed):"
        )
        print(_fmt(violations))
        print()
        print(
            "Each is a NEW copyleft/proprietary dependency. If it is acceptable "
            "(reviewed by OSRB/Legal, or covered by the internal-dependency "
            "review), add it to tools/license_check/allowlist.json."
        )
    else:
        print("PASS: no new copyleft or proprietary dependencies (all current ones are allow-listed).")


def find_repo_root(start: str) -> str:
    d = os.path.abspath(start)
    while True:
        if os.path.isfile(os.path.join(d, "go.mod")) and os.path.isdir(os.path.join(d, "src", "maestro")):
            return d
        parent = os.path.dirname(d)
        if parent == d:
            return os.path.abspath(start)
        d = parent


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument(
        "--input",
        "-i",
        default="-",
        help="Path to the Trivy license JSON report (default: stdin).",
    )
    ap.add_argument("--repo-root", default=None, help="Repo root (default: auto-detect from this script).")
    ap.add_argument("--allowlist", default=None, help="Path to a JSON allowlist file (overrides default).")
    ap.add_argument("--report", action="store_true", help="Print the full classification table, not just violations.")
    ap.add_argument("--json", action="store_true", help="Emit machine-readable JSON to stdout.")
    ap.add_argument("--fail-on-unknown", action="store_true", help="Also fail if any dependency license is UNKNOWN.")
    ap.add_argument(
        "--allow-empty",
        action="store_true",
        help="Do not error (exit 2) when the report contains no licenses. Unsafe for CI.",
    )
    args = ap.parse_args(argv)

    repo_root = args.repo_root or find_repo_root(os.path.dirname(os.path.abspath(__file__)))

    try:
        report = load_trivy_report(args.input)
    except FileNotFoundError:
        print(f"ERROR: Trivy report not found: {args.input}", file=sys.stderr)
        return 2
    except (ValueError, json.JSONDecodeError) as e:
        print(f"ERROR: could not parse Trivy report ({args.input}): {e}", file=sys.stderr)
        return 2

    rows = extract_rows(report)

    # An empty license set usually means dependencies weren't fetched, not a
    # clean tree; refuse to pass vacuously.
    if not rows and not args.allow_empty:
        print(
            "ERROR: Trivy reported no dependency licenses. Dependencies are "
            "likely not fetched, so the result is unreliable. Fetch them first "
            "(CI):\n"
            "  Go: go mod download (into the Go module cache Trivy reads)\n"
            "  JS: pnpm install (per Maestro manifest)\n"
            "Then re-run, or pass --allow-empty to override (unsafe).",
            file=sys.stderr,
        )
        return 2

    patterns = load_allowlist(repo_root, args.allowlist)

    violations, unknowns = [], []
    for r in rows:
        r["allowlisted"] = is_allowlisted(r, patterns)
        if r["category"] in BLOCKED_CATEGORIES and not r["allowlisted"]:
            violations.append(r)
        elif r["category"] == "unknown":
            unknowns.append(r)

    if args.json:
        print(json.dumps({"violations": violations, "unknowns": unknowns, "total": len(rows)}, indent=2))
    else:
        _print_human(rows, violations, unknowns, args.report)

    failed = bool(violations) or (args.fail_on_unknown and bool(unknowns))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
