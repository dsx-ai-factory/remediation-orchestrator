# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import hashlib
import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import bazel_apt_cache
from bazel_apt_cache import prepare_archive, warm_archive


class PrepareArchiveTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.cache = self.root / "cache"
        self.cache.mkdir()
        self.cas = self.cache / "content_addressable" / "sha256"
        self.package = b"pinned package"
        self.digest = self.add_entry(self.package)
        self.entry = self.cas / self.digest
        (self.entry / "id-reference").touch()
        self.lock = self.root / "packages.lock.json"
        self.write_lock(self.digest)

    def add_entry(self, content):
        digest = hashlib.sha256(content).hexdigest()
        entry = self.cas / digest
        entry.mkdir(parents=True)
        (entry / "file").write_bytes(content)
        return digest

    def write_lock(self, *digests):
        self.lock.write_text(
            json.dumps({"packages": [{"sha256": digest} for digest in digests]}),
            encoding="utf-8",
        )

    def test_leaves_only_pinned_entries_and_their_metadata(self):
        self.write_lock(self.digest, self.digest)
        unrelated = self.cas / ("0" * 64)
        unrelated.mkdir()
        other_hash_type = self.cas.parent / "sha512"
        other_hash_type.mkdir()

        self.assertEqual(prepare_archive(self.cache, [self.lock]), [])

        self.assertEqual(list(self.cas.iterdir()), [self.entry])
        self.assertEqual((self.entry / "file").read_bytes(), self.package)
        self.assertTrue((self.entry / "id-reference").is_file())
        self.assertFalse(other_hash_type.exists())

    def test_reports_missing_pin_and_keeps_present_entries(self):
        new_digest = "0" * 64
        self.write_lock(self.digest, new_digest)

        self.assertEqual(prepare_archive(self.cache, [self.lock]), [new_digest])

        self.assertEqual(list(self.cas.iterdir()), [self.entry])

    def test_drops_and_reports_corrupt_package(self):
        other = self.add_entry(b"other package")
        self.write_lock(self.digest, other)
        (self.entry / "file").write_bytes(b"corrupt package")

        self.assertEqual(prepare_archive(self.cache, [self.lock]), [self.digest])

        self.assertEqual(list(self.cas.iterdir()), [self.cas / other])

    def test_rejects_cache_without_pinned_entries(self):
        self.write_lock("0" * 64)

        with self.assertRaisesRegex(ValueError, "No verified APT downloads"):
            prepare_archive(self.cache, [self.lock])

        self.assertTrue(self.entry.is_dir())

    def test_rejects_invalid_digest(self):
        self.write_lock(self.digest, "not-a-digest")

        with self.assertRaisesRegex(ValueError, "not-a-digest"):
            prepare_archive(self.cache, [self.lock])

    def test_rejects_empty_inventory(self):
        self.write_lock()

        with self.assertRaisesRegex(ValueError, "No locked APT packages"):
            prepare_archive(self.cache, [self.lock])


class WarmArchiveTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.cache = self.root / "cache"
        self.cas = self.cache / "content_addressable" / "sha256"
        self.lock_dir = self.root / "apt"
        self.lock_dir.mkdir()
        self.present = self.add_entry(b"present package")
        lock_dirs = mock.patch.object(bazel_apt_cache, "APT_LOCK_DIRS", (self.lock_dir,))
        lock_dirs.start()
        self.addCleanup(lock_dirs.stop)

    def add_entry(self, content):
        digest = hashlib.sha256(content).hexdigest()
        entry = self.cas / digest
        entry.mkdir(parents=True)
        (entry / "file").write_bytes(content)
        return digest

    def write_lock(self, *digests):
        (self.lock_dir / "packages_test.lock.json").write_text(
            json.dumps(
                {"packages": [{"sha256": digest, "urls": [f"https://example.test/{digest}.deb"]} for digest in digests]}
            ),
            encoding="utf-8",
        )

    def warm(self, returncode):
        result = subprocess.CompletedProcess([], returncode)
        with mock.patch.object(bazel_apt_cache.subprocess, "run", return_value=result) as run:
            complete = warm_archive(Path("bazel"), self.cache, self.root / "scratch")
        return complete, run

    def test_keeps_going_on_every_platform_and_reports_complete(self):
        self.write_lock(self.present)

        complete, run = self.warm(0)

        self.assertTrue(complete)
        self.assertEqual(run.call_count, len(bazel_apt_cache.PLATFORMS))
        for call in run.call_args_list:
            self.assertIn("--keep_going", call.args[0])

    def test_reports_incomplete_when_a_download_is_missing(self):
        self.write_lock(self.present, "0" * 64)

        complete, run = self.warm(0)

        self.assertFalse(complete)
        self.assertEqual(run.call_count, len(bazel_apt_cache.PLATFORMS))
        self.assertTrue((self.cas / self.present / "file").is_file())

    def test_reports_incomplete_when_bazel_fails(self):
        self.write_lock(self.present)

        complete, _ = self.warm(1)

        self.assertFalse(complete)


if __name__ == "__main__":
    unittest.main()
