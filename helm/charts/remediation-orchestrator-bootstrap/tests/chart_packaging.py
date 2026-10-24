# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check how the bootstrap chart ships and inlines its Temporal script.

Loaded by test_bootstrap.py, these cases verify that the chart inlines
files/temporal-prerequisites.sh without a ConfigMap, that only script edits
rename the Temporal Job, and that the packaged chart renders like the source.
"""

from pathlib import Path
import glob
import shutil
import tarfile
from nrotest.helpers import check, lacks, run, temp_dir, test_env
from bootstrap_fixtures import SCRIPT, by_component, chart, helm_args, render, temporal_container


def copied_chart():
    copied = Path(temp_dir(prefix="changed chart ")) / "bootstrap"
    shutil.copytree(chart(), copied, ignore=shutil.ignore_patterns("__pycache__", "*.pyc"))
    return copied


def test_chart_renders_no_configmap():
    for args in [[], ["--set", "temporal.management=manage"], ["--set", "temporal.job.enabled=false"]]:
        check.eq([doc for doc in render(args) if doc["kind"] == "ConfigMap"], [], args)


def test_script_edit_renames_only_temporal_job():
    baseline = by_component(render())
    copied = copied_chart()
    script = copied / SCRIPT
    script.write_text(script.read_text() + "# A comment-only revision.\n")
    changed = by_component(render(chart_dir=copied))
    check.eq(changed["migrate"], baseline["migrate"])
    check.ne(changed["temporal"]["metadata"]["name"], baseline["temporal"]["metadata"]["name"])
    check.eq(temporal_container(changed["temporal"])["args"][1], script.read_text())


def test_lint_strict():
    run(["helm", "lint", "--strict", chart(), "-f", chart() + "/ci/lint-values.yaml"], test_env())


def test_package_excludes_tests_and_renders_the_same():
    env = test_env()
    directory = temp_dir(prefix="bootstrap package ")
    run(["helm", "package", chart(), "--destination", directory], env)
    archives = glob.glob(directory + "/*.tgz")
    check.eq(len(archives), 1)
    with tarfile.open(archives[0], "r:gz") as archive:
        names = archive.getnames()
        script = archive.extractfile("remediation-orchestrator-bootstrap/" + SCRIPT).read()
    check.eq(script, (Path(chart()) / SCRIPT).read_bytes())
    contents = "\n".join(names)
    lacks(contents, "/tests/")
    lacks(contents, "/ci/")
    # PostgreSQL readiness lives in the app image.
    lacks(contents, "/files/wait-postgres.sh")
    source = run(helm_args(), env).stdout
    check.eq(run(helm_args(chart_dir=archives[0]), env).stdout, source)
