# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Test the native schema-check task's stdin, output and exit-status protocol.

This unittest suite stages the sources and invokes the directory entrypoint with
a fake Helm, checking input preservation and temporary-chart cleanup offline.
"""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCHEMA = '{"type":"object","description":"literal \\u2603"}'
SETTINGS = '{\n  "label": "value with spaces",\n  "nested": {"enabled": true}\n}'
FINDING = "values don't meet the specifications of the schema: example finding\n"
HELM_ERROR = "Helm fixture could not load the chart\n"


def fake_helm():
    args = sys.argv[2:]
    directory = Path(args[2])
    trace = {
        "args": args,
        "schema": (directory / "values.schema.json").read_text(),
        "settings": Path(args[4]).read_text(),
    }
    Path(os.environ["SCHEMA_TRACE"]).write_text(json.dumps(trace))
    # Successful rendered manifests remain internal to schema validation.
    print("kind: ConfigMap")
    outcome = os.environ.get("SCHEMA_OUTCOME", "valid")
    if outcome == "findings":
        sys.stderr.write(FINDING)
        return 1
    if outcome == "broken":
        sys.stderr.write(HELM_ERROR)
        return 7
    return 0


class SchemaCheckTest(unittest.TestCase):
    def setUp(self):
        # Imported here: this file also runs as the fake Helm, without Bazel's import path.
        from bazel.private.stage import Stage

        temporary = tempfile.TemporaryDirectory(prefix="schema protocol ")
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        self.root = self.directory / "source"
        Stage().sources(self.root, os.environ["NRO_SOURCES"])
        self.trace = self.directory / "trace.json"
        fake = self.directory / "selected helm"
        source = str(Path(__file__).resolve())
        fake.write_text(
            "#!/usr/bin/env python3\nimport runpy, sys\n"
            f"sys.argv = [{source!r}, 'selected helm'] + sys.argv[1:]\n"
            f"runpy.run_path({source!r}, run_name='__main__')\n"
        )
        fake.chmod(0o755)
        binary = self.directory / "bin"
        binary.mkdir()
        (binary / "python3").symlink_to(sys.executable)
        self.env = {
            "PATH": str(binary) + os.pathsep + os.defpath,
            "HOME": str(self.directory),
            "TMPDIR": str(self.directory),
            "SCHEMA_TRACE": str(self.trace),
            "HELMFILE_HELM_BINARY": str(fake),
        }

    def invoke(self, stdin=SCHEMA + "\n" + SETTINGS, args=()):
        result = subprocess.run(
            [sys.executable, "-I", str(self.root / "scripts"), "extension-schema-check", *args],
            input=stdin,
            env=self.env,
            capture_output=True,
            text=True,
            timeout=10,
        )
        if self.trace.exists():
            trace = json.loads(self.trace.read_text())
            self.assertFalse(Path(trace["args"][2]).exists(), "temporary chart survived the helper process")
        return result.returncode, result.stdout, result.stderr

    def test_selected_helm_receives_schema_and_multiline_settings(self):
        self.assertEqual(self.invoke(), (0, "", ""))
        trace = json.loads(self.trace.read_text())
        directory = trace["args"][2]
        self.assertEqual(
            trace["args"], ["template", "extension-state", directory, "--values", directory + "/values.json"]
        )
        self.assertEqual(trace["schema"], SCHEMA + "\n")
        self.assertEqual(trace["settings"], SETTINGS + "\n")

    def test_long_interpreter_path_with_spaces(self):
        # Pad from the base length so the alias exceeds 256 bytes even under a short TMPDIR.
        # Split the padding so neither component nears the 255-byte name limit.
        padding = max(160, 260 - len(os.fsencode(self.directory)))
        first = "python path with spaces " + "x" * (padding // 2)
        binary = self.directory / first / ("nested " + "y" * (padding - padding // 2))
        binary.mkdir(parents=True)
        interpreter = binary / "python3"
        interpreter.symlink_to(sys.executable)
        self.assertGreater(len(os.fsencode(interpreter)), 256)
        # Re-execution makes sys.executable the long alias when the child creates
        # its fake Helm. A direct interpreter shebang fails for this path.
        result = subprocess.run(
            [
                str(interpreter),
                __file__,
                "SchemaCheckTest.test_selected_helm_receives_schema_and_multiline_settings",
            ],
            env=os.environ | {"PYTHONPATH": os.pathsep.join(sys.path)},
            capture_output=True,
            text=True,
            timeout=20,
        )
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_schema_findings_are_returned_on_stdout_with_success_status(self):
        self.env["SCHEMA_OUTCOME"] = "findings"
        self.assertEqual(self.invoke(), (0, FINDING, ""))

    def test_unexpected_helm_failure_is_reported_on_stderr(self):
        self.env["SCHEMA_OUTCOME"] = "broken"
        self.assertEqual(self.invoke(), (3, "", HELM_ERROR))

    def test_incomplete_input_and_extra_arguments_fail_before_helm(self):
        for stdin, args in [
            ("", ()),
            ("\n{}", ()),
            ("{}", ()),
            ("{}\n", ()),
            ("{}\n\n", ()),
            ("{}\n\n\n", ()),
            (SCHEMA + "\n" + SETTINGS, ("extra",)),
        ]:
            with self.subTest(stdin=stdin, args=args):
                status, stdout, stderr = self.invoke(stdin, args)
                self.assertEqual((status, stdout), (2, ""))
                self.assertIn("expects the schema JSON on stdin line 1 and the settings JSON after it", stderr)
                self.assertFalse(self.trace.exists(), "invalid input reached Helm")

    def test_settings_trailing_newlines_follow_original_input_protocol(self):
        for settings, expected in [(SETTINGS + "\n\n\n", SETTINGS + "\n"), (" \n\n", " \n")]:
            with self.subTest(settings=settings):
                self.assertEqual(self.invoke(SCHEMA + "\n" + settings), (0, "", ""))
                self.assertEqual(json.loads(self.trace.read_text())["settings"], expected)

    def test_missing_selected_helm_is_an_input_error(self):
        self.env["HELMFILE_HELM_BINARY"] += " absent"
        status, stdout, stderr = self.invoke()
        self.assertEqual((status, stdout), (2, ""))
        self.assertIn("is required to validate a state schema", stderr)
        self.assertFalse(self.trace.exists())


if __name__ == "__main__":
    if sys.argv[1:2] == ["selected helm"]:
        raise SystemExit(fake_helm())
    unittest.main()
