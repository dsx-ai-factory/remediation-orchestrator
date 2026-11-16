# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Generate the module catalog and existing module README notices from metadata."""

import argparse
import json
import os
import subprocess
from pathlib import Path

from python.runfiles import runfiles

CATALOG = "docs/docs/reference/module-catalog.md"
START = "<!-- module-catalog:start -->"
END = "<!-- module-catalog:end -->"
GITHUB = "https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/"
LABELS = {
    "documented_setup": "Documented setup",
    "adaptation_required": "Adaptation required",
    "no_external_setup": "No external setup documented",
}


def render_catalog(entries):
    text = """---
title: Module catalog
sidebar_position: 1
---

<!-- Generated from module registrations and modules/catalog/metadata.json. Run bazel run //tools/modulecatalog. -->

# Module catalog

Use this catalog to choose integrations and identify the infrastructure you
must provide. The names below are configuration registrations, including
framework modules and operator-named families. Some modules expose globals or
UI/API services rather than a Starlark namespace. Family rows describe defaults
for each configured instance; inspect the selected backend's requirements too.

## Lifecycle and prerequisites

The project default is **Experimental**: available for evaluation and feedback.
APIs, configuration and module interfaces may change incompatibly. Evaluate in
a test environment before production use. Every registered module inherits this
designation unless its metadata records a lifecycle override. Production means
maintainers recommend the documented conditions and commit to stated compatibility
and maintenance expectations. Deprecated means maintainers recommend migration
and document replacements, maintenance scope and any removal plan. Private service
requirements and incomplete setup documentation do not imply deprecation. See the
[release policy](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/RELEASE.md#module-lifecycle)
for these definitions and expectations. Lifecycle does not control loading.


| External setup | Meaning |
| --- | --- |
| Documented setup | A setup or usage contract is documented with the stated operator prerequisites. |
| Adaptation required | Integration code exists, but setup or behavior needs deployment-specific configuration and validation. |
| No external setup documented | No complete external setup is documented. Treat the implementation as a reference until you supply and validate its prerequisites. |

These statuses describe setup guidance. They do not certify testing, maturity,
production suitability or support. A paid service or separately licensed tool
can be an obtainable prerequisite. The standard runtime needs PostgreSQL and
Temporal; operators also supply workflow scripts and deployment configuration.
Check every required dependency and optional backend you use. Inclusion in this
catalog does not enable a module, and these labels do not enforce loading or
transitive opt-ins. See the [configuration guide](../guides/deployment-checklist.md) and the
[release policy](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/RELEASE.md).

## Module inventory and dependency SBOM

This catalog describes first-party module setup. Each stable release also
attaches `nro-source-sbom.cdx.json`, generated from that release's approved source
revision. That CycloneDX inventory describes recognized Go and npm dependencies,
including development and documentation dependencies. It does not identify
which modules a deployment enables, establish external service availability,
or inventory a built image, its OS packages, or every Bazel toolchain.
See [SBOM coverage](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/SECURITY.md#release-dependency-sbom)
and the separately maintained
[third-party notices](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/THIRD_PARTY_NOTICES.txt).

Read the catalog and guides at the release tag you are evaluating; main can
advance beyond that release. Select the same tag in linked source guides too.
Lifecycle and setup guidance do not replace candidate-specific
validation evidence or the release SBOM.

## Modules and families

| Configuration name | Lifecycle | External setup | Requirements and guidance |
| --- | --- | --- | --- |
"""
    for entry in entries:
        name = entry["name"] + ("*" if entry["kind"] == "family" else "")
        text += f"| [`{name}`]({GITHUB}{entry['guide']}) | {entry['lifecycle'].capitalize()} | {LABELS[entry['external_setup']]} | {entry['reason']} **Prerequisites:** {entry['prerequisites']} |\n"
    return text


def notice(entries, readme):
    catalog = os.path.relpath(CATALOG, Path(readme).parent)
    lines = [START, "", f"> **Prerequisites and limitations** — [Module catalog]({catalog})", ">"]
    for e in entries:
        name = e["name"] + ("*" if e["kind"] == "family" else "")
        if e["lifecycle"] != "experimental":
            lines.extend([f"> **{e['lifecycle'].capitalize()}** — see the module catalog for lifecycle guidance.", ">"])
        lines.extend(
            [
                f"> **`{name}`: {LABELS[e['external_setup']]}.** {e['reason']}",
                f"> Prerequisites: {e['prerequisites']}",
                ">",
            ]
        )
    lines.extend(["> Setup guidance does not establish QA validation or production support.", "", END])
    return "\n".join(lines)


def outputs(root, entries):
    result = {CATALOG: render_catalog(entries)}
    by_readme = {}
    for entry in entries:
        readme = entry["source"] + "/README.md"
        if (root / readme).is_file():
            by_readme.setdefault(readme, []).append(entry)
    for readme, group in by_readme.items():
        content = (root / readme).read_text()
        block = notice(group, readme)
        if START in content:
            start = content.index(START)
            end = content.index(END, start) + len(END)
            content = content[:start] + block + content[end:]
        else:
            # Keep existing anchors and title, and put the notice before setup.
            lines = content.splitlines(keepends=True)
            title = next(i for i, line in enumerate(lines) if line.startswith("# "))
            lines.insert(title + 1, "\n" + block + "\n")
            content = "".join(lines)
        result[readme] = content
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    root = Path(os.environ.get("BUILD_WORKSPACE_DIRECTORY", "."))
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    inventory = runfiles.Create().Rlocation(os.environ["MODULE_CATALOG_INVENTORY"])
    if not inventory:
        parser.error("Run this tool with bazel run //tools/modulecatalog")
    entries = json.loads(subprocess.check_output([inventory], text=True))
    stale = []
    for path, text in outputs(root, entries).items():
        target = root / path
        if not target.exists() or target.read_text() != text:
            stale.append(path)
            if not args.check:
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text(text)
    if args.check and stale:
        parser.exit(1, "Module documentation is stale: " + ", ".join(stale) + "\nRun bazel run //tools/modulecatalog\n")
    print(f"Module catalog: {len(entries)} entries; {len(stale)} files {'stale' if args.check else 'updated'}")


if __name__ == "__main__":
    main()
