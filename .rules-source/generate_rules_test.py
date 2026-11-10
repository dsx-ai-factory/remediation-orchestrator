# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import importlib.util
import os
import shutil
import sys
import tempfile
import textwrap
import unittest
from unittest import mock
from pathlib import Path


RULES_SOURCE_DIR = Path(__file__).resolve().parent
if str(RULES_SOURCE_DIR) not in sys.path:
    sys.path.insert(0, str(RULES_SOURCE_DIR))

import rules_generator
import rules_render


def load_entrypoint_module():
    module_path = RULES_SOURCE_DIR / "generate-rules.py"
    spec = importlib.util.spec_from_file_location("generate_rules_entrypoint", module_path)
    module = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(module)
    return module


class RulesTestCase(unittest.TestCase):
    def setUp(self):
        self.entrypoint = load_entrypoint_module()
        self.generator = rules_generator
        self.render = rules_render

    def make_repo(self, source_files):
        temp_dir = tempfile.TemporaryDirectory()
        repo_root = Path(temp_dir.name)
        source_dir = repo_root / ".rules-source"
        source_dir.mkdir(parents=True)
        for name, content in source_files.items():
            (source_dir / name).parent.mkdir(parents=True, exist_ok=True)
            (source_dir / name).write_text(textwrap.dedent(content).strip() + "\n", encoding="utf-8")
        self.copy_supporting_source_templates(source_dir, set(source_files))
        return temp_dir, repo_root

    def copy_supporting_source_templates(self, source_dir: Path, provided_names):
        # Only the root template is a non-rule supporting file the generator
        # needs present in a fixture. Every other source rule renders its own tool
        # outputs, so it must not be copied into a fixture that provides its own
        # rule set, or those outputs would leak into the expected manifest.
        for source_path in RULES_SOURCE_DIR.glob("*.md"):
            if source_path.name in provided_names:
                continue
            if source_path.name != rules_generator.ROOT_SOURCE:
                continue
            shutil.copy(source_path, source_dir / source_path.name)

    def copy_repo_rule_sources(self, repo_root: Path):
        source_dir = repo_root / ".rules-source"
        source_dir.mkdir(parents=True, exist_ok=True)
        for source_path in RULES_SOURCE_DIR.glob("*.md"):
            shutil.copy(source_path, source_dir / source_path.name)
        shutil.copytree(RULES_SOURCE_DIR / "skills", source_dir / "skills")


class RenderHelpersTest(RulesTestCase):
    def test_cursor_frontmatter_renders_globs(self):
        frontmatter = {
            "description": "sample rule",
            "patterns": ["sdk/**/*.go", "sdk/**/*.ts"],
            "alwaysApply": False,
        }

        rendered = self.render.generate_cursor_frontmatter(frontmatter)

        self.assertIn("description: sample rule", rendered)
        self.assertIn("globs: sdk/**/*.go, sdk/**/*.ts", rendered)
        self.assertIn("alwaysApply: false", rendered)

    def test_claude_frontmatter_renders_paths(self):
        frontmatter = {
            "description": "sample rule",
            "patterns": ["sdk/**/*.go", "sdk/**/*.ts"],
            "alwaysApply": False,
        }

        rendered = self.render.generate_claude_frontmatter(frontmatter)

        self.assertIn("description: sample rule", rendered)
        self.assertIn("paths:", rendered)
        self.assertIn('  - "sdk/**/*.go"', rendered)
        self.assertIn('  - "sdk/**/*.ts"', rendered)
        self.assertIn("alwaysApply: false", rendered)

    def test_claude_frontmatter_paths_starting_with_glob_parse_as_yaml(self):
        frontmatter = {"description": "sample rule", "patterns": ["**/*.go", "**/*.sql"]}

        rendered = self.render.generate_claude_frontmatter(frontmatter)
        parsed, _ = self.generator.parse_frontmatter(f"{rendered}\nbody\n")

        self.assertEqual(parsed["paths"], ["**/*.go", "**/*.sql"])

    def test_render_rule_replaces_placeholders(self):
        rule = self.generator.SourceRule(
            source_path=Path("sample-rule.md"),
            frontmatter={"description": "{{TOOL}} desc", "patterns": ["{{TOOL_DIR}}/rules/*{{TOOL_EXT}}"]},
            body="Use {{TOOL}} from {{TOOL_DIR}} with {{TOOL_EXT}}.",
        )

        cursor_frontmatter, cursor_body = self.render.render_rule(rule, self.generator.CURSOR_SPEC)
        claude_frontmatter, claude_body = self.render.render_rule(rule, self.generator.CLAUDE_SPEC)

        self.assertEqual(cursor_frontmatter["description"], "Cursor desc")
        self.assertEqual(cursor_frontmatter["patterns"], [".cursor/rules/*.mdc"])
        self.assertEqual(cursor_body, "Use Cursor from .cursor with .mdc.")

        self.assertEqual(claude_frontmatter["description"], "claude desc")
        self.assertEqual(claude_frontmatter["patterns"], [".claude/rules/*.md"])
        self.assertEqual(claude_body, "Use claude from .claude with .md.")

    def test_expected_outputs_are_sorted_and_owned(self):
        temp_dir, repo_root = self.make_repo(
            {
                "b-rule.md": """
                    ---
                    description: b rule
                    patterns:
                      - src/**/*.ts
                    ---
                    # Rule B
                """,
                "a-rule.md": """
                    ---
                    description: a rule
                    patterns:
                      - src/**/*.go
                    ---
                    # Rule A
                """,
            }
        )
        try:
            outputs = self.generator.build_expected_outputs(repo_root, self.generator.load_repo_source_rules(repo_root))
            tool_outputs = [output.relative_path for output in outputs if output.ownership in {"claude", "cursor"}]
            self.assertEqual(
                tool_outputs,
                [
                    ".claude/rules/a-rule.md",
                    ".claude/rules/b-rule.md",
                    ".cursor/rules/a-rule.mdc",
                    ".cursor/rules/b-rule.mdc",
                ],
            )
            ownership = {output.relative_path: output.ownership for output in outputs}
            self.assertEqual(ownership[".cursor/rules/a-rule.mdc"], "cursor")
            self.assertEqual(ownership[".claude/rules/a-rule.md"], "claude")
        finally:
            temp_dir.cleanup()


class EntryPointTest(RulesTestCase):
    def test_resolve_repo_root_prefers_workspace_dir(self):
        with mock.patch.dict("os.environ", {"BUILD_WORKSPACE_DIRECTORY": "/tmp/workspace"}, clear=False):
            self.assertEqual(self.entrypoint.resolve_repo_root(Path("/tmp/script-dir")), Path("/tmp/workspace"))

    def test_resolve_repo_root_defaults_to_parent_dir(self):
        with mock.patch.dict("os.environ", {}, clear=True):
            self.assertEqual(self.entrypoint.resolve_repo_root(Path("/tmp/repo/.rules-source")), Path("/tmp/repo"))


class GenerateRulesEndToEndTest(RulesTestCase):
    def test_generate_all_generates_cursor_and_claude_outputs(self):
        temp_dir, repo_root = self.make_repo(
            {
                "sample-rule.md": """
                    ---
                    description: sample rule
                    patterns:
                      - sdk/**/*.go
                    ---
                    # Sample Rule

                    Use {{TOOL}} for navigation.
                """,
            }
        )
        try:
            self.generator.generate_all(repo_root)

            cursor_output = (repo_root / ".cursor" / "rules" / "sample-rule.mdc").read_text(encoding="utf-8")
            claude_output = (repo_root / ".claude" / "rules" / "sample-rule.md").read_text(encoding="utf-8")

            self.assertIn("globs: sdk/**/*.go", cursor_output)
            self.assertIn("Use Cursor for navigation.", cursor_output)
            self.assertIn("paths:", claude_output)
            self.assertIn("Use claude for navigation.", claude_output)
        finally:
            temp_dir.cleanup()

    def test_generate_all_skips_readme_source(self):
        temp_dir, repo_root = self.make_repo(
            {
                "README.md": "# source\n",
                "sample-rule.md": """
                    ---
                    description: sample rule
                    patterns:
                      - sdk/**/*.go
                    ---
                    # Sample Rule
                """,
            }
        )
        try:
            self.generator.generate_all(repo_root)
            self.assertFalse((repo_root / ".cursor" / "rules" / "README.mdc").exists())
            self.assertFalse((repo_root / ".claude" / "rules" / "README.md").exists())
        finally:
            temp_dir.cleanup()

    def test_repo_fixture_generates_current_cursor_and_claude_rules(self):
        temp_dir = tempfile.TemporaryDirectory()
        repo_root = Path(temp_dir.name)
        self.copy_repo_rule_sources(repo_root)

        try:
            self.generator.generate_all(repo_root)
            expected_outputs = {
                ".cursor/rules/atlassian-module.mdc",
                ".cursor/rules/helm-deployment.mdc",
                ".cursor/rules/insights-module.mdc",
                ".cursor/rules/maestro-cluster-id-sunset.mdc",
                ".cursor/rules/maestro-go-rules.mdc",
                ".cursor/rules/maestro-html-rules.mdc",
                ".cursor/rules/maestro-js-ts-rules.mdc",
                ".cursor/rules/maestro-kubernetes-node-identity.mdc",
                ".cursor/rules/maestro-runbooks.mdc",
                ".cursor/rules/maestro-sql-rules.mdc",
                ".cursor/rules/touchless-layers.mdc",
                ".claude/rules/atlassian-module.md",
                ".claude/rules/helm-deployment.md",
                ".claude/rules/insights-module.md",
                ".claude/rules/maestro-cluster-id-sunset.md",
                ".claude/rules/maestro-go-rules.md",
                ".claude/rules/maestro-html-rules.md",
                ".claude/rules/maestro-js-ts-rules.md",
                ".claude/rules/maestro-kubernetes-node-identity.md",
                ".claude/rules/maestro-runbooks.md",
                ".claude/rules/maestro-sql-rules.md",
                ".claude/rules/touchless-layers.md",
            }
            actual_outputs = {
                path.relative_to(repo_root).as_posix() for path in (repo_root / ".cursor" / "rules").glob("*.mdc")
            }
            actual_outputs.update(
                path.relative_to(repo_root).as_posix() for path in (repo_root / ".claude" / "rules").glob("*.md")
            )
            self.assertEqual(actual_outputs, expected_outputs)
        finally:
            temp_dir.cleanup()

    def test_repo_root_agents_has_no_skill_index(self):
        temp_dir = tempfile.TemporaryDirectory()
        repo_root = Path(temp_dir.name)
        self.copy_repo_rule_sources(repo_root)

        try:
            self.generator.generate_all(repo_root)
            root_agents = (repo_root / "AGENTS.md").read_text(encoding="utf-8")
            self.assertIn("# Remediation Orchestrator Instructions", root_agents)
            self.assertNotIn("$maestro-go-rules", root_agents)
        finally:
            temp_dir.cleanup()

    def test_repo_skills_generate_for_claude_and_codex(self):
        temp_dir = tempfile.TemporaryDirectory()
        repo_root = Path(temp_dir.name)
        self.copy_repo_rule_sources(repo_root)

        try:
            self.generator.generate_all(repo_root)
            source_skills = {path.name for path in (RULES_SOURCE_DIR / "skills").iterdir() if path.is_dir()}
            claude_skills = {path.name for path in (repo_root / ".claude" / "skills").iterdir()}
            codex_skills = {path.name for path in (repo_root / ".agents" / "skills").iterdir()}

            self.assertEqual(claude_skills, source_skills)
            self.assertTrue(source_skills <= codex_skills)
        finally:
            temp_dir.cleanup()


class GenerateSkillsTest(RulesTestCase):
    SAMPLE_SKILL = {
        "skills/sample-skill/SKILL.md": """
            ---
            description: Use when testing skills
            allowed-tools: Bash, Read
            ---
            # Sample Skill

            Read `template.md`.
        """,
        "skills/sample-skill/template.md": "# Template\n",
        "skills/sample-skill/agents/openai.yaml": "interface:\n  display_name: Sample\n",
        "skills/sample-skill/scripts/run.rb": "puts 'hi'\n",
    }

    def test_generate_all_writes_source_skill_for_claude_and_codex(self):
        temp_dir, repo_root = self.make_repo(self.SAMPLE_SKILL)
        try:
            script = repo_root / ".rules-source" / "skills" / "sample-skill" / "scripts" / "run.rb"
            script.chmod(0o755)

            self.generator.generate_all(repo_root)

            claude_dir = repo_root / ".claude" / "skills" / "sample-skill"
            codex_dir = repo_root / ".agents" / "skills" / "sample-skill"
            claude_skill = (claude_dir / "SKILL.md").read_text(encoding="utf-8")
            codex_skill = (codex_dir / "SKILL.md").read_text(encoding="utf-8")

            for content in (claude_skill, codex_skill):
                self.assertTrue(content.startswith('---\nname: sample-skill\ndescription: "Use when testing skills"\n'))
                self.assertIn("<!-- Generated file: ", content)
                self.assertIn("Read `template.md`.", content)
            self.assertIn('allowed-tools: "Bash, Read"', claude_skill)
            self.assertNotIn("allowed-tools", codex_skill)

            for skill_dir in (claude_dir, codex_dir):
                self.assertEqual((skill_dir / "template.md").read_text(encoding="utf-8"), "# Template\n")
                self.assertTrue(os.access(skill_dir / "scripts" / "run.rb", os.X_OK))
            self.assertTrue((codex_dir / "agents" / "openai.yaml").exists())
            self.assertFalse((claude_dir / "agents").exists())
        finally:
            temp_dir.cleanup()

    def test_generate_all_removes_skill_without_source(self):
        temp_dir, repo_root = self.make_repo(self.SAMPLE_SKILL)
        try:
            for skills_dir in (".claude/skills", ".agents/skills"):
                old_script = repo_root / skills_dir / "old-skill" / "scripts" / "old.rb"
                old_script.parent.mkdir(parents=True)
                old_script.write_text("puts 'old'\n", encoding="utf-8")

            self.generator.generate_all(repo_root)

            self.assertFalse((repo_root / ".claude" / "skills" / "old-skill").exists())
            self.assertFalse((repo_root / ".agents" / "skills" / "old-skill").exists())
            self.assertTrue((repo_root / ".claude" / "skills" / "sample-skill" / "SKILL.md").exists())
        finally:
            temp_dir.cleanup()

    def test_source_skill_cannot_share_a_rule_skill_name(self):
        temp_dir, repo_root = self.make_repo(
            {
                "sample-skill.md": """
                    ---
                    description: sample rule
                    patterns:
                      - src/**/*.go
                    codex_skill: true
                    ---
                    # Sample Rule
                """,
                **self.SAMPLE_SKILL,
            }
        )
        try:
            with self.assertRaisesRegex(ValueError, "sample-skill"):
                self.generator.generate_all(repo_root)
        finally:
            temp_dir.cleanup()


if __name__ == "__main__":
    unittest.main()
