# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0


"""Exercise dependency freeze coverage and changes using temporary source trees."""

import tempfile
import unittest
from pathlib import Path

import dependency_freeze as freeze


class DependencyFreezeTest(unittest.TestCase):
    def test_dependency_ecosystems(self):
        for relative in (
            "go.mod",
            "go.sum",
            "docs/package.json",
            "pnpm-lock.yaml",
            "MODULE.bazel",
            "MODULE.bazel.lock",
            "helm/MODULE.bazel",
            "helm/bazel/tools.lock.json",
            "helm/helmfile/locks/upstream.lock.json",
            ".rules-source/requirements_lock.txt",
            ".nvmrc",
            ".bazelversion",
            "third_party/java/maven_install.json",
            "third_party/embedded_postgres/repositories.bzl",
            "validation/images/debian_curl/apt/packages_noble_amd64.yaml",
            "new/nested/package.json",
            "new/custom.MODULE.bazel",
        ):
            with self.subTest(relative=relative):
                self.assertTrue(freeze.is_dependency_input(relative))

    def test_source_files_are_outside_scope(self):
        for path in (
            "sdk/example.go",
            "schema/157_pin_script_dependencies.sql",
        ):
            self.assertFalse(freeze.is_dependency_input(path))

    def test_changed_added_deleted_and_renamed_inputs(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            folder = root
            manifest = folder / "go.mod"
            manifest.write_text("module example.org/test\nrequire example.org/dep v1.0.0\n")
            original_path = "go.mod"
            original = freeze.snapshot(root, [original_path])
            self.assertEqual([], freeze.differences(original, freeze.snapshot(root, [original_path])))
            manifest.write_text("module example.org/test\nrequire example.org/dep v2.0.0\n")
            self.assertEqual(
                [f"changed: {original_path}"], freeze.differences(original, freeze.snapshot(root, [original_path]))
            )
            manifest.unlink()
            self.assertEqual(
                [f"removed: {original_path}"], freeze.differences(original, freeze.snapshot(root, [original_path]))
            )
            (folder / "package.json").write_text('{"dependencies": {"example": "1.0.0"}}')
            new_path = "package.json"
            self.assertEqual([f"added: {new_path}"], freeze.differences({}, freeze.snapshot(root, [new_path])))
            self.assertEqual(
                [f"removed: {original_path}", f"added: {new_path}"],
                freeze.differences(original, freeze.snapshot(root, [new_path])),
            )

    def test_symlink_cannot_substitute_dependency_input(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            folder = root
            (folder / "go.mod").symlink_to("missing")
            with self.assertRaisesRegex(ValueError, "symlink"):
                freeze.snapshot(root, ["go.mod"])


if __name__ == "__main__":
    unittest.main()
