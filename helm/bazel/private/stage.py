# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Materialize declared Bazel runfiles into a writable Helm working tree.

Helm test runners use these helpers to copy sources and chart archives, expose
selected tools on PATH, and isolate Helm settings from caller configuration.
Resolving inputs through the runfiles API also supports manifest-only runfiles.
"""

import os
from pathlib import Path
import shutil
import sys

from python.runfiles import runfiles


# Caller Helm and task settings that would leak host state into a staged run.
CALLER_SETTINGS = (
    "HELM_REPOSITORY_CONFIG",
    "HELM_REPOSITORY_CACHE",
    "HELM_CONTENT_CACHE",
    "HELM_REGISTRY_CONFIG",
    "HELM_PLUGINS",
    "NRO_STATE_ROOT",
)


class Stage:
    def __init__(self):
        self.runfiles = runfiles.Create()
        if self.runfiles is None:
            raise RuntimeError("Bazel runfiles are unavailable")

    def resolve(self, name):
        path = self.runfiles.Rlocation(name)
        if not path or not Path(path).exists():
            raise FileNotFoundError(f"runfile not found: {name}")
        return Path(path).resolve()

    def sources(self, destination, manifest):
        destination = Path(destination)
        destination.mkdir(parents=True, exist_ok=True)
        # Each manifest row is "<destination-relative path>\t<Bazel runfile name>".
        for line in self.resolve(manifest).read_text().splitlines():
            relative_path, runfile = line.split("\t", 1)
            # Keep every copy inside the writable staging root.
            if Path(relative_path).is_absolute() or ".." in Path(relative_path).parts:
                raise ValueError(f"invalid source destination: {relative_path}")
            source = self.resolve(runfile)
            target = destination / relative_path
            target.parent.mkdir(parents=True, exist_ok=True)
            if source.is_dir():
                shutil.copytree(source, target, dirs_exist_ok=True)
            else:
                shutil.copy2(source, target)

    def tools(self, destination, names):
        """Link the named executables into destination and prepend it to PATH."""
        destination = Path(destination)
        destination.mkdir(parents=True, exist_ok=True)
        for name, runfile in names.items():
            source = self.resolve(runfile)
            if not os.access(source, os.X_OK):
                raise ValueError(f"not an executable: {source}")
            (destination / name).symlink_to(source)
        (destination / "python3").symlink_to(sys.executable)
        os.environ["PATH"] = str(destination) + os.pathsep + os.environ.get("PATH", "")

    def charts(self, destination, archives):
        """Copy the chart archives under destination/content and return destination."""
        destination = Path(destination)
        for name in archives:
            archive = self.resolve(name)
            target = destination / "content" / archive.parent.name
            target.mkdir(parents=True, exist_ok=True)
            shutil.copy2(archive, target / archive.name)
        return destination


def isolate(home):
    home = Path(home)
    for variable in CALLER_SETTINGS:
        os.environ.pop(variable, None)
    os.environ.update(
        {
            "HOME": str(home),
            "HELM_CACHE_HOME": str(home / ".cache/helm"),
            "HELM_CONFIG_HOME": str(home / ".config/helm"),
            "HELM_DATA_HOME": str(home / ".local/share/helm"),
            "KUBECONFIG": "",
            "HELMFILE_UPGRADE_NOTICE_DISABLED": "true",
        }
    )
    (home / ".local/share/helm").mkdir(parents=True, exist_ok=True)
