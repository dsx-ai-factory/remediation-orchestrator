# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import dev_setup


class DevSetupTest(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        self.destination = self.root / "new checkout"
        self.key = self.root / ".ssh" / "nro_signing"
        self.global_config = self.root / ".gitconfig"
        self.global_config.write_text("existing global configuration\n")
        self.version = "git version 2.43.0"
        self.emails = "other@example.com\nyou@example.com\n"
        self.registered_keys = ""
        self.auth_status = {"hosts": {}}
        self.fail_at = None
        self.calls = []
        self.stdout = io.StringIO()
        self.stderr = io.StringIO()
        self.stack = contextlib.ExitStack()
        self.addCleanup(self.stack.close)
        self.stack.enter_context(
            patch.dict(os.environ, {"HOME": str(self.root), "GH_HOST": "another.example.com"}, clear=True)
        )
        self.stack.enter_context(contextlib.redirect_stdout(self.stdout))
        self.stack.enter_context(contextlib.redirect_stderr(self.stderr))
        self.which = self.stack.enter_context(patch.object(dev_setup.shutil, "which", return_value="/mock/tool"))
        self.process = self.stack.enter_context(patch.object(dev_setup.subprocess, "run", side_effect=self.execute))

    def tearDown(self):
        self.assertEqual(self.global_config.read_text(), "existing global configuration\n")
        self.assertEqual(os.environ["GH_HOST"], "another.example.com")

    def execute(self, command, **kwargs):
        self.calls.append(command)
        if len(self.calls) == self.fail_at:
            raise subprocess.CalledProcessError(42, command)
        output = ""
        if command == ["git", "version"]:
            output = self.version
        elif command[:3] == ["gh", "auth", "status"]:
            output = json.dumps(self.auth_status)
        elif command[:2] == ["gh", "api"]:
            output = {
                "user": "developer\n",
                "user/emails": self.emails,
                "user/ssh_signing_keys": self.registered_keys,
            }[command[4]]
        elif command[0] == "ssh-keygen":
            key = Path(command[-1])
            key.write_text("private key fixture")
            Path(f"{key}.pub").write_text("ssh-ed25519 public-key-fixture local-comment\n")
        elif command[0] == "git" and "clone" in command:
            Path(command[-1]).mkdir()
        return subprocess.CompletedProcess(command, 0, stdout=output)

    def invoke(self, *extra):
        return dev_setup.main([str(self.destination), "--name", "Your Name", "--email", "you@example.com", *extra])

    def existing_key(self):
        self.key.parent.mkdir(parents=True, exist_ok=True)
        self.key.write_text("existing private key")
        Path(f"{self.key}.pub").write_text("ssh-ed25519 public-key-fixture local-comment\n")

    def test_fresh_setup(self):
        original_cwd = Path.cwd()
        self.assertEqual(self.invoke(), 0)
        self.assertEqual(Path.cwd(), original_cwd)
        self.assertIn(["gh", "repo", "fork", dev_setup.REPOSITORY, "--clone=false"], self.calls)
        self.assertIn(
            [
                "git",
                "-c",
                "credential.https://github.com.helper=",
                "-c",
                "credential.https://github.com.helper=!gh auth git-credential",
                "clone",
                "https://github.com/developer/remediation-orchestrator.git",
                str(self.destination),
            ],
            self.calls,
        )
        self.assertIn(
            ["git", "remote", "add", "upstream", f"https://github.com/{dev_setup.REPOSITORY}.git"], self.calls
        )
        self.assertIn(["gh", "repo", "set-default", dev_setup.REPOSITORY], self.calls)
        self.assertIn(
            ["gh", "ssh-key", "add", f"{self.key}.pub", "--type", "signing", "--title", "NRO commit signing"],
            self.calls,
        )
        self.assertIn(["ssh-keygen", "-t", "ed25519", "-C", "you@example.com", "-f", str(self.key)], self.calls)
        settings = {
            call[3]: call[4] for call in self.calls if call[:2] == ["git", "config"] and not call[3].startswith("--")
        }
        self.assertEqual(
            settings,
            {
                "user.name": "Your Name",
                "user.email": "you@example.com",
                "gpg.format": "ssh",
                "user.signingkey": str(self.key),
                "commit.gpgsign": "true",
                "push.default": "current",
                "alias.ci": "commit -s",
                "alias.ca": "commit --amend -s",
            },
        )
        self.assertEqual(
            self.calls[-3:],
            [
                ["git", "fetch", "upstream"],
                ["git", "switch", "-c", "my-change", "upstream/main"],
                ["bazelisk", "build", "//cmd/maestro"],
            ],
        )
        cloned = False
        for invocation in self.process.call_args_list:
            command = invocation.args[0]
            options = invocation.kwargs
            self.assertTrue(options["check"])
            self.assertTrue(options["text"])
            expected_env = {"HOME": str(self.root), "GH_HOST": "github.com"}
            if command[:3] == ["gh", "auth", "login"]:
                expected_env["GH_PROMPT_DISABLED"] = "1"
            self.assertEqual(options["env"], expected_env)
            self.assertNotIn("shell", options)
            self.assertNotIn("stdin", options)
            self.assertNotIn("stderr", options)
            capture = (
                command == ["git", "version"] or command[:2] == ["gh", "api"] or command[:3] == ["gh", "auth", "status"]
            )
            self.assertEqual(options["stdout"], subprocess.PIPE if capture else None)
            self.assertEqual(options["cwd"], self.destination if cloned else None)
            if command[:2] == ["git", "config"]:
                self.assertEqual(command[2], "--local")
            if command[0] == "git" and "clone" in command:
                cloned = True
        self.assertIn(f"Ready: {self.destination}", self.stdout.getvalue())
        login = next(c for c in self.calls if c[:3] == ["gh", "auth", "login"])
        self.assertIn("workflow", login[-1].split(","))
        self.assertNotIn("--git-protocol", login)
        self.assertIn(["gh", "auth", "setup-git", "--hostname", "github.com"], self.calls)
        self.assertIn(
            ["git", "config", "--local", "--replace-all", "credential.https://github.com.helper", ""], self.calls
        )
        self.assertIn(
            ["git", "config", "--local", "--add", "credential.https://github.com.helper", "!gh auth git-credential"],
            self.calls,
        )

    def existing_account(self, scopes, state="success", protocol="ssh"):
        self.auth_status = {
            "hosts": {
                "github.com": [
                    {
                        "state": state,
                        "active": True,
                        "login": "developer",
                        "scopes": scopes,
                        "gitProtocol": protocol,
                    }
                ]
            }
        }

    def test_existing_account_adds_scopes_without_login_or_protocol_change(self):
        self.existing_account("repo, read:org, gist, admin:org, delete_repo")
        self.assertEqual(self.invoke(), 0)
        refresh = next(c for c in self.calls if c[:3] == ["gh", "auth", "refresh"])
        self.assertEqual(
            set(refresh[-1].split(",")),
            {
                "repo",
                "read:org",
                "gist",
                "admin:org",
                "delete_repo",
                "workflow",
                "admin:ssh_signing_key",
                "user:email",
            },
        )
        self.assertFalse(any(c[:3] in (["gh", "auth", "login"], ["gh", "auth", "switch"]) for c in self.calls))
        self.assertFalse(any("--git-protocol" in c or c[:2] == ["gh", "config"] for c in self.calls))
        invocation = next(c for c in self.process.call_args_list if c.args[0] == refresh)
        self.assertEqual(invocation.kwargs["env"]["GH_PROMPT_DISABLED"], "1")

    def test_existing_account_with_required_scopes_skips_auth_changes(self):
        self.existing_account("repo, read:org, gist, workflow, user:email, admin:ssh_signing_key")
        self.assertEqual(self.invoke(), 0)
        auth_commands = [c[2] for c in self.calls if c[:2] == ["gh", "auth"]]
        self.assertEqual(auth_commands, ["status", "setup-git"])

    def test_broader_scopes_do_not_trigger_refresh(self):
        self.existing_account("repo, admin:org, workflow, user, admin:ssh_signing_key")
        self.assertEqual(self.invoke(), 0)
        self.assertFalse(any(c[:3] == ["gh", "auth", "refresh"] for c in self.calls))

    def test_unhealthy_authentication_does_not_trigger_login(self):
        for state in ("error", "timeout", "refresh_expired"):
            with self.subTest(state=state):
                self.calls.clear()
                self.existing_account("repo", state=state)
                self.assertEqual(self.invoke(), 1)
                self.assertEqual(len(self.calls), 2)
                self.assertEqual(self.calls[-1][:3], ["gh", "auth", "status"])
                self.assertFalse(self.key.exists())
                self.assertFalse(self.destination.exists())

    def test_environment_token_with_missing_scopes_is_not_replaced(self):
        self.existing_account("repo")
        for variable in ("GH_TOKEN", "GITHUB_TOKEN"):
            with self.subTest(variable=variable), patch.dict(os.environ, {variable: "test-token"}):
                self.calls.clear()
                self.assertEqual(self.invoke(), 1)
                self.assertEqual(len(self.calls), 2)
                self.assertIn("environment token needs", self.stderr.getvalue())

    def test_environment_token_with_required_scopes_is_reused(self):
        self.existing_account(",".join(sorted(dev_setup.REQUIRED_SCOPES)))
        with patch.dict(os.environ, {"GH_TOKEN": "test-token"}):
            self.assertEqual(self.invoke(), 0)
        self.assertEqual([c[2] for c in self.calls if c[:2] == ["gh", "auth"]], ["status", "setup-git"])

    def test_refresh_failure_stops_before_keys_or_fork(self):
        self.existing_account("repo")
        self.fail_at = 3
        self.assertEqual(self.invoke(), 42)
        self.assertEqual(self.calls[-1][:3], ["gh", "auth", "refresh"])
        self.assertFalse(self.key.exists())
        self.assertFalse(self.destination.exists())

    def test_registered_key_reused_ignoring_comment(self):
        self.existing_key()
        self.registered_keys = "ssh-rsa another-key\nssh-ed25519 public-key-fixture github-comment\n"
        self.assertEqual(self.invoke(), 0)
        self.assertFalse(any(c[0] == "ssh-keygen" or c[:2] == ["gh", "ssh-key"] for c in self.calls))
        self.assertEqual(self.key.read_text(), "existing private key")

    def test_unregistered_existing_key_uploaded(self):
        self.existing_key()
        self.assertEqual(self.invoke(), 0)
        self.assertFalse(any(c[0] == "ssh-keygen" for c in self.calls))
        self.assertTrue(any(c[:2] == ["gh", "ssh-key"] for c in self.calls))
        self.assertEqual(self.key.read_text(), "existing private key")

    def test_existing_checkout_untouched(self):
        self.destination.mkdir()
        sentinel = self.destination / "keep"
        sentinel.write_text("unchanged")
        self.assertEqual(self.invoke(), 1)
        self.assertEqual(sentinel.read_text(), "unchanged")
        self.process.assert_not_called()

    def test_dangling_destination_symlink_rejected(self):
        self.destination.symlink_to(self.root / "missing")
        self.assertEqual(self.invoke(), 1)
        self.process.assert_not_called()
        self.assertTrue(self.destination.is_symlink())

    def test_missing_identity(self):
        self.assertEqual(dev_setup.main([str(self.destination)]), 1)
        self.process.assert_not_called()

    def test_missing_tool(self):
        self.which.side_effect = lambda tool: None if tool == "gh" else "/mock/tool"
        self.assertEqual(self.invoke(), 1)
        self.assertIn("Install gh", self.stderr.getvalue())
        self.process.assert_not_called()

    def test_old_or_unrecognized_git(self):
        for version in ("git version 2.33.9", "git version 1.99.0", "unexpected"):
            with self.subTest(version=version):
                self.calls.clear()
                self.version = version
                self.assertEqual(self.invoke(), 1)
                self.assertEqual(self.calls, [["git", "version"]])

    def test_unverified_email_stops_before_keys_or_fork(self):
        self.emails = "other@example.com\n"
        self.assertEqual(self.invoke(), 1)
        self.assertFalse(self.key.exists())
        self.assertFalse(self.destination.exists())
        self.assertEqual(self.calls[-1][4], "user/emails")

    def test_incomplete_key_pair(self):
        self.key.parent.mkdir()
        for key in (self.key, Path(f"{self.key}.pub")):
            with self.subTest(key=key):
                key.write_text("unchanged")
                self.assertEqual(self.invoke(), 1)
                self.assertEqual(key.read_text(), "unchanged")
                self.process.assert_not_called()
                key.unlink()

    def test_dangling_key_symlink_rejected(self):
        self.key.parent.mkdir()
        self.key.symlink_to(self.root / "missing")
        self.assertEqual(self.invoke(), 1)
        self.process.assert_not_called()

    def test_malformed_existing_public_key(self):
        self.existing_key()
        Path(f"{self.key}.pub").write_text("")
        self.assertEqual(self.invoke(), 1)
        self.process.assert_not_called()

    def test_relative_paths_and_environment_defaults(self):
        original_cwd = Path.cwd()
        try:
            os.chdir(self.root)
            with patch.dict(
                os.environ,
                {
                    "NRO_NAME": "Your Name",
                    "NRO_EMAIL": "you@example.com",
                    "NRO_SIGNING_KEY": "keys/signing",
                },
            ):
                self.assertEqual(dev_setup.main(["checkout"]), 0)
            expected_key = str(Path.cwd() / "keys/signing")
            expected_destination = Path.cwd() / "checkout"
        finally:
            os.chdir(original_cwd)
        self.assertIn(["git", "config", "--local", "user.signingkey", expected_key], self.calls)
        self.assertEqual(self.process.call_args.kwargs["cwd"], expected_destination)

    def test_explicit_arguments_override_environment(self):
        custom_key = self.root / "custom" / "key"
        with patch.dict(
            os.environ, {"NRO_NAME": "Wrong", "NRO_EMAIL": "wrong@example.com", "NRO_SIGNING_KEY": "wrong"}
        ):
            self.assertEqual(self.invoke("--signing-key", str(custom_key)), 0)
        self.assertIn(["git", "config", "--local", "user.signingkey", str(custom_key)], self.calls)
        self.assertFalse(self.key.exists())

    def test_every_external_failure_stops_setup(self):
        self.assertEqual(self.invoke(), 0)
        expected = list(self.calls)
        for index in range(1, len(expected) + 1):
            with self.subTest(command=expected[index - 1]):
                if self.destination.exists():
                    self.destination.rmdir()
                self.key.unlink(missing_ok=True)
                Path(f"{self.key}.pub").unlink(missing_ok=True)
                self.calls.clear()
                self.stdout.truncate(0)
                self.stdout.seek(0)
                self.fail_at = index
                self.assertEqual(self.invoke(), 42)
                self.assertEqual(self.calls, expected[:index])
                self.assertNotIn("Ready:", self.stdout.getvalue())

    def test_help_has_no_side_effects(self):
        with self.assertRaises(SystemExit) as exit_status:
            dev_setup.main(["--help"])
        self.assertEqual(exit_status.exception.code, 0)
        self.process.assert_not_called()
        self.assertFalse(self.key.exists())

    def test_filesystem_error_is_reported(self):
        with patch.object(Path, "mkdir", side_effect=PermissionError("cannot create key directory")):
            self.assertEqual(self.invoke(), 1)
        self.assertIn("cannot create key directory", self.stderr.getvalue())
        self.assertFalse(self.destination.exists())


def _ci_test_double(value):
    """CI-test: trivial helper used only by CITestHelperTest."""
    return value * 2


class CITestHelperTest(unittest.TestCase):
    """CI-test: exercises _ci_test_double."""

    def test_double(self):
        self.assertEqual(_ci_test_double(3), 6)


if __name__ == "__main__":
    unittest.main()
