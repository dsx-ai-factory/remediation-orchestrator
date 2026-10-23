# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Test runtime parsing, credential handling and safe CLI diagnostics in isolation.

This unittest suite checks helper and dispatcher boundaries with mocked commands;
end-to-end task scenarios live under tests/.
"""

import base64
from contextlib import redirect_stderr
import io
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from nro_helm import cli, gates, temporal
from nro_helm.cli import TaskError

TEMPORAL_ENV = {
    "TEMPORAL_ADDRESS": "temporal:7233",
    "TEMPORAL_NAMESPACE": "nro",
    "COMMAND_TIMEOUT": "20s",
}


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

    def test_typed_json_rejects_ambiguous_documents(self):
        for data in (
            b"{} {}",
            b"[]",
            b"null",
            b'{"customAttributes":null}',
            b'{"customAttributes":{"Hostname":2}}',
            b'{"systemAttributes":[]}',
        ):
            with self.subTest(data=data):
                with self.assertRaises(TaskError):
                    temporal.attributes_document(data)
        self.assertEqual(temporal.attributes_document(b'{"systemAttributes":{}}'), {"systemAttributes": {}})
        self.assertEqual(temporal.attributes_document(b'{"storageSchema":{}}'), {"storageSchema": {}})
        for data in (b"{}", b"null", b"[{}]", b'[{"namespaceInfo":{"name":2}}]'):
            with self.subTest(data=data):
                with self.assertRaises(TaskError):
                    temporal.namespace_names(data)
        self.assertEqual(temporal.namespace_names(b'[{"namespaceInfo":{"name":"nro"}}]'), ["nro"])
        self.assertTrue(temporal.namespace_valid(b'{"namespaceInfo":{"name":"nro","state":"Registered"}}', "nro"))
        self.assertFalse(temporal.namespace_valid(b'{"namespaceInfo":{"name":"other","state":"Registered"}}', "nro"))
        self.assertFalse(temporal.namespace_valid(b'{"namespaceInfo":{"name":"nro","state":"Deleted"}}', "nro"))
        self.assertFalse(temporal.namespace_valid(b"{", "nro"))
        self.assertFalse(temporal.namespace_valid(b"{} {}", "nro"))

    def test_cli_names_missing_environment_setting_without_values(self):
        for error, diagnostic in (
            (KeyError("READINESS_TIMEOUT_SECONDS"), "missing required setting READINESS_TIMEOUT_SECONDS"),
            (ValueError("sensitive-value"), "contains an invalid value"),
        ):
            stderr = io.StringIO()
            with (
                self.subTest(error=type(error)),
                patch.object(sys, "argv", ["nro_helm", "wait-temporal"]),
                patch.object(temporal, "wait", side_effect=error),
                patch.object(cli.signal, "signal"),
                redirect_stderr(stderr),
            ):
                self.assertEqual(cli.main(), 1)
            self.assertIn(diagnostic, stderr.getvalue())
            self.assertNotIn("sensitive-value", stderr.getvalue())

    def test_cli_usage_lists_both_entry_points_and_tasks(self):
        stderr = io.StringIO()
        with patch.object(sys, "argv", ["nro_helm"]), patch.object(cli.signal, "signal"), redirect_stderr(stderr):
            self.assertEqual(cli.main(), 2)
        usage = stderr.getvalue()
        self.assertNotIn("wait-postgres", usage)
        self.assertIn("python3 -I ../scripts TASK", usage)
        self.assertIn("python3 -I -B /opt/nro-python TASK", usage)
        for task in (
            "extension-schema-check",
            "wait-for-cnpg-operator",
            "wait-for-postgresql",
            "wait-temporal",
            "temporal-prerequisites",
        ):
            self.assertIn(task, usage)

    def test_temporal_supervision_has_grace_and_obeys_overall_deadline(self):
        env = TEMPORAL_ENV | {"AUTH_MODE": "none"}
        timeout = subprocess.CompletedProcess([], 124, b"", b"private helper output")
        with (
            patch.dict(os.environ, env),
            patch.object(temporal, "run", return_value=timeout) as run,
            patch.object(temporal.time, "monotonic", return_value=1000),
        ):
            result = temporal.command(["operator", "namespace", "describe"], errors=False)
            self.assertEqual(run.call_args.kwargs["deadline"], 1022)
            self.assertIn(b"supervision deadline", result.stderr)
            self.assertNotIn(b"private helper output", result.stderr)
            temporal.command(["operator", "namespace", "describe"], deadline=1003, errors=False)
            self.assertEqual(run.call_args.kwargs["deadline"], 1003)

    def test_temporal_auth_never_places_api_key_in_arguments(self):
        env = TEMPORAL_ENV | {"AUTH_MODE": "apiKey", "TEMPORAL_API_KEY": "sensitive-key"}
        with patch.dict(os.environ, env):
            argv = temporal.cli_arguments(["operator", "namespace", "describe"])
        self.assertIn("--tls", argv)
        self.assertNotIn("sensitive-key", argv)
        self.assertIn("--disable-config-file", argv)
        self.assertNotIn("--api-key", argv)


if __name__ == "__main__":
    unittest.main()
