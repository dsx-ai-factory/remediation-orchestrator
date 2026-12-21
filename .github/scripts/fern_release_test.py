#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise historical generation and fresh-checkout publication boundaries."""

import json
import os
import runpy
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
RELEASE = ROOT / ".github/scripts/fern_release.py"
SCOPE = runpy.run_path(str(ROOT / ".github/scripts/check_docs_scope.py"))["audit_scope"]
PATHS = runpy.run_path(str(ROOT / "tools/check-docs-paths"))
SOURCE = "https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/helm/BAZEL.md#setup"


def write(root, name, value):
    path = root / name
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(value)
    return path


def git(root, *args):
    return subprocess.run(
        [
            "git",
            "-c",
            "user.name=Docs Test",
            "-c",
            "user.email=docs@example.com",
            "-c",
            "commit.gpgsign=false",
            "-C",
            str(root),
            *args,
        ],
        capture_output=True,
        text=True,
        check=True,
    ).stdout.strip()


class Artifacts(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.repo = self.root / "trusted"
        self.repo.mkdir()
        git(self.repo, "init", "-q", "-b", "main")
        write(self.repo, ".gitignore", "out/\nfern/.fern/\nfern/node_modules/\n")
        write(self.repo, "fern/.gitignore", ".fern/\nnode_modules/\n")
        write(self.repo, "fern/fern.config.json", '{"organization":"old","version":"0.0.0"}\n')
        write(self.repo, "fern/pages/guide.md", "# Guide\n[Build](" + SOURCE + ")\n")
        write(self.repo, "docs/check-fern.sh", "touch legacy-validator-used\n")
        self.scope = {"modules": {"http": "http"}, "external_hosts": ["github.com"]}

    def prepare_history(self, page=None, extra=None):
        if page is not None:
            write(self.repo, "fern/pages/guide.md", page)
        if extra:
            for name, content in extra.items():
                write(self.repo, name, content)
        git(self.repo, "add", "-f", ".")
        git(self.repo, "commit", "-qm", "historical content")
        revision = git(self.repo, "rev-parse", "HEAD")
        git(self.repo, "tag", "v1.2.3")
        git(self.repo, "tag", "docs-v1.2.3-1")
        write(self.repo, "fern/fern.config.json", '{"organization":"nvidia-authed","version":"5.168.0"}\n')
        write(self.repo, "docs/check-fern.sh", "exit 1\n")
        git(self.repo, "add", ".")
        git(self.repo, "commit", "-qm", "current checkers and pin")
        self.generation = self.root / "generation"
        git(self.root, "clone", "-q", str(self.repo), str(self.generation))
        git(self.generation, "checkout", "-q", "--detach", revision)
        return revision

    def generate(self, body="true"):
        runner = self.root / "runner"
        runner.mkdir()
        stub = write(
            runner,
            "bazelisk",
            "#!/bin/bash\nset -euo pipefail\n"
            'test -z "${FERN_TOKEN:-}${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}"\n'
            'touch "$RUNNER_TEMP/generator-ran"\n'
            "mkdir -p out/bin/docs/fern-data\n"
            'echo \'{"maestroModules":[{"name":"http"}]}\' > out/bin/docs/fern-data/starlark-reference.json\n'
            + body
            + "\n",
        )
        stub.chmod(0o755)
        result = subprocess.run(
            ["bash", "-euc", os.environ["FERN_GENERATE_SCRIPT"]],
            cwd=self.generation,
            env={**os.environ, "RUNNER_TEMP": str(runner)},
            capture_output=True,
            text=True,
        )
        self.assertTrue((runner / "generator-ran").is_file(), result.stdout + result.stderr)
        return result

    def release(self, command="prepare", target="production", tag="docs-v1.2.3-1", revision=None, preview_run_id=""):
        args = [
            "python3",
            "-I",
            str(RELEASE),
            command,
            "--repository",
            str(self.repo),
            "--target",
            target,
            "--release-tag",
            tag,
            "--preview-run-id",
            preview_run_id,
        ]
        if command == "prepare":
            args += ["--artifact", str(self.generation / "fern"), "--output", str(self.root / "site/fern")]
        elif command == "verify":
            args += ["--artifact", str(self.root / "site/fern")]
        if revision:
            args += ["--revision", revision]
        return subprocess.run(args, capture_output=True, text=True)

    def validate_workflow_artifact(self):
        for name in (
            ".github/scripts/fern_release.py",
            ".github/scripts/check_docs_scope.py",
            "tools/check-docs-paths",
        ):
            write(self.repo, name, (ROOT / name).read_text())
        write(self.repo, "docs/public-scope.json", json.dumps(self.scope))
        shutil.copytree(self.generation / "fern", self.root / "candidate", symlinks=True)
        return subprocess.run(
            ["bash", "-euc", os.environ["FERN_PREPARE_SCRIPT"]],
            cwd=self.root,
            env={
                **os.environ,
                "DOCS_TARGET": "production",
                "DOCS_RELEASE_TAG": "docs-v1.2.3-1",
                "DOCS_PREVIEW_RUN_ID": "",
                "GENERATED_REVISION": git(self.repo, "rev-parse", "docs-v1.2.3-1"),
            },
            capture_output=True,
            text=True,
        )

    def test_generator_cannot_hide_runtime_inputs_or_rewrite_git_metadata(self):
        self.prepare_history()
        for name, body, generation_fails in [
            (
                "private page with clean metadata",
                "mkdir -p fern/pages/reference/starlark/modules\n"
                "echo unreviewed > fern/pages/reference/starlark/modules/unreviewed.mdx",
                False,
            ),
            (
                "ignored node dependency",
                "mkdir -p fern/node_modules\necho unreviewed > fern/node_modules/plugin.js",
                True,
            ),
            ("ignored Fern cache", "mkdir -p fern/.fern\necho unreviewed > fern/.fern/input.yml", True),
            ("hidden committed cache", "mkdir -p fern/.fern\necho unreviewed > fern/.fern/input.yml", False),
            ("symlink", "ln -s /etc/hosts fern/pages/injected.md", False),
        ]:
            with self.subTest(name=name):
                git(self.generation, "reset", "--hard", "v1.2.3")
                git(self.generation, "clean", "-fdx")
                shutil.rmtree(self.root / "runner", ignore_errors=True)
                if not generation_fails:
                    # A historical generator can make its own index and status lie.
                    body += (
                        "\ngit add -f fern\n"
                        "git -c user.name=Fixture -c user.email=fixture@example.com -c commit.gpgsign=false "
                        "commit -qm forged\n"
                    )
                result = self.generate(body)
                self.assertEqual(result.returncode != 0, generation_fails, result.stdout + result.stderr)
                if not generation_fails:
                    self.assertNotEqual(self.validate_workflow_artifact().returncode, 0)
                    shutil.rmtree(self.root / "candidate")
                self.assertFalse((self.root / "site").exists())

    def test_current_checks_reject_historical_policy_gaps_before_fern(self):
        self.prepare_history(extra={"fern/pages/reference/starlark/modules/unreviewed.mdx": "# Module\n"})
        self.assertEqual(self.generate().returncode, 0)
        result = self.validate_workflow_artifact()
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("unreviewed module", result.stdout)
        self.assertFalse((self.generation / "legacy-validator-used").exists())

    def test_current_path_checker_rejects_historical_page(self):
        self.prepare_history(page="# Guide\n![file](../../secret)\n")
        self.assertEqual(self.generate().returncode, 0)
        result = self.validate_workflow_artifact()
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("leaves the docs directory", result.stdout + result.stderr)

    def test_current_path_checker_rejects_historical_agents_override(self):
        self.prepare_history(extra={"fern/docs.yml": "agents:\n  llms-txt: /proc/self/environ\n"})
        self.assertEqual(self.generate().returncode, 0)
        result = self.validate_workflow_artifact()
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("llms-txt: absolute path", result.stdout + result.stderr)

    def test_current_host_policy_rejects_historical_page(self):
        self.prepare_history(page='# Guide\n<a href="//identity.service.invalid/admin">link</a>\n')
        self.assertEqual(self.generate().returncode, 0)
        result = self.validate_workflow_artifact()
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("unreviewed URL host", result.stdout)

    def test_disclosure_scan_checks_actual_artifact_and_redacts_matches(self):
        self.prepare_history(page="# Guide\nsynthetic-restricted\n")
        self.assertEqual(self.generate().returncode, 0)
        self.assertEqual(self.release().returncode, 0)
        policy = self.root / "policy"
        write(
            policy,
            "guardwords.json",
            json.dumps(
                {
                    "source_prefix": "source/",
                    "patterns": [{"pattern": "synthetic-restricted", "severity": "restricted"}],
                }
            ),
        )
        write(policy, "private-modules.json", '{"http":"public"}')
        result = subprocess.run(
            [
                "python3",
                "-I",
                str(ROOT / ".github/guardwords/guardwords_scan.py"),
                "--tree",
                str(self.root / "site"),
                "--public-tree",
                "--policy-dir",
                str(policy),
                "--json",
            ],
            capture_output=True,
            text=True,
        )
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertNotIn("synthetic-restricted", result.stdout + result.stderr)
        self.assertTrue(json.loads(result.stdout)["findings"])

    def test_verified_release_uses_current_cli_and_immutable_source_links(self):
        revision = self.prepare_history()
        self.assertEqual(self.generate().returncode, 0)
        result = self.release()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.release("verify", revision=revision).returncode, 0)
        site = self.root / "site"
        config = json.loads((site / "fern/fern.config.json").read_text())
        self.assertEqual(config, {"organization": "nvidia", "version": "5.168.0"})
        self.assertIn("/blob/" + revision + "/", (site / "fern/pages/guide.md").read_text())
        self.assertNotIn("/blob/main/", (site / "fern/pages/guide.md").read_text())
        # Exercise the shared entry point with the real Python checks and a CLI stub.
        bin_dir = self.root / "bin"
        cli = write(
            bin_dir,
            "fern",
            '#!/bin/sh\ntest "$FERN_NO_VERSION_REDIRECTION" = true || exit 1\necho checked >> "$CLI_CALLS"\n',
        )
        cli.chmod(0o755)
        calls = self.root / "fern-calls"
        result = subprocess.run(
            ["bash", str(ROOT / "docs/check-fern.sh"), str(site)],
            capture_output=True,
            text=True,
            env={**os.environ, "PATH": str(bin_dir) + os.pathsep + os.environ["PATH"], "CLI_CALLS": str(calls)},
        )
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(calls.read_text(), "checked\n" * 3)
        write(site, "fern/pages/guide.md", "tampered after scanning\n")
        self.assertNotEqual(self.release("verify", revision=revision).returncode, 0)
        git(self.repo, "tag", "-f", "docs-v1.2.3-1", "main")
        self.assertNotEqual(self.release("verify", revision=revision).returncode, 0)

    def test_production_preserves_main_history_and_validates_optional_tags(self):
        self.prepare_history()
        git(self.repo, "checkout", "-q", "--orphan", "other")
        git(self.repo, "commit", "-qm", "unrelated history")
        git(self.repo, "tag", "v9.9.9")
        git(self.repo, "checkout", "-q", "main")
        for tag, target, allowed in [
            ("v1.2.3", "production", False),
            ("docs-v1.2.3-1", "production", True),
            ("", "production", True),
            ("main", "production", False),
            ("v9.9.9", "production", False),
            ("v1.2.3", "preview", False),
        ]:
            with self.subTest(tag=tag, target=target):
                result = self.release("select", target=target, tag=tag)
                self.assertEqual(result.returncode == 0, allowed, result.stdout + result.stderr)

    def test_tagless_production_uses_the_checked_out_workflow_revision(self):
        self.prepare_history()
        revision = git(self.repo, "rev-parse", "HEAD")
        git(self.generation, "checkout", "-q", "--detach", revision)
        write(self.repo, "fern/pages/guide.md", "# Future documentation\n")
        git(self.repo, "commit", "-qam", "later main content")
        later = git(self.repo, "rev-parse", "HEAD")
        git(self.repo, "checkout", "-q", "--detach", revision)

        selected = self.release("select", tag="")
        self.assertEqual(selected.returncode, 0, selected.stdout + selected.stderr)
        self.assertIn(revision, selected.stdout)
        self.assertNotIn(later, selected.stdout)
        self.assertEqual(self.generate().returncode, 0)
        result = self.release(tag="")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.release("verify", tag="", revision=revision).returncode, 0)
        site = self.root / "site/fern"
        self.assertEqual(
            json.loads((site / "fern.config.json").read_text()), {"organization": "nvidia", "version": "5.168.0"}
        )
        expected = "# Guide\n[Build](" + SOURCE.replace("/main/", "/" + revision + "/") + ")\n"
        self.assertEqual((site / "pages/guide.md").read_text(), expected)
        self.assertNotEqual(self.release("verify", tag="", revision=later).returncode, 0)
        git(self.repo, "checkout", "-q", "--detach", later)
        self.assertNotEqual(self.release("verify", tag="", revision=revision).returncode, 0)

    def test_off_main_tags_are_rejected_even_with_a_matching_release_branch(self):
        self.prepare_history()
        git(self.repo, "checkout", "-q", "-b", "release/1.2.4", "v1.2.3")
        write(self.repo, "fern/pages/guide.md", "# Release-only guide\n")
        git(self.repo, "commit", "-qam", "release-only content")
        git(self.repo, "update-ref", "refs/remotes/origin/release/1.2.4", "HEAD")
        for tag in ("v1.2.4", "docs-v1.2.4-1", "v1.2.4-rc.1"):
            git(self.repo, "tag", tag)
        git(self.repo, "checkout", "-q", "main")
        for tag in ("v1.2.4", "docs-v1.2.4-1", "v1.2.4-rc.1"):
            with self.subTest(tag=tag):
                result = self.release("select", tag=tag)
                self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_preview_preserves_default_branch_source_links_and_authentication(self):
        self.prepare_history()
        git(self.generation, "checkout", "-q", "main")
        self.assertEqual(self.generate().returncode, 0)
        result = self.release(target="preview", tag="")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.release("verify", target="preview", tag="").returncode, 0)
        self.assertIn("/blob/main/", (self.root / "site/fern/pages/guide.md").read_text())
        self.assertEqual(
            json.loads((self.root / "site/fern/fern.config.json").read_text())["organization"], "nvidia-authed"
        )

    def test_release_promotion_requires_a_matching_successful_preview(self):
        self.prepare_history()
        stable, candidate = "v1.2.4", "v1.2.4-rc.2"
        git(self.repo, "checkout", "-qb", "release/1.2.4", "v1.2.3")
        write(self.repo, "fern/pages/guide.md", "# Release\n[Build](" + SOURCE + ")\n")
        git(self.repo, "commit", "-qam", "reviewed RC content")
        revision = git(self.repo, "rev-parse", "HEAD")
        for tag in (candidate, stable):
            git(self.repo, "tag", "-am", "fixture", tag)
        git(self.repo, "update-ref", "refs/remotes/origin/release/1.2.4", "HEAD")
        git(self.repo, "checkout", "-q", "main")
        git(self.generation, "fetch", "-q", str(self.repo), f"refs/tags/{candidate}")
        git(self.generation, "checkout", "-q", "--detach", "FETCH_HEAD")
        self.assertEqual(self.generate().returncode, 0)

        repo = "example/docs"
        api = {}
        for tag in (candidate, stable):
            tag_sha = git(self.repo, "rev-parse", f"refs/tags/{tag}")
            api[f"git/ref/tags/{tag}"] = {"object": {"type": "tag", "sha": tag_sha}}
            api[f"git/tags/{tag_sha}"] = {
                "tag": tag,
                "object": {"type": "commit", "sha": revision},
                "verification": {"verified": True},
            }
        release = {"tag_name": stable, "draft": False, "prerelease": False}
        api[f"releases/tags/{stable}"] = release
        run = {
            "path": ".github/workflows/fern.yml",
            "event": "workflow_dispatch",
            "head_branch": "main",
            "head_repository": {"full_name": repo},
            "conclusion": "success",
        }
        api["actions/runs/123"] = run
        artifact = {"name": f"fern-release-candidate-{revision}-{candidate}-1", "id": 456, "expired": False}
        api["actions/runs/123/artifacts?per_page=100"] = [{"artifacts": [artifact]}]
        config = self.root / "github.json"
        output = self.root / "outputs"
        gh = write(
            self.root,
            "bin/gh",
            "#!/usr/bin/env python3\n"
            "import json, os, sys\n"
            "from pathlib import Path\n"
            "prefix = 'repos/' + os.environ['GITHUB_REPOSITORY'] + '/'\n"
            "assert sys.argv[1] == 'api' and sys.argv[-1].startswith(prefix)\n"
            "print(json.dumps(json.loads(Path(os.environ['GITHUB_FIXTURE']).read_text())"
            "[sys.argv[-1][len(prefix):]]))\n",
        )
        gh.chmod(0o755)
        with patch.dict(
            os.environ,
            {
                "PATH": str(gh.parent) + os.pathsep + os.environ["PATH"],
                "GITHUB_REPOSITORY": repo,
                "GITHUB_REF_NAME": "main",
                "GITHUB_FIXTURE": str(config),
                "GITHUB_OUTPUT": str(output),
            },
        ):
            config.write_text(json.dumps(api))
            preview = self.release(target="preview", tag=candidate, revision=revision)
            self.assertEqual(preview.returncode, 0, preview.stdout + preview.stderr)
            site = self.root / "site/fern"
            self.assertIn("/blob/" + revision + "/", (site / "pages/guide.md").read_text())
            self.assertEqual(json.loads((site / "fern.config.json").read_text())["organization"], "nvidia-authed")
            shutil.rmtree(site)

            selected = self.release("select", tag=stable, preview_run_id="123")
            self.assertEqual(selected.returncode, 0, selected.stdout + selected.stderr)
            self.assertIn("artifact_id=456\n", output.read_text())
            result = self.release(tag=stable, preview_run_id="123", revision=revision)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            result = self.release("verify", tag=stable, preview_run_id="123", revision=revision)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertEqual(json.loads((site / "fern.config.json").read_text())["organization"], "nvidia")

            # A run with the right repository and files still needs the right release and a successful preview.
            for record, key, bad_value in (
                (run, "conclusion", "failure"),
                (run, "path", ".github/workflows/other.yml"),
                (artifact, "name", artifact["name"].replace(revision, "f" * 40)),
                (artifact, "expired", True),
                (release, "draft", True),
                (api[f"git/tags/{git(self.repo, 'rev-parse', candidate)}"]["verification"], "verified", False),
            ):
                with self.subTest(field=key):
                    previous = record[key]
                    record[key] = bad_value
                    config.write_text(json.dumps(api))
                    result = self.release("select", tag=stable, preview_run_id="123")
                    self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
                    record[key] = previous


class Paths(unittest.TestCase):
    def test_file_inputs_are_checked_without_a_file_key_allowlist(self):
        # File inputs audited against Fern 5.168.0's docs configuration visitor.
        configs = [
            "agents:\n  llms-txt: VALUE\n",
            "agents:\n  llms-full-txt: VALUE\n",
            "agents:\n  robots-txt: VALUE\n",
            "css: VALUE\n",
            "css:\n  - VALUE\n",
            "js: VALUE\n",
            "js:\n  - path: VALUE\n",
            "favicon: VALUE\n",
            "header: VALUE\n",
            "footer: VALUE\n",
            "background-image: VALUE\n",
            "background-image:\n  dark: VALUE\n",
            "logo:\n  light: VALUE\n",
            "logo:\n  dark: VALUE\n",
            "integrations:\n  context7: VALUE\n",
            "typography:\n  bodyFont:\n    path: VALUE\n",
            "typography:\n  bodyFont:\n    paths:\n      - VALUE\n",
            "navigation:\n  - page: Guide\n    path: VALUE\n",
            "navigation:\n  - section: Guides\n    folder: VALUE\n",
            "navigation:\n  - changelog: VALUE\n",
            "navigation:\n  - api: API\n    openrpc: VALUE\n",
            "products:\n  - display-name: Product\n    path: VALUE\n",
            "versions:\n  - display-name: Version\n    path: VALUE\n",
            "redirects: VALUE\n",
            "experimental:\n  mdx-components:\n    - VALUE\n",
            "future-file-input: VALUE\n",
        ]
        for config in configs:
            for value, rejected in [
                ("/proc/self/environ", True),
                ("file:///proc/self/environ", True),
                ("../secret", True),
                ("%252fproc/self/environ", True),
                ("~/secret", True),
                ("C:/runner/secret", True),
                ("./assets/custom.txt", False),
                ("https://example.com/asset", False),
            ]:
                with self.subTest(config=config, value=value):
                    issues = PATHS["check_yaml"]("fern/docs.yml", config.replace("VALUE", value), set())
                    self.assertEqual(bool(issues), rejected, issues)

    def test_only_known_route_locations_allow_absolute_url_paths(self):
        for config, rejected in [
            ("logo:\n  href: /product\n", False),
            ("navigation:\n  - page: Home\n    slug: /\n", False),
            ("redirects:\n  - source: /old\n    destination: /new\n", False),
            ("redirects:\n- source: /old\n  destination: /new\n", False),
            ("redirects:\n  - source: /old\n    destination: /new\ncss: /proc/self/environ\n", True),
            ("agents:\n  redirects:\n    - source: /proc/self/environ\n", True),
            ("source: /proc/self/environ\n", True),
            ("destination: /proc/self/environ\n", True),
        ]:
            with self.subTest(config=config):
                self.assertEqual(bool(PATHS["check_yaml"]("fern/docs.yml", config, set())), rejected)
        self.assertFalse(PATHS["check_markdown"]("page.mdx", "---\ntitle: Guide\nslug: /guide\n---\n", set()))
        self.assertTrue(PATHS["check_markdown"]("page.mdx", "---\ncustom-file: /proc/self/environ\n---\n", set()))

    def test_frontmatter_uses_the_same_yaml_path_gate(self):
        for metadata in [
            '"image": ../../secret',
            "og:image: ../../secret",
            "logo:\n  light: ../../secret",
            "logo: {light: ../../secret}",
        ]:
            with self.subTest(metadata=metadata):
                self.assertTrue(PATHS["check_markdown"]("page.mdx", f"---\n{metadata}\n---\n", set()))
        self.assertFalse(PATHS["check_markdown"]("page.mdx", "---\nog:image: ./assets/image.png\n---\n", set()))
        issues = PATHS["check_markdown"]("page.mdx", "---\nimage: ../../secret\n---\n", set())
        self.assertIn("page.mdx:2:", issues[0])


class Scope(unittest.TestCase):
    def test_root_catalog_file_argument(self):
        with tempfile.TemporaryDirectory() as temporary:
            catalog = write(Path(temporary), "MODULES.md", "|`unreviewed`|Experimental|")
            errors, count = SCOPE([catalog], None, {"modules": {}, "catalog_registrations": [], "external_hosts": []})
            self.assertEqual(count, 1)
            self.assertTrue(errors)

    def test_urls_components_and_module_pages_are_checked_independently_of_metadata(self):
        for name, page, content, rejected in [
            ("absolute URL", "guide.mdx", "[link](https://identity.service.invalid/admin)", True),
            ("relative URL", "guide.mdx", "[link](//identity.service.invalid/admin)", True),
            ("relative HTML URL", "guide.mdx", '<a href="//identity.service.invalid/admin">link</a>', True),
            ("relative image", "guide.mdx", '<img src="//identity.service.invalid/image.png" />', True),
            ("single label link", "guide.mdx", "[link](//identity/admin)", True),
            ("component URL", "components/Link.tsx", 'const link = "//identity.service.invalid/admin";', True),
            ("valid link", "guide.mdx", "[link](//github.com/example/project)", False),
            ("Bazel labels", "guide.mdx", "bazel run //docs:sync\nbazel test //...\n", False),
            ("private module page", "pages/reference/starlark/modules/unreviewed.mdx", "# Guide", True),
            ("private type page", "pages/reference/starlark/types/unreviewed.result.mdx", "# Type", True),
            (
                "disguised module",
                "pages/reference/starlark/modules/http.mdx",
                '<StarlarkMember signature="unreviewed.fn()">',
                True,
            ),
            (
                "unreviewed linked root catalog row",
                "MODULES.md",
                "| [`unreviewed`](#unreviewed) | Experimental |",
                True,
            ),
            (
                "unreviewed compact linked catalog row",
                "pages/reference/starlark/catalog.mdx",
                "|[`unreviewed`](#unreviewed)|Experimental|",
                True,
            ),
            (
                "reviewed linked catalog row",
                "pages/reference/starlark/catalog.mdx",
                "| [`http`](#http) | Experimental |",
                False,
            ),
            (
                "unreviewed linked catalog family",
                "pages/reference/starlark/catalog.mdx",
                "| [`new_<name> (named family)`](#new_-named-instances) | Experimental |",
                True,
            ),
            ("unreviewed root catalog row", "MODULES.md", "| `unreviewed` | Experimental |", True),
            (
                "unreviewed compact catalog row",
                "pages/reference/starlark/catalog.mdx",
                "|`unreviewed`|Experimental|",
                True,
            ),
            (
                "unreviewed spaced catalog row",
                "pages/reference/starlark/catalog.mdx",
                "\t|\t`unreviewed`\t|\tExperimental\t|  ",
                True,
            ),
            ("unreviewed catalog row", "pages/reference/starlark/catalog.mdx", "| `unreviewed` | Experimental |", True),
            (
                "unreviewed catalog family",
                "pages/reference/starlark/catalog.mdx",
                "| `new_<name> (named family)` | Experimental |",
                True,
            ),
            ("reviewed catalog row", "pages/reference/starlark/catalog.mdx", "| `http` | Experimental |", False),
            ("core module", "pages/reference/starlark/modules/json.mdx", "# JSON", False),
            ("core type", "pages/reference/starlark/types/result.mdx", "# Result", False),
        ]:
            with self.subTest(name=name), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                write(root, page, content)
                reference = write(root, "reference.json", '{"maestroModules":[{"name":"http"}]}')
                errors, _ = SCOPE(
                    [root],
                    reference,
                    {"modules": {"http": "http"}, "catalog_registrations": ["http"], "external_hosts": ["github.com"]},
                )
                self.assertEqual(bool(errors), rejected, errors)


if __name__ == "__main__":
    unittest.main()
