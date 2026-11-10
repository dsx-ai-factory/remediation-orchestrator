# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import shutil
import subprocess
import sys
import tempfile
import textwrap
import unittest
from pathlib import Path


RULES_SOURCE_DIR = Path(__file__).resolve().parent
if str(RULES_SOURCE_DIR) not in sys.path:
    sys.path.insert(0, str(RULES_SOURCE_DIR))

import rules_generator
import rules_render
import rules_sync


DEFAULT_SOURCE_README = "# source\n"
DEFAULT_ROOT = """
---
description: root
---
# Root
"""


class CodexGenerationTestCase(unittest.TestCase):
    def setUp(self):
        self.generator = rules_generator
        self.render = rules_render
        self.sync = rules_sync

    def git(self, repo_root: Path, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            ["git", *args],
            cwd=repo_root,
            capture_output=True,
            text=True,
            check=True,
        )

    def commit_all(self, repo_root: Path, message: str):
        self.git(repo_root, "add", "-A")
        self.git(repo_root, "commit", "-qm", message)

    def make_repo(self, source_files):
        temp_dir = tempfile.TemporaryDirectory()
        repo_root = Path(temp_dir.name)
        source_dir = repo_root / ".rules-source"
        source_dir.mkdir(parents=True)
        for name, content in source_files.items():
            (source_dir / name).write_text(textwrap.dedent(content).strip() + "\n", encoding="utf-8")
        self.git(repo_root, "init", "-q")
        self.git(repo_root, "config", "user.name", "Rules Test")
        self.git(repo_root, "config", "user.email", "rules@example.com")
        return temp_dir, repo_root

    def make_codex_repo(self, source_files):
        merged_files = {
            "README.md": DEFAULT_SOURCE_README,
            "root.md": DEFAULT_ROOT,
        }
        merged_files.update(source_files)
        return self.make_repo(merged_files)

    def copy_repo_rule_sources(self, repo_root: Path):
        source_dir = repo_root / ".rules-source"
        source_dir.mkdir(parents=True, exist_ok=True)
        for source_path in RULES_SOURCE_DIR.glob("*.md"):
            shutil.copy(source_path, source_dir / source_path.name)


class CodexRenderHelpersTest(CodexGenerationTestCase):
    def test_cursor_frontmatter_excludes_codex_skill(self):
        frontmatter = {
            "description": "sample rule",
            "patterns": ["sdk/**/*.go", "sdk/**/*.ts"],
            "codex_skill": True,
            "alwaysApply": False,
        }

        rendered = self.render.generate_cursor_frontmatter(frontmatter)

        self.assertIn("description: sample rule", rendered)
        self.assertIn("globs: sdk/**/*.go, sdk/**/*.ts", rendered)
        self.assertIn("alwaysApply: false", rendered)
        self.assertNotIn("codex_skill", rendered)

    def test_claude_frontmatter_excludes_codex_skill(self):
        frontmatter = {
            "description": "sample rule",
            "patterns": ["sdk/**/*.go", "sdk/**/*.ts"],
            "codex_skill": True,
            "alwaysApply": False,
        }

        rendered = self.render.generate_claude_frontmatter(frontmatter)

        self.assertIn("description: sample rule", rendered)
        self.assertIn("paths:", rendered)
        self.assertIn('  - "sdk/**/*.go"', rendered)
        self.assertIn('  - "sdk/**/*.ts"', rendered)
        self.assertIn("alwaysApply: false", rendered)
        self.assertNotIn("codex_skill", rendered)

    def test_codex_skill_rules_are_explicit_and_sorted(self):
        source_rules = [
            self.generator.SourceRule(
                source_path=Path("b-rule.md"),
                frontmatter={"codex_skill": True, "patterns": ["sdk/**/*.ts"]},
                body="B",
            ),
            self.generator.SourceRule(
                source_path=Path("not-a-skill.md"),
                frontmatter={"patterns": ["sdk/**/*.py"]},
                body="N",
            ),
            self.generator.SourceRule(
                source_path=Path("a-rule.md"),
                frontmatter={"codex_skill": True, "patterns": ["sdk/**/*.go"]},
                body="A",
            ),
        ]

        skill_rules = self.render.codex_skill_rules(source_rules)

        self.assertEqual([rule.source_name for rule in skill_rules], ["a-rule.md", "b-rule.md"])

    def test_generated_output_manifest_includes_codex_agents_and_skills(self):
        temp_dir, repo_root = self.make_codex_repo(
            {
                "sample-rule.md": """
                    ---
                    description: sample rule
                    patterns:
                      - sdk/**/*.go
                    codex_skill: true
                    ---
                    # Sample Rule

                    Use repo search before editing.
                """,
            }
        )
        try:
            outputs = self.generator.build_expected_outputs(repo_root, self.generator.load_repo_source_rules(repo_root))
            by_relative_path = {output.relative_path: output for output in outputs}

            self.assertEqual(by_relative_path["AGENTS.md"].ownership, "codex-agents")
            self.assertEqual(
                by_relative_path[".agents/skills/sample-rule/SKILL.md"].ownership,
                "codex-skills",
            )
            self.assertNotIn(".codex/README.md", by_relative_path)
            self.assertNotIn("sdk/AGENTS.md", by_relative_path)
        finally:
            temp_dir.cleanup()

    def test_codex_skill_metadata_is_first(self):
        rule = self.generator.SourceRule(
            source_path=Path("sample-rule.md"),
            frontmatter={
                "description": "sample rule",
                "patterns": ["sdk/**/*.go"],
                "codex_skill": True,
            },
            body="# Sample Rule\n\nUse repo search before editing.",
        )

        rendered = self.render.render_codex_skill(rule, ".agents/skills/sample-rule/SKILL.md")

        self.assertTrue(rendered.startswith("---\nname: sample-rule\ndescription: "))
        self.assertIn(
            'description: "Use when working on files matching sdk/**/*.go. Applies sample rule."',
            rendered,
        )
        self.assertLess(rendered.index("---\n\n<!-- Generated file:"), rendered.index("# Sample Rule"))
        self.assertIn("<!-- Source: .rules-source/sample-rule.md -->", rendered)

    def test_generated_file_detection_allows_notice_after_skill_metadata(self):
        temp_dir = tempfile.TemporaryDirectory()
        temp_path = Path(temp_dir.name)
        generated_skill = temp_path / "SKILL.md"
        generated_skill.write_text(
            textwrap.dedent(
                """
                ---
                name: sample
                description: sample
                ---

                <!-- Generated file: .agents/skills/sample/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->
                """
            ).strip()
            + "\n",
            encoding="utf-8",
        )
        custom_skill = temp_path / "manual-SKILL.md"
        custom_skill.write_text("---\nname: manual\ndescription: manual\n---\n", encoding="utf-8")

        try:
            self.assertTrue(self.sync.has_generated_file_notice(generated_skill))
            self.assertFalse(self.sync.has_generated_file_notice(custom_skill))
        finally:
            temp_dir.cleanup()


class CodexGenerationEndToEndTest(CodexGenerationTestCase):
    def test_generate_all_keeps_cursor_and_claude_outputs_and_skips_root(self):
        temp_dir, repo_root = self.make_codex_repo(
            {
                "sample-rule.md": """
                    ---
                    description: sample rule
                    patterns:
                      - sdk/**/*.go
                    codex_skill: true
                    ---
                    # Sample Rule

                    Use {{TOOL}} for navigation.
                """,
            }
        )
        try:
            self.generator.generate_all(repo_root)

            cursor_output = (repo_root / ".cursor" / "rules" / "sample-rule.mdc").read_text(encoding="utf-8")
            self.assertIn("globs: sdk/**/*.go", cursor_output)
            self.assertIn("Use Cursor for navigation.", cursor_output)
            self.assertNotIn("codex_skill", cursor_output)

            claude_output = (repo_root / ".claude" / "rules" / "sample-rule.md").read_text(encoding="utf-8")
            self.assertIn("paths:", claude_output)
            self.assertIn("Use claude for navigation.", claude_output)
            self.assertNotIn("codex_skill", claude_output)

            skill_output = (repo_root / ".agents" / "skills" / "sample-rule" / "SKILL.md").read_text(encoding="utf-8")
            self.assertIn("Use Codex for navigation.", skill_output)

            self.assertFalse((repo_root / ".cursor" / "rules" / "root.mdc").exists())
            self.assertFalse((repo_root / ".claude" / "rules" / "root.md").exists())
        finally:
            temp_dir.cleanup()

    def test_codex_outputs_include_small_root_agents_and_skills(self):
        temp_dir, repo_root = self.make_codex_repo(
            {
                "a-rule.md": """
                    ---
                    description: a rule
                    patterns:
                      - sdk/**/*.go
                    codex_skill: true
                    ---
                    # A Rule

                    First body.
                """,
                "b-rule.md": """
                    ---
                    description: b rule
                    patterns:
                      - sdk/**/*.ts
                    codex_skill: true
                    ---
                    # B Rule

                    Second body.
                """,
            }
        )
        try:
            outputs = self.generator.build_expected_outputs(repo_root, self.generator.load_repo_source_rules(repo_root))
            expected_paths = {output.relative_path for output in outputs}

            self.assertIn("AGENTS.md", expected_paths)
            self.assertIn(".agents/skills/a-rule/SKILL.md", expected_paths)
            self.assertIn(".agents/skills/b-rule/SKILL.md", expected_paths)
            self.assertNotIn(".codex/README.md", expected_paths)
            self.assertFalse(any(path.startswith("src/") and path.endswith("/AGENTS.md") for path in expected_paths))

            self.generator.write_generated_outputs(outputs)

            root_agents = (repo_root / "AGENTS.md").read_text(encoding="utf-8")
            self.assertNotIn("$a-rule", root_agents)
            self.assertNotIn("$b-rule", root_agents)
            self.assertNotIn("# A Rule", root_agents)
            self.assertNotIn("# B Rule", root_agents)

            a_skill = (repo_root / ".agents" / "skills" / "a-rule" / "SKILL.md").read_text(encoding="utf-8")
            b_skill = (repo_root / ".agents" / "skills" / "b-rule" / "SKILL.md").read_text(encoding="utf-8")
            self.assertIn("# A Rule", a_skill)
            self.assertNotIn("# B Rule", a_skill)
            self.assertIn("# B Rule", b_skill)
            self.assertNotIn("# A Rule", b_skill)
        finally:
            temp_dir.cleanup()

    def test_check_fails_on_stale_generated_skill(self):
        temp_dir, repo_root = self.make_codex_repo(
            {
                "sample-rule.md": """
                    ---
                    description: sample rule
                    patterns:
                      - sdk/**/*.go
                    codex_skill: true
                    ---
                    # Sample Rule

                    Use repo search before editing.
                """,
            }
        )
        try:
            self.generator.generate_all(repo_root)
            stale_skill = repo_root / ".agents" / "skills" / "stale-rule" / "SKILL.md"
            stale_skill.parent.mkdir(parents=True)
            stale_skill.write_text(
                textwrap.dedent(
                    """
                    ---
                    name: stale-rule
                    description: stale rule
                    ---

                    <!-- Generated file: .agents/skills/stale-rule/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->
                    """
                ).strip()
                + "\n",
                encoding="utf-8",
            )
            self.commit_all(repo_root, "baseline with stale skill")

            with self.assertRaisesRegex(
                ValueError,
                "stale generated output: .agents/skills/stale-rule/SKILL.md",
            ):
                self.generator.check_all(repo_root)
        finally:
            temp_dir.cleanup()

    def test_generate_all_removes_stale_generated_skill(self):
        temp_dir, repo_root = self.make_codex_repo(
            {
                "sample-rule.md": """
                    ---
                    description: sample rule
                    patterns:
                      - sdk/**/*.go
                    codex_skill: true
                    ---
                    # Sample Rule

                    Use repo search before editing.
                """,
            }
        )
        try:
            self.generator.generate_all(repo_root)
            stale_skill = repo_root / ".agents" / "skills" / "stale-rule" / "SKILL.md"
            stale_skill.parent.mkdir(parents=True)
            stale_skill.write_text(
                textwrap.dedent(
                    """
                    ---
                    name: stale-rule
                    description: stale rule
                    ---

                    <!-- Generated file: .agents/skills/stale-rule/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->
                    """
                ).strip()
                + "\n",
                encoding="utf-8",
            )

            self.generator.generate_all(repo_root)

            self.assertFalse(stale_skill.exists())
            self.assertTrue((repo_root / ".agents" / "skills" / "sample-rule" / "SKILL.md").exists())
        finally:
            temp_dir.cleanup()

    def test_generate_all_removes_skill_without_source(self):
        temp_dir, repo_root = self.make_codex_repo(
            {
                "sample-rule.md": """
                    ---
                    description: sample rule
                    patterns:
                      - sdk/**/*.go
                    codex_skill: true
                    ---
                    # Sample Rule

                    Use repo search before editing.
                """,
            }
        )
        try:
            manual_skill = repo_root / ".agents" / "skills" / "manual" / "SKILL.md"
            manual_skill.parent.mkdir(parents=True)
            manual_skill.write_text("---\nname: manual\ndescription: manual\n---\n", encoding="utf-8")

            self.generator.generate_all(repo_root)

            self.assertFalse(manual_skill.exists())
        finally:
            temp_dir.cleanup()

    def test_repo_sources_generate_tool_neutral_codex_skills(self):
        temp_dir = tempfile.TemporaryDirectory()
        repo_root = Path(temp_dir.name)
        self.git(repo_root, "init", "-q")
        self.git(repo_root, "config", "user.name", "Rules Test")
        self.git(repo_root, "config", "user.email", "rules@example.com")
        self.copy_repo_rule_sources(repo_root)

        try:
            self.generator.generate_all(repo_root)
            go_skill = (repo_root / ".agents" / "skills" / "maestro-go-rules" / "SKILL.md").read_text(encoding="utf-8")
            runbooks_skill = (repo_root / ".agents" / "skills" / "maestro-runbooks" / "SKILL.md").read_text(
                encoding="utf-8"
            )

            for content in (go_skill, runbooks_skill):
                self.assertNotIn("mdc:", content)

            self.assertNotIn("code completion", go_skill)
            self.assertNotIn("documentation preview", go_skill)
            self.assertNotIn('"Go to Definition"', go_skill)
            self.assertNotIn("type information display", go_skill)
            self.assertIn("Prefer concrete edits over speculative scaffolding", go_skill)
        finally:
            temp_dir.cleanup()

    def test_root_agents_stays_under_default_codex_instruction_cap(self):
        temp_dir = tempfile.TemporaryDirectory()
        repo_root = Path(temp_dir.name)
        self.git(repo_root, "init", "-q")
        self.git(repo_root, "config", "user.name", "Rules Test")
        self.git(repo_root, "config", "user.email", "rules@example.com")
        self.copy_repo_rule_sources(repo_root)

        try:
            self.generator.generate_all(repo_root)
            agents_path = repo_root / "AGENTS.md"
            root_agents = agents_path.read_text(encoding="utf-8")

            self.assertLess(len(agents_path.read_bytes()), self.generator.CODEX_MAX_PROJECT_BYTES)
            self.assertNotIn("# Maestro Go Development Guidelines", root_agents)
        finally:
            temp_dir.cleanup()


if __name__ == "__main__":
    unittest.main()
