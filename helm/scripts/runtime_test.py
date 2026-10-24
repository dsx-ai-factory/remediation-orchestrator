# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Test runtime parsing, credential handling and safe CLI diagnostics in isolation.

This unittest suite checks helper and dispatcher boundaries with mocked commands;
end-to-end task scenarios live under tests/.
"""

import base64
from contextlib import redirect_stderr
import io
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from nro_helm import cli, gates
from nro_helm.cli import TaskError


class RuntimeTest(unittest.TestCase):
    def test_isolated_directory_entry_can_import_sibling_package(self):
        # Bazel pins this interpreter to Python 3.12, matching the native minimum.
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "__main__.py").write_text("import sibling;print(sibling.value)\n")
            (root / "sibling.py").write_text("value = 'directory-entry'\n")
            result = subprocess.run([sys.executable, "-I", directory], capture_output=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, b"directory-entry\n")

    def test_conninfo_and_password_are_separate(self):
        self.assertEqual(gates.conninfo_quote("space ' \\ end"), "'space \\' \\\\ end'")
        self.assertEqual(gates.password_input(b"quote'\\$literal"), b"quote'\\$literal\n")
        for password in (b"", b"a\nb", b"a\rb", b"a\0b"):
            with self.subTest(password=password):
                with self.assertRaises(TaskError):
                    gates.password_input(password)
        with self.assertRaises(TaskError):
            gates.conninfo_quote("nul\0")

    def test_primary_lookup_timeout_preserves_previous_sql_failure(self):
        secret = b"\n".join(base64.b64encode(value) for value in (b"postgres://db/nro", b"owner", b"password")) + b"\n"
        for status, diagnostic in (
            (1, "authenticated SELECT 1 failed or returned an unexpected result"),
            (124, "authenticated SELECT 1 command did not finish before the deadline"),
        ):
            responses = [
                subprocess.CompletedProcess([], 0, b"", b""),  # Cluster Ready.
                subprocess.CompletedProcess([], 0, secret, b""),  # Secret read.
                subprocess.CompletedProcess([], 0, b"db-1", b""),  # First primary lookup.
                subprocess.CompletedProcess([], status, b"", b"untrusted SQL error"),  # SQL check fails.
                subprocess.CompletedProcess([], 124, b"", b""),  # Second primary lookup times out.
            ]
            # Clock reads: deadline start, then three loop checks; the last reaches the deadline.
            with (
                self.subTest(status=status),
                patch.object(gates, "run", side_effect=responses) as run,
                patch.object(gates, "pause"),
                patch.object(gates.time, "monotonic", side_effect=[0, 0, 9, 10]),
                self.assertRaises(TaskError) as caught,
            ):
                gates.postgresql(["ns", "db", "app", "nro", "owner", "10"])
            message = str(caught.exception)
            self.assertEqual(run.call_count, 5)
            self.assertIn("run in pod db-1", message)
            self.assertIn(f"last error: {diagnostic}", message)
            self.assertNotIn("records no status.currentPrimary", message)
            self.assertNotIn("untrusted SQL error", message)

    def cli_run(self, *argv):
        stderr = io.StringIO()
        with (
            patch.object(sys, "argv", ["nro_helm", *argv]),
            patch.object(cli.signal, "signal"),
            redirect_stderr(stderr),
        ):
            return cli.main(), stderr.getvalue()

    def test_cli_rejects_missing_and_unknown_tasks(self):
        for argv in ((), ("wait-postgres",), ("no-such-task",)):
            with self.subTest(argv=argv):
                status, stderr = self.cli_run(*argv)
                self.assertEqual(status, 2)
                self.assertIn("tasks: extension-schema-check, wait-for-cnpg-operator, wait-for-postgresql\n", stderr)


if __name__ == "__main__":
    unittest.main()
