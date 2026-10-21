# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Catch lost executable payloads when generic image packaging changes."""

import sys
import tarfile
import unittest


ARCHIVES = sys.argv[1:]
sys.argv[1:] = []


def executable_contents(path):
    with tarfile.open(path) as archive:
        return [
            (member.name.removeprefix("./"), archive.extractfile(member).read())
            for member in archive.getmembers()
            if member.isfile() and member.name.removeprefix("./") != "DATA_BINARIES.txt"
        ]


class DataBinariesTest(unittest.TestCase):
    def test_collects_transitive_executables_once_and_ignores_other_data(self):
        self.assertCountEqual(
            executable_contents(ARCHIVES[0]),
            [("bin/direct", b"direct\n"), ("bin/dependency", b"dependency\n"), ("bin/embedded", b"embedded\n")],
        )

    def test_respects_custom_package_directory(self):
        self.assertEqual(executable_contents(ARCHIVES[1]), [("custom/tools/direct", b"direct\n")])

    def test_empty_executable_set_produces_empty_archive(self):
        with tarfile.open(ARCHIVES[2]) as archive:
            self.assertEqual(archive.getmembers(), [])


if __name__ == "__main__":
    unittest.main()
