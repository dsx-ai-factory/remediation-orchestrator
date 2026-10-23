# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check how the bootstrap chart packages and mounts its Python task code.

Loaded by test_bootstrap.py, these cases verify immutable ConfigMap contents and
hashes, reproduce read-only projected-volume execution and compare packaged
rendering with source rendering. Task execution uses the fake Temporal CLI
fixtures rather than a live service.
"""

from pathlib import Path
import glob
import shutil
import sys
import tarfile
from nrotest.helpers import check, command, lacks, run, temp_dir, test_env
from bootstrap_fixtures import ADMIN_IMAGE, MOUNTED_COMMAND, by_component, chart, helm_args, jobs, next_named, render
from temporal_fixtures import count_call, run_script, run_wait, valid_state


def python_files():
    directory = Path(chart()) / "files/nro-python"
    return {path.relative_to(directory).as_posix(): path.read_bytes() for path in directory.rglob("*.py")}


def task_configmap(docs):
    maps = [doc for doc in docs if doc["kind"] == "ConfigMap"]
    check.eq(len(maps), 1)
    return maps[0]


def projected_python(docs):
    """Reproduce kubelet's nested ConfigMap paths and atomic ..data symlink."""
    configmap = task_configmap(docs)
    temporal = by_component(docs)["temporal"]
    pod = temporal["spec"]["template"]["spec"]
    volume = next_named(pod["volumes"], "nro-python")
    projection = volume["configMap"]
    check.eq(projection["name"], configmap["metadata"]["name"])
    check.eq(projection["defaultMode"], 0o444)
    items = projection["items"]
    check.eq({item["key"] for item in items}, set(configmap["data"]))
    check.eq({item["path"] for item in items}, set(python_files()))
    mounted = Path(temp_dir(prefix="projected Python "))
    # Like kubelet, write the files into a timestamped directory, publish it
    # through ..data and expose each top-level entry as a relative link.
    version = mounted / "..2026_01_01"
    version.mkdir()
    for item in items:
        target = version / item["path"]
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(configmap["data"][item["key"]].encode())
        target.chmod(0o444)
    (mounted / "..data").symlink_to(version.name, target_is_directory=True)
    top_level_entries = {Path(item["path"]).parts[0] for item in items}
    for name in top_level_entries:
        (mounted / name).symlink_to(Path("..data") / name, target_is_directory=(version / name).is_dir())
    # Make the tree read-only only after setup is complete, deepest directories
    # first, so Python cannot write bytecode anywhere in the projection.
    version_directories = sorted((path for path in version.rglob("*") if path.is_dir()), reverse=True)
    for directory in version_directories:
        directory.chmod(0o555)
    version.chmod(0o555)
    mounted.chmod(0o555)
    return mounted


def test_task_configmap_and_mount_contract():
    docs = render()
    configmap = task_configmap(docs)
    check.eq(configmap["immutable"], True)
    check.eq(configmap["metadata"]["namespace"], "test-ns")
    annotations = configmap["metadata"].get("annotations", {})
    check.false("helm.sh/hook" in annotations)
    check.false("helm.sh/resource-policy" in annotations)
    check.true(all("/" not in key for key in configmap["data"]))
    check.false("nro_helm/__main__.py" in python_files())
    check.true("nro_helm/schema.py" in python_files())  # The whole package ships, including native tasks.
    suffix = configmap["metadata"]["name"].rsplit("-tasks-", 1)[1]
    check.eq(len(suffix), 12)
    check.true(all(c in "0123456789abcdef" for c in suffix))
    mounted = projected_python(docs)
    for path, content in python_files().items():
        check.eq((mounted / path).read_bytes(), content, path)
    temporal = jobs()["temporal"]["spec"]["template"]["spec"]
    for container in temporal["containers"] + temporal["initContainers"]:
        mount = next_named(container["volumeMounts"], "nro-python")
        check.eq(mount, {"name": "nro-python", "mountPath": "/opt/nro-python", "readOnly": True})
        check.eq({entry["name"]: entry.get("value") for entry in container["env"]}["HOME"], "/tmp")
        check.eq(container["command"][:4], MOUNTED_COMMAND)
        check.eq(container["image"], ADMIN_IMAGE)
    check.eq(task_configmap(render()), configmap)


def test_task_configmap_common_annotations_and_name_limits():
    configmap = task_configmap(
        render(["--set", "commonAnnotations.owner=example,commonAnnotations.helm\\.sh/resource-policy=keep"])
    )
    check.eq(configmap["metadata"]["annotations"], {"owner": "example", "helm.sh/resource-policy": "keep"})
    for args, release in [([], "r" * 53), (["--set-string", "fullnameOverride=" + "f" * 40], "bootstrap")]:
        name = task_configmap(render(args, release=release))["metadata"]["name"]
        check.true(len(name) <= 63, name)
        check.true(name[0].isalnum() and name[-1].isalnum(), name)


def test_disabled_temporal_job_omits_task_configmap():
    for settings in ["temporal.job.enabled=false", "temporal.job.enabled=false,migrations.enabled=false"]:
        check.eq([doc for doc in render(["--set", settings]) if doc["kind"] == "ConfigMap"], [])


def test_python_code_and_filename_changes_only_temporal_job():
    baseline_docs = render()
    baseline = by_component(baseline_docs)
    for mutation in ["data", "filename"]:
        copied = Path(temp_dir(prefix="changed chart ")) / "bootstrap"
        shutil.copytree(chart(), copied)
        source = copied / "files/nro-python/nro_helm/schema.py"
        if mutation == "data":
            source.write_bytes(source.read_bytes() + b"\n# A code-only revision.\n")
        else:
            source.rename(source.with_name("schema_renamed.py"))
        docs = render(chart_dir=copied)
        changed = by_component(docs)
        check.eq(changed["migrate"], baseline["migrate"], mutation)
        check.ne(changed["temporal"]["metadata"]["name"], baseline["temporal"]["metadata"]["name"], mutation)
        check.ne(task_configmap(docs)["metadata"]["name"], task_configmap(baseline_docs)["metadata"]["name"], mutation)


def test_projected_configmap_executes_temporal_tasks_without_bytecode():
    mounted = projected_python(render())
    outcome = run_script(valid_state(), entry=str(mounted))
    check.eq(outcome.final["attributes"], valid_state()["attributes"])
    count_call(outcome, ["namespace", "describe"], 1)
    run_wait(1, entry=str(mounted))
    check.eq(list(mounted.rglob("__pycache__")), [])
    check.eq(list(mounted.rglob("*.pyc")), [])
    for path, content in python_files().items():
        check.eq((mounted / path).read_bytes(), content, path)
        check.eq((mounted / path).stat().st_mode & 0o777, 0o444)


def test_native_directory_entry_does_not_write_chart_bytecode():
    root = Path(temp_dir(prefix="native Python "))
    copied = root / "charts/remediation-orchestrator-bootstrap"
    shutil.copytree(chart(), copied, ignore=shutil.ignore_patterns("__pycache__", "*.pyc"))
    (root / "scripts").mkdir()
    shutil.copyfile(Path(chart()).parents[1] / "scripts/__main__.py", root / "scripts/__main__.py")
    # Native Helmfile calls omit -B. Usage still imports the complete task package.
    result = command([sys.executable, "-I", root / "scripts"], env=test_env())
    check.eq(result.returncode, 2, result.stderr)
    check.true("tasks:" in result.stderr, result.stderr)
    check.eq(list(copied.rglob("__pycache__")), [])
    check.eq(list(copied.rglob("*.pyc")), [])


def test_lint_strict():
    run(["helm", "lint", "--strict", chart(), "-f", chart() + "/ci/lint-values.yaml"], test_env())


def test_package_excludes_tests_and_renders_the_same():
    env = test_env()
    directory = temp_dir(prefix="bootstrap package ")
    run(["helm", "package", chart(), "--destination", directory], env)
    archives = glob.glob(directory + "/*.tgz")
    check.eq(len(archives), 1)
    with tarfile.open(archives[0], "r:gz") as archive:
        contents = "\n".join(archive.getnames())
        packaged = {
            member.name.split("/files/nro-python/", 1)[1]: archive.extractfile(member).read()
            for member in archive.getmembers()
            if member.isfile() and "/files/nro-python/" in member.name
        }
        check.eq(packaged, python_files())
    lacks(contents, "/tests/")
    lacks(contents, "/ci/")

    # PostgreSQL readiness lives in the app image; Python tasks ship with the chart.
    lacks(contents, "/files/wait-postgres.sh")
    source = run(helm_args(), env).stdout
    check.eq(run(helm_args(chart_dir=archives[0]), env).stdout, source)
