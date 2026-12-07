#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise candidate signing and release publication against real Git trees."""

import importlib.util
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).absolute().parents[2]
SPEC = importlib.util.spec_from_file_location("release", ROOT / ".github/scripts/release.py")
release = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(release)


class LocalGitHub(release.GitHub):
    """Replace GitHub I/O with local refs; every mutation is recorded."""

    def __init__(self, directory="."):
        self.repo = "example/remediation-orchestrator"
        self.directory = directory
        self.releases = []
        self.requests = []

    def ref(self, name):
        result = subprocess.run(
            ["git", "-C", self.directory, "rev-parse", "--verify", f"refs/{name}^{{commit}}"],
            text=True, capture_output=True,
        )
        return result.stdout.strip() if result.returncode == 0 else None

    def ref_object(self, name):
        try:
            oid = release.git("-C", self.directory, "show-ref", "--verify", "--hash", "refs/" + name)
        except subprocess.CalledProcessError:
            return None
        return {"sha": oid, "type": release.git("-C", self.directory, "cat-file", "-t", oid)}

    def pages(self, path):
        assert path == "/releases"
        return iter(self.releases)

    def request(self, method, path, payload=None, missing_ok=False):
        self.requests.append((method, path, payload))
        if (method, path) == ("POST", "/git/refs"):
            release.git("update-ref", payload["ref"], payload["sha"], "0" * 40)
            return None
        if method == "POST" and path.startswith("/actions/workflows/") and path.endswith("/dispatches"):
            return None
        raise AssertionError(f"Unexpected request: {method} {path}")


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        cwd = Path.cwd()
        os.chdir(directory.name)
        self.addCleanup(os.chdir, cwd)
        release.git("init", "-q", "-b", "main")
        release.git("config", "user.name", "Example Maintainer")
        release.git("config", "user.email", "maintainer@example.com")
        release.git("config", "commit.gpgsign", "false")
        self.api = LocalGitHub()
        self.env = patch.dict(os.environ, {"GITHUB_SERVER_URL": "https://github.com", "GITHUB_RUN_ID": "123"})
        self.env.start()
        self.addCleanup(self.env.stop)

    def commit(self, files):
        for name, content in files.items():
            path = Path(name)
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content)
        release.git("add", ".")
        release.git("commit", "-q", "-m", "test: prepare example candidate")
        return release.git("rev-parse", "HEAD")

    def candidate(self, version="1.2.0", notes="## Changes\n\nReviewed example notes."):
        files = {"README.md": "Example source\n", "MODULES.md": "# Module catalog\n"}
        if notes is not None:
            files[f"release-notes/v{version}.md"] = notes
        sha = self.commit(files)
        release.git("branch", f"release/{version}")
        tag = f"v{version}-rc.1"
        release.git("tag", tag)
        return tag, sha

    def body(self, tag, sha):
        result = release.release_notes(self.api, tag, sha, "body.md")
        return Path(result["body_path"]).read_text()

    def signing_remote(self):
        self.candidate()
        release.git("switch", "-q", "release/1.2.0")
        landed = self.commit({"README.md": "Landed change"})
        self.commit({"README.md": "Later change"})
        release.git("init", "--bare", "-q", "origin.git")
        release.git("remote", "add", "origin", str(Path("origin.git").resolve()))
        release.git("push", "--tags", "origin", "release/1.2.0")
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", "signing-key"], check=True)
        signing_env = patch.dict(os.environ, {
            "RC_TAG_SSH_KEY": Path("signing-key").read_text(),
            "RC_TAG_SIGNER_EMAIL": "rc@example.com",
            "RC_TAG_ALLOWED_SIGNERS": "rc@example.com " + Path("signing-key.pub").read_text(),
        })
        signing_env.start()
        self.addCleanup(signing_env.stop)
        return LocalGitHub("origin.git"), landed

    def test_signs_landed_commit_and_reuses_tag_on_retry(self):
        api, sha = self.signing_remote()
        tag = "v1.2.0-rc.2"
        run = {
            "workflow_id": 10, "event": "push", "head_repository": {"full_name": api.repo},
            "head_branch": "release/1.2.0", "head_sha": sha,
        }
        with patch.object(api, "request", side_effect=[run, {"id": 10}]) as request:
            self.assertEqual(release.sign_candidate_run(api, "123"), {"tag": tag})
            self.assertEqual(request.call_args_list[0].args, ("GET", "/actions/runs/123"))
        published = api.ref_object("tags/" + tag)
        self.assertEqual(published["type"], "tag")
        self.assertEqual(api.ref("tags/" + tag), sha)
        self.assertEqual(api.ref_object("tags/rc-signing/" + tag), published)
        release.git("fetch", "--tags", "origin")
        del os.environ["RC_TAG_SSH_KEY"]
        self.assertEqual(release.candidate(api, "release/1.2.0", sha), {"tag": tag})
        self.assertEqual(api.ref_object("tags/" + tag), published)

        self.assertEqual(release.check_candidate(api, tag), {})
        self.assertEqual(api.requests, [(
            "POST", "/actions/workflows/sign-candidate.yml/dispatches", {"ref": "main", "inputs": {"tag": tag}}
        )])
        api.requests.clear()
        self.assertEqual(release.check_candidate(api, tag, verify_signed=True)["sha"], sha)
        self.assertEqual(len(api.requests), 7)
        self.assertTrue(all(payload == {"ref": tag} for _, _, payload in api.requests))

    def test_moved_or_missing_tag_stops_retry_and_check_dispatch(self):
        api, sha = self.signing_remote()
        tag = release.candidate(api, "release/1.2.0", sha)["tag"]
        ref = "refs/tags/" + tag
        release.git("fetch", "--tags", "origin")
        for replacement in (api.ref("heads/release/1.2.0"), None):
            with self.subTest(replacement=replacement):
                args = (ref, replacement) if replacement else ("-d", ref)
                release.git("-C", "origin.git", "update-ref", *args)
                with self.assertRaisesRegex(ValueError, "differs from its signing record"):
                    release.candidate(api, "release/1.2.0", sha)
                with self.assertRaisesRegex(ValueError, "differs from its signing record"):
                    release.check_candidate(api, tag, verify_signed=True)
                self.assertEqual(api.requests, [])
                self.assertIsNone(api.ref_object("tags/v1.2.0-rc.3"))

    def test_untrusted_signer_cannot_publish_or_dispatch_checks(self):
        api, sha = self.signing_remote()
        tag = "v1.2.0-rc.2"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", "other-key"], check=True)
        other_signer = "rc@example.com " + Path("other-key.pub").read_text()
        with patch.dict(os.environ, RC_TAG_ALLOWED_SIGNERS=other_signer):
            with self.assertRaises(subprocess.CalledProcessError):
                release.candidate(api, "release/1.2.0", sha)
        self.assertIsNone(api.ref_object("tags/" + tag))
        self.assertIsNone(api.ref_object("tags/rc-signing/" + tag))
        release.git("tag", "-d", tag)
        self.assertEqual(release.candidate(api, "release/1.2.0", sha), {"tag": tag})
        with patch.dict(os.environ, RC_TAG_ALLOWED_SIGNERS=other_signer):
            with self.assertRaises(subprocess.CalledProcessError):
                release.check_candidate(api, tag, verify_signed=True)
        self.assertEqual(api.requests, [])

    def test_signing_record_collision_leaves_release_tag_unpublished(self):
        api, sha = self.signing_remote()
        tag = "v1.2.0-rc.2"
        release.git("-C", "origin.git", "update-ref", "refs/tags/rc-signing/" + tag, sha)
        with self.assertRaises(subprocess.CalledProcessError):
            release.publish_candidate_tag(tag, sha)
        self.assertIsNone(api.ref_object("tags/" + tag))
        self.assertEqual(api.ref_object("tags/rc-signing/" + tag), {"sha": sha, "type": "commit"})

    def test_newer_candidate_supersedes_delayed_release_push(self):
        api, earlier = self.signing_remote()
        tip = api.ref("heads/release/1.2.0")
        self.assertEqual(release.candidate(api, "release/1.2.0", tip), {"tag": "v1.2.0-rc.2"})
        release.git("fetch", "--tags", "origin")
        self.assertEqual(release.candidate(api, "release/1.2.0", earlier), {})
        self.assertIsNone(api.ref_object("tags/v1.2.0-rc.3"))

    def test_rejects_run_from_wrong_workflow_or_repository(self):
        run = {
            "workflow_id": 10, "event": "push", "head_repository": {"full_name": self.api.repo},
            "head_branch": "release/1.2.0", "head_sha": "a" * 40,
        }
        for override in ({"workflow_id": 99}, {"head_repository": None}, {"head_branch": "main"}):
            with self.subTest(override=override), patch.object(
                self.api, "request", side_effect=[run | override, {"id": 10}]
            ), patch.object(release, "candidate") as candidate:
                with self.assertRaisesRegex(ValueError, "expected a release-branch run"):
                    release.sign_candidate_run(self.api, "123")
                candidate.assert_not_called()

    def test_selected_version_and_approved_revision_ignore_newer_notes(self):
        tag, approved = self.candidate()
        self.commit({"release-notes/v1.2.0.md": "NEWER NOTES", "release-notes/v1.3.0.md": "OTHER VERSION"})
        release.git("branch", "-f", "release/1.2.0", "HEAD")
        release.git("tag", "v1.2.0-rc.2")
        Path("release-notes/v1.2.0.md").write_text("UNCOMMITTED NOTES")
        body = self.body(tag, approved)
        self.assertIn("Reviewed example notes.", body)
        self.assertNotIn("NEWER", body)
        self.assertNotIn("UNCOMMITTED", body)
        self.assertNotIn("OTHER VERSION", body)
        self.assertIn(f"`{approved}`", body)
        self.assertIn(f"/blob/{approved}/MODULES.md", body)
        self.assertIn("Modules inherit Experimental unless they declare a lifecycle override.", body)
        self.assertEqual(self.api.requests, [])
        self.assertNotIn("first public release", body)

    def test_release_specific_context_comes_from_reviewed_notes(self):
        notes = "This is the first public release; numbering continues the earlier private release sequence."
        tag, sha = self.candidate("0.12.0", notes)
        body = self.body(tag, sha)
        self.assertEqual(body.count(notes), 1)
        self.assertIn("Experimental and intended for evaluation", body)
        self.assertEqual(body.count("### Project lifecycle"), 1)
        self.assertEqual(body.count("### Promotion"), 1)
        self.assertEqual(self.api.requests, [])

    def test_missing_notes_fail_before_stable_tag(self):
        tag, sha = self.candidate(notes=None)
        for operation in (
            lambda: release.select_candidate(self.api, tag),
            lambda: self.body(tag, sha),
            lambda: release.promote(self.api, tag, sha),
        ):
            with self.assertRaisesRegex(ValueError, "required in the approved candidate"):
                operation()
        self.assertIsNone(self.api.ref("tags/v1.2.0"))
        self.assertFalse(Path("body.md").exists())
        self.assertEqual(self.api.requests, [])

    def test_early_candidate_without_notes_still_starts_checks(self):
        tag, sha = self.candidate(notes=None)
        self.assertEqual(release.check_candidate(self.api, tag)["sha"], sha)
        self.assertEqual(len(self.api.requests), 7)
        for method, path, payload in self.api.requests:
            self.assertEqual(method, "POST")
            self.assertTrue(path.endswith("/dispatches"))
            self.assertEqual(payload, {"ref": tag})
        self.assertIsNone(self.api.ref("tags/v1.2.0"))

    def test_candidate_checks_reject_invalid_notes_before_dispatch(self):
        tag, _ = self.candidate(notes=" \n\t")
        with self.assertRaisesRegex(ValueError, "must not be empty"):
            release.check_candidate(self.api, tag)
        self.assertEqual(self.api.requests, [])
        self.assertIsNone(self.api.ref("tags/v1.2.0"))

    def test_notes_added_during_stabilization_require_the_new_candidate(self):
        tag, sha = self.candidate(notes=None)
        approved = self.commit({"release-notes/v1.2.0.md": "Reviewed during stabilization."})
        release.git("branch", "-f", "release/1.2.0", approved)
        release.git("tag", "v1.2.0-rc.2", approved)
        with self.assertRaisesRegex(ValueError, "required in the approved candidate"):
            self.body(tag, sha)
        self.assertIn("Reviewed during stabilization.", self.body("v1.2.0-rc.2", approved))
        release.check_candidate(self.api, "v1.2.0-rc.2")
        release.promote(self.api, "v1.2.0-rc.2", approved)
        self.assertEqual(self.api.ref("tags/v1.2.0"), approved)

    def test_empty_notes_fail_promotion(self):
        tag, sha = self.candidate(notes=" \n\t")
        with self.assertRaisesRegex(ValueError, "must not be empty"):
            release.promote(self.api, tag, sha)
        self.assertEqual(self.api.requests, [])

    def test_note_whitespace_is_preserved_in_loader_and_body(self):
        release.git("config", "core.autocrlf", "false")
        notes = "    example --command\r\n\r\nReviewed text with a hard break.  \r\n \t\r\n"
        tag, sha = self.candidate(notes=notes)
        self.assertEqual(release.custom_notes("1.2.0", sha), notes)
        result = release.release_notes(self.api, tag, sha, "body.md")
        body = Path(result["body_path"]).read_bytes()
        self.assertTrue(body.endswith(b"\n\n" + notes.encode("utf-8") + b"\n"))

    def test_unreadable_revision_fails(self):
        self.candidate(notes=None)
        with self.assertRaises(subprocess.CalledProcessError):
            release.custom_notes("1.2.0", "f" * 40)

    def test_symlink_is_rejected(self):
        self.commit({"README.md": "Example source"})
        Path("release-notes").mkdir()
        Path("release-notes/v1.2.0.md").symlink_to("../README.md")
        sha = self.commit({"marker": "Example"})
        with self.assertRaisesRegex(ValueError, "regular Markdown file"):
            release.custom_notes("1.2.0", sha)

    def test_markdown_examples_pass_through_with_promotion_provenance(self):
        notes = (
            "## Changes\n\nMarkdown examples:\n\n"
            "```markdown\n### Promotion\n```\n\n"
            "~~~markdown\nProject lifecycle\n-----------------\n~~~\n\n"
            "Upgrade notes\n-------------\n\nReviewed instructions."
        )
        tag, sha = self.candidate(notes=notes)
        self.assertEqual(release.custom_notes("1.2.0", sha), notes)
        body = self.body(tag, sha)
        self.assertIn(f"### Promotion\n\n- Approved release candidate: `{tag}`", body)
        self.assertIn(f"- Approved source revision: `{sha}`", body)
        self.assertIn(f"- Promotion run: https://github.com/{self.api.repo}/actions/runs/123", body)
        self.assertTrue(body.endswith(f"\n\n{notes}\n"))

    def test_unclosed_fence_cannot_hide_generated_provenance(self):
        tag, sha = self.candidate(notes="## Changes\n\n```markdown\nExample with an unclosed fence.")
        body = self.body(tag, sha)
        fence = body.index("```markdown")
        self.assertLess(body.index("### Project lifecycle"), fence)
        self.assertLess(body.index("### Promotion"), fence)
        self.assertLess(body.index(f"`{sha}`"), fence)
        self.assertLess(body.index(f"https://github.com/{self.api.repo}/actions/runs/123"), fence)

    def test_oversized_body_fails_before_tag_including_utf16_characters(self):
        tag, sha = self.candidate(notes="Example " + "\U0001f600" * 63000)
        with self.assertRaisesRegex(ValueError, "124999-character limit"):
            self.body(tag, sha)
        self.assertIsNone(self.api.ref("tags/v1.2.0"))
        self.assertFalse(Path("body.md").exists())
        self.assertEqual(self.api.requests, [])

    def test_moved_candidate_rejects_old_approval_before_publication(self):
        tag, approved = self.candidate()
        newer = self.commit({"README.md": "Updated example source"})
        release.git("branch", "-f", "release/1.2.0", newer)
        release.git("tag", "-f", tag, newer)
        with self.assertRaisesRegex(ValueError, "changed after"):
            self.body(tag, approved)
        with self.assertRaisesRegex(ValueError, "changed after"):
            release.promote(self.api, tag, approved)
        self.assertIsNone(self.api.ref("tags/v1.2.0"))
        self.assertEqual(self.api.requests, [])

    def test_retry_reuses_stable_tag_and_replaces_body_without_duplicates(self):
        tag, sha = self.candidate()
        original = self.body(tag, sha)
        release.promote(self.api, tag, sha)
        self.api.releases.append({"tag_name": "v1.2.0", "draft": True, "prerelease": False})
        Path("body.md").write_text("Partial draft body")
        retry = self.body(tag, sha)
        release.promote(self.api, tag, sha)
        self.assertEqual(retry, original)
        self.assertEqual(self.api.ref("tags/v1.2.0"), sha)
        self.assertEqual(len(self.api.requests), 1)
        self.api.releases[0]["draft"] = False
        with self.assertRaisesRegex(ValueError, "already been published"):
            release.promote(self.api, tag, sha)
        self.assertEqual(len(self.api.requests), 1)

    def test_conflicting_stable_tag_remains_immutable(self):
        tag, approved = self.candidate()
        other = self.commit({"README.md": "Another example revision"})
        release.git("tag", "v1.2.0", other)
        with self.assertRaisesRegex(ValueError, "different commit"):
            release.promote(self.api, tag, approved)
        self.assertEqual(self.api.ref("tags/v1.2.0"), other)

    def test_old_tag_retry_links_to_trusted_catalog_without_changing_reviewed_notes(self):
        tag, _ = self.candidate()
        release.git("rm", "MODULES.md")
        approved = self.commit({"README.md": "Older source without a catalog"})
        release.git("branch", "-f", "release/1.2.0", approved)
        release.git("tag", "-f", tag, approved)
        with self.assertRaisesRegex(ValueError, "regular MODULES.md"):
            self.body(tag, approved)
        self.assertFalse(Path("body.md").exists())
        release.git("tag", "v1.2.0", approved)
        helper = self.commit({"MODULES.md": "# Current catalog", "release-notes/v1.2.0.md": "NEWER NOTES"})
        body = self.body(tag, approved)
        self.assertIn(f"/blob/{helper}/MODULES.md", body)
        self.assertIn("Reviewed example notes.", body)
        self.assertNotIn("NEWER NOTES", body)
        self.assertEqual(self.api.requests, [])

    def test_workflow_prepares_notes_and_sbom_before_tag_and_upload(self):
        workflow = (ROOT / ".github/workflows/release.yml").read_text()
        positions = [
            workflow.index(text)
            for text in (
                "release.py notes",
                "release.py sbom",
                "release.py promote",
                "uses: softprops/action-gh-release@",
            )
        ]
        self.assertEqual(positions, sorted(positions))
        self.assertIn("body_path: ${{ steps.notes.outputs.body_path }}", workflow)
        self.assertIn("append_body: false", workflow)
        self.assertIn("generate_release_notes: false", workflow)
        self.assertIn("files: ${{ steps.sbom.outputs.sbom }}", workflow)
        self.assertIn("fail_on_unmatched_files: true", workflow)


if __name__ == "__main__":
    unittest.main()
