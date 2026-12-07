#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise release-note selection and publication retries against real Git trees."""

import importlib.util
import json
import os
import shutil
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

    def __init__(self):
        self.repo = "example/remediation-orchestrator"
        self.remote = None
        self.releases = []
        self.requests = []
        self.uploads = {}
        self.immutable = True

    def ref(self, name):
        result = subprocess.run(
            ["git", "rev-parse", "--verify", f"refs/{name}^{{commit}}"], text=True, capture_output=True
        )
        return result.stdout.strip() if result.returncode == 0 else None

    def pages(self, path):
        if path == "/releases":
            return iter(self.releases)
        assert path == "/releases/1/assets"
        return (
            {"name": name, "id": index, "state": "uploaded"}
            for index, name in enumerate(self.uploads, start=1)
        )

    def download_asset(self, asset_id, output):
        path = list(self.uploads.values())[asset_id - 1]
        shutil.copyfile(path, output)

    def request(self, method, path, payload=None, missing_ok=False):
        if method == "GET" and path.startswith("/git/ref/tags/"):
            name = path.removeprefix("/git/ref/tags/")
            result = subprocess.run(
                ["git", "--git-dir", str(self.remote), "rev-parse", "--verify", f"refs/tags/{name}"],
                text=True,
                capture_output=True,
            )
            if result.returncode:
                return None
            oid = result.stdout.strip()
            kind = release.git("--git-dir", str(self.remote), "cat-file", "-t", oid)
            return {"object": {"type": kind, "sha": oid}}
        if (method, path) == ("GET", "/releases/1"):
            return self.releases[0]
        if (method, path) == ("GET", "/immutable-releases"):
            return {"enabled": self.immutable}
        self.requests.append((method, path, payload))
        if (method, path) == ("PATCH", "/releases/1"):
            self.releases[0] = {**payload, "immutable": self.immutable}
            return self.releases[0]
        if (method, path) == ("POST", "/git/refs"):
            release.git("update-ref", payload["ref"], payload["sha"], "0" * 40)
            return None
        if method == "POST" and path.startswith("/actions/workflows/") and path.endswith("/dispatches"):
            return None
        raise AssertionError(f"Unexpected request: {method} {path}")


class ReleaseNotesTest(unittest.TestCase):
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

    def setup_signing(self):
        self.api.remote = Path("origin.git").resolve()
        release.git("init", "-q", "--bare", str(self.api.remote))
        release.git("remote", "add", "origin", str(self.api.remote))
        key = Path("release-key").resolve()
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key)], check=True)
        public = key.with_suffix(".pub")
        assets = Path("assets").resolve()
        assets.mkdir()
        for name in (release.ARCHIVE, release.SBOM, release.PROVENANCE):
            (assets / name).write_text(f"Fixture for {name}\n")
        (assets / release.CHECKSUMS).write_text(release.checksums(assets))
        env = patch.dict(os.environ, {
            "ASSET_DIR": str(assets),
            "RELEASE_SIGNING_KEY": key.read_text(),
            "RELEASE_SIGNING_PUBLIC_KEY": public.read_text(),
            "RELEASE_TOKEN": "test-token",
        })
        env.start()
        self.addCleanup(env.stop)
        return assets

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
            lambda: release.select_candidate(self.api, tag, sha),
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
        self.setup_signing()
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
        with self.assertRaisesRegex(ValueError, "does not match"):
            self.body(tag, approved)
        with self.assertRaisesRegex(ValueError, "does not match"):
            release.promote(self.api, tag, approved)
        self.assertIsNone(self.api.ref("tags/v1.2.0"))
        self.assertEqual(self.api.requests, [])

    def test_retry_reuses_stable_tag_and_replaces_body_without_duplicates(self):
        tag, sha = self.candidate()
        original = self.body(tag, sha)
        self.setup_signing()
        release.promote(self.api, tag, sha)
        oid = release.stable_tag_object(self.api, "v1.2.0")
        self.api.releases.append({"tag_name": "v1.2.0", "draft": True, "prerelease": False})
        Path("body.md").write_text("Partial draft body")
        retry = self.body(tag, sha)
        release.promote(self.api, tag, sha)
        self.assertEqual(retry, original)
        self.assertEqual(self.api.ref("tags/v1.2.0"), sha)
        self.assertEqual(release.stable_tag_object(self.api, "v1.2.0"), oid)
        self.api.releases[0]["draft"] = False
        with self.assertRaisesRegex(ValueError, "already been published"):
            release.promote(self.api, tag, sha)
        self.assertEqual(self.api.requests, [])

    def test_unsigned_stable_tag_cannot_be_reused_for_the_approved_commit(self):
        tag, approved = self.candidate()
        self.setup_signing()
        release.git("tag", "v1.2.0", approved)
        release.git("push", "origin", "refs/tags/v1.2.0")
        with self.assertRaisesRegex(ValueError, "signed and annotated"):
            release.promote(self.api, tag, approved)
        self.assertEqual(self.api.ref("tags/v1.2.0"), approved)

    def test_stable_tag_signed_with_a_different_key_cannot_be_reused(self):
        tag, sha = self.candidate()
        self.setup_signing()
        release.promote(self.api, tag, sha)
        key = Path("other-key").resolve()
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key)], check=True)
        with patch.dict(os.environ, {
            "RELEASE_SIGNING_KEY": key.read_text(),
            "RELEASE_SIGNING_PUBLIC_KEY": key.with_suffix(".pub").read_text(),
        }), self.assertRaises(subprocess.CalledProcessError):
            release.promote(self.api, tag, sha)

    def test_selection_requires_the_exact_qa_sha(self):
        tag, sha = self.candidate()
        with self.assertRaisesRegex(ValueError, "full QA-approved"):
            release.select_candidate(self.api, tag, sha[:12])
        with self.assertRaisesRegex(ValueError, "does not match"):
            release.select_candidate(self.api, tag, "0" * 40)
        self.assertEqual(release.select_candidate(self.api, tag, sha)["sha"], sha)

    def test_only_the_verified_draft_is_published(self):
        tag, sha = self.candidate()
        notes = self.body(tag, sha)
        assets = self.setup_signing()
        release.promote(self.api, tag, sha)
        self.api.releases.append({"tag_name": "v1.2.0", "draft": True, "prerelease": True, "body": "edited"})
        self.api.uploads = {name: assets / name for name in release.ASSETS}
        altered = Path("altered")
        altered.write_text("Altered upload\n")
        for name, error in (
            (release.PROVENANCE, ValueError),
            (release.SIGNATURE, subprocess.CalledProcessError),
        ):
            with self.subTest(asset=name):
                self.api.uploads[name] = altered
                with self.assertRaises(error):
                    release.publish(self.api, tag, sha, 1, assets, Path("body.md"), self.api)
                self.assertEqual(self.api.requests, [])
                self.api.uploads[name] = assets / name
        signature = self.api.uploads.pop(release.SIGNATURE)
        with self.assertRaisesRegex(ValueError, "expected uploaded assets"):
            release.publish(self.api, tag, sha, 1, assets, Path("body.md"), self.api)
        self.api.uploads[release.SIGNATURE] = signature
        self.api.immutable = False
        with self.assertRaisesRegex(ValueError, "enable immutable releases"):
            release.publish(self.api, tag, sha, 1, assets, Path("body.md"), self.api)
        self.assertEqual(self.api.requests, [])
        self.api.immutable = True
        release.publish(self.api, tag, sha, 1, assets, Path("body.md"), self.api)
        self.assertEqual(self.api.requests, [("PATCH", "/releases/1", {
            "tag_name": "v1.2.0",
            "name": "Release v1.2.0",
            "body": notes,
            "draft": False,
            "prerelease": False,
            "make_latest": "legacy",
        })])

    def test_provenance_and_sbom_describe_archived_candidate(self):
        tag, sha = self.candidate()
        self.commit({"README.md": "Newer source\n"})
        assets = Path("assets").resolve()
        trivy = Path("trivy").resolve()
        trivy.write_text(
            "#!/bin/sh\n"
            "test \"$(cat remediation-orchestrator/README.md)\" = 'Example source' || exit 1\n"
            "while [ \"$1\" != '--output' ]; do shift; done\n"
            "printf '%s\\n' '{\"bomFormat\":\"CycloneDX\",\"components\":[{}],"
            "\"metadata\":{\"component\":{}}}' > \"$2\"\n"
        )
        trivy.chmod(0o755)
        with patch.dict(os.environ, {
            "GITHUB_REPOSITORY": self.api.repo,
            "GITHUB_WORKFLOW_REF": "example/remediation-orchestrator/.github/workflows/release.yml@refs/heads/main",
            "GITHUB_RUN_ATTEMPT": "1",
        }):
            release.source_assets(sha, tag, trivy, assets)
        provenance = json.loads((assets / release.PROVENANCE).read_text())
        self.assertEqual(provenance["commit"], sha)
        self.assertEqual(provenance["candidate"], tag)
        for name in (release.ARCHIVE, release.SBOM):
            self.assertEqual(provenance["sha256"][name], release.digest(assets / name))
        sbom = json.loads((assets / release.SBOM).read_text())
        self.assertIn({"name": "nro:source:revision", "value": sha}, sbom["metadata"]["component"]["properties"])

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

    def test_workflow_uploads_to_a_draft_before_verification_and_publication(self):
        workflow = (ROOT / ".github/workflows/release.yml").read_text()
        positions = [
            workflow.index(text)
            for text in (
                "release.py notes",
                "release.py assets",
                "release.py promote",
                "uses: softprops/action-gh-release@",
                "release.py publish",
            )
        ]
        self.assertEqual(positions, sorted(positions))
        self.assertIn("body_path: ${{ steps.notes.outputs.body_path }}", workflow)
        self.assertIn("append_body: false", workflow)
        self.assertIn("generate_release_notes: false", workflow)
        self.assertIn("draft: true", workflow)
        self.assertIn("DRAFT_ID: ${{ steps.draft.outputs.id }}", workflow)
        self.assertIn("fail_on_unmatched_files: true", workflow)


if __name__ == "__main__":
    unittest.main()
