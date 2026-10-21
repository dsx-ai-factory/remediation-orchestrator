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

"""Materialize generated Go sources and embed inputs before CodeQL tracing.

Run from a disposable repository checkout. Arguments are the Bazel executable
and optional build flags, shared by build and cquery. BuildBuddy credentials
come from BUILDBUDDY_ORG_API_KEY. Cached generation is safe: CodeQL subsequently
extracts these files through the Go toolchain, not Bazel.
"""

import ast
import contextlib
import json
import os
import pathlib
import re
import shlex
import shutil
import subprocess
import sys
import tempfile


@contextlib.contextmanager
def authenticated_bazel(executable):
    key = os.environ.get("BUILDBUDDY_ORG_API_KEY")
    if not key:
        raise ValueError("BUILDBUDDY_ORG_API_KEY is not configured")
    if any(character in key for character in "\r\n\0"):
        raise ValueError("BUILDBUDDY_ORG_API_KEY must be a single-line value")
    # NamedTemporaryFile is owner-only (0600) and removed on success or failure.
    # Keep credentials out of process arguments and CalledProcessError output.
    with tempfile.NamedTemporaryFile(
        mode="w",
        prefix="codeql-bazel-auth-",
        suffix=".bazelrc",
        dir=os.environ.get("RUNNER_TEMP") or os.environ.get("TEST_TMPDIR"),
    ) as config:
        config.write("build " + shlex.quote("--remote_header=x-buildbuddy-api-key=" + key) + "\n")
        config.flush()
        yield [executable, "--bazelrc=" + config.name]


def patched_modules(module_file):
    # MODULE.bazel uses Python-compatible call syntax. Parse its declarations;
    # never evaluate Starlark or execute expressions from the repository.
    tree = ast.parse(module_file.read_text())
    extensions = set()
    for node in tree.body:
        if (
            isinstance(node, ast.Assign)
            and isinstance(node.value, ast.Call)
            and isinstance(node.value.func, ast.Name)
            and node.value.func.id == "use_extension"
            and len(node.value.args) >= 2
            and isinstance(node.value.args[1], ast.Constant)
            and node.value.args[1].value == "go_deps"
        ):
            extensions.update(target.id for target in node.targets if isinstance(target, ast.Name))
    paths = set()
    for node in ast.walk(tree):
        if (
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute)
            and node.func.attr == "module_override"
            and isinstance(node.func.value, ast.Name)
            and node.func.value.id in extensions
        ):
            keywords = {keyword.arg: keyword.value for keyword in node.keywords}
            if "patches" in keywords:
                path = ast.literal_eval(keywords["path"])
                if not isinstance(path, str):
                    raise ValueError("Go module override path must be a string")
                paths.add(path)
    return sorted(paths)


def prepare(bazel, build_flags):
    root = pathlib.Path.cwd()
    workspace = root / "go.work"
    if workspace.exists():
        raise ValueError("Refusing to overwrite an existing go.work")
    go_mod = (root / "go.mod").read_text()
    match = re.search(r"^module\s+(\S+)", go_mod, re.MULTILINE)
    if match is None:
        raise ValueError("go.mod has no module directive")
    module = match.group(1)
    version = re.search(r"^go\s+(\S+)", go_mod, re.MULTILINE)
    if version is None:
        raise ValueError("go.mod has no Go version directive")

    def capture(*args):
        return subprocess.check_output([*bazel, *args], text=True).splitlines()

    def generate(query, group):
        targets = capture("query", query)
        if not targets:
            return []
        subprocess.run(
            [*bazel, "build", *build_flags, "--output_groups=" + group, *targets],
            check=True,
        )
        outputs = capture(
            "cquery",
            *build_flags,
            "--output=files",
            "--output_groups=" + group,
            "set(" + " ".join(targets) + ")",
        )
        if not outputs:
            raise ValueError("Bazel targets produced no " + group + " files")
        return outputs

    proto_outputs = generate('kind("go_proto_library", //...)', "go_generated_srcs")
    embed_outputs = generate(
        'let inputs = labels(embedsrcs, kind("go_(library|binary)", //...)) '
        'in $inputs except kind("source file", $inputs)',
        "default",
    )
    (execution_root,) = capture("info", "execution_root")

    # Reuse Bazel's already-patched module sources. The unpatched go.mod
    # releases can have a different API even when their version is identical.
    overrides = []
    modules = patched_modules(root / "MODULE.bazel")
    if modules:
        mapping = json.loads("\n".join(capture("mod", "dump_repo_mapping", "")))
        (output_base,) = capture("info", "output_base")
        staging = pathlib.Path(
            tempfile.mkdtemp(
                prefix="codeql-go-deps-", dir=os.environ.get("RUNNER_TEMP") or os.environ.get("TEST_TMPDIR")
            )
        )
        for path in modules:
            domain, *parts = path.split("/")
            repo = re.sub(r"[^a-z0-9]", "_", "_".join(domain.split(".")[::-1] + parts).lower())
            sdk = pathlib.Path(output_base) / "external" / mapping[repo]
            if not (sdk / "go.mod").is_file():
                subprocess.run([*bazel, "fetch", "--repo=@" + repo], check=True)
            if not (sdk / "go.mod").is_file():
                raise ValueError("Patched Go dependency has no go.mod: " + path)
            # Repositories can be symlinked from Bazel's shared repository
            # cache. Stage outside the checkout so dependency code remains
            # distinct from first-party sources, without depending on cache
            # lifetime or changing Bazel's immutable files.
            staged = staging / repo
            shutil.copytree(sdk, staged)
            overrides.append(f"\t{path} => {json.dumps(str(staged.resolve()))}\n")

    # rules_go puts generated files below <target>_/<importpath>/. Preserve
    # their module-relative package paths when copying them into the checkout.
    copies = {}
    for output in proto_outputs + embed_outputs:
        if output in proto_outputs:
            _, found, relative = output.partition("/" + module + "/")
            if not found or not relative.endswith(".go"):
                raise ValueError("Generated source is outside the Go module: " + output)
        else:
            if not output.startswith("bazel-out/"):
                continue  # Checked-in embed inputs are already in the checkout.
            generated = re.fullmatch(r"bazel-out/[^/]+/bin/(.+)", output)
            if generated is None:
                raise ValueError("Unexpected generated embed path: " + output)
            relative = generated.group(1)
        destination = root / relative
        if not destination.resolve().is_relative_to(root):
            raise ValueError("Generated input is outside the checkout: " + output)
        if destination.exists() or destination in copies:
            raise ValueError("Refusing to overwrite source: " + relative)
        source = pathlib.Path(execution_root) / output
        if not source.is_file():
            raise ValueError("Generated input was not downloaded: " + output)
        copies[destination] = source

    for destination, source in copies.items():
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, destination)
        print("Prepared " + destination.relative_to(root).as_posix())
    workspace.write_text(f"go {version.group(1)}\n\nuse .\n\nreplace (\n" + "".join(overrides) + ")\n")
    print(f"Prepared go.work with {len(overrides)} Bazel-patched dependencies")


if __name__ == "__main__":
    try:
        with authenticated_bazel(sys.argv[1]) as bazel:
            prepare(bazel, sys.argv[2:])
    except (IndexError, KeyError, OSError, SyntaxError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit("Cannot prepare CodeQL Go sources: " + str(error))
