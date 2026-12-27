# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import os
import runpy
import subprocess
import tempfile
import unittest
from pathlib import Path

CATALOG_REFERENCE = runpy.run_path(str(Path(__file__).with_name("release.py")))["catalog_reference"]


class CatalogPromotion(unittest.TestCase):
    def test_catalog_types_and_publication_retries(self):
        for kind in ("missing", "directory", "symlink", "file", "executable"):
            for retry in (False, True):
                with self.subTest(kind=kind, retry=retry), tempfile.TemporaryDirectory() as temporary:
                    previous = Path.cwd()
                    os.chdir(temporary)
                    self.addCleanup(os.chdir, previous)

                    def git(*args):
                        return subprocess.check_output(["git", *args], text=True).strip()

                    git("init", "-q")
                    git("config", "user.name", "Test")
                    git("config", "user.email", "test@example.org")
                    git("config", "commit.gpgsign", "false")
                    catalog = Path("MODULES.md")
                    if kind == "directory":
                        catalog.mkdir()
                        (catalog / "index.md").write_text("# Catalog\n")
                    elif kind == "symlink":
                        catalog.symlink_to("missing-target.md")
                    elif kind in {"file", "executable"}:
                        catalog.write_text("# Catalog\n")
                        if kind == "executable":
                            catalog.chmod(0o755)
                    git("add", ".")
                    git("commit", "--allow-empty", "-qm", "candidate")
                    sha = git("rev-parse", "HEAD")
                    if kind == "directory":
                        (catalog / "index.md").unlink()
                        catalog.rmdir()
                    elif catalog.exists() or catalog.is_symlink():
                        catalog.unlink()
                    catalog.write_text("# Current catalog\n")
                    git("add", ".")
                    git("commit", "-qm", "trusted helper revision")
                    helper_sha = git("rev-parse", "HEAD")
                    if kind not in {"file", "executable"} and not retry:
                        with self.assertRaisesRegex(ValueError, "regular MODULES.md"):
                            CATALOG_REFERENCE(sha, retry)
                    else:
                        result = CATALOG_REFERENCE(sha, retry)
                        self.assertEqual(result, sha if kind in {"file", "executable"} else helper_sha)
                    os.chdir(previous)


if __name__ == "__main__":
    unittest.main()
