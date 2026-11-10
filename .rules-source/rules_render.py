# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Rendering helpers for Cursor, Claude, and Codex outputs."""

import json
from pathlib import Path
from typing import Any, Dict, List, Sequence, Tuple

from rules_generator import (
    CLAUDE_SKILLS_DIR,
    CLAUDE_SPEC,
    CODEX_MAX_PROJECT_BYTES,
    CODEX_ONLY_SKILL_DIR,
    CODEX_SKILLS_DIR,
    CODEX_SPEC,
    CURSOR_SPEC,
    ROOT_SOURCE,
    SKILL_FILE,
    SKILLS_SOURCE,
    GeneratedOutput,
    SourceRule,
    SourceSkill,
    ToolSpec,
    is_root_template,
    make_generated_output,
    normalize_string_list,
    source_rule_sort_key,
)


def replace_placeholders(value: Any, tool: ToolSpec) -> Any:
    """Replace tool placeholders in a string or list entry."""
    if isinstance(value, str):
        return (
            value.replace("{{TOOL}}", tool.name)
            .replace("{{TOOL_DIR}}", tool.tool_dir)
            .replace("{{TOOL_EXT}}", tool.extension)
        )
    return value


def render_rule(rule: SourceRule, tool: ToolSpec) -> Tuple[Dict[str, Any], str]:
    """Render frontmatter and body for a specific tool."""
    frontmatter: Dict[str, Any] = {}
    for key, value in rule.frontmatter.items():
        if isinstance(value, list):
            frontmatter[key] = [replace_placeholders(item, tool) for item in value]
        else:
            frontmatter[key] = replace_placeholders(value, tool)

    body = replace_placeholders(rule.body, tool)
    return frontmatter, body


def generate_cursor_frontmatter(frontmatter: Dict[str, Any]) -> str:
    """Convert unified frontmatter to Cursor frontmatter."""
    lines = ["---"]
    if "description" in frontmatter:
        lines.append(f"description: {frontmatter['description']}")

    if "patterns" in frontmatter:
        patterns = frontmatter["patterns"]
        globs_value = ", ".join(patterns) if isinstance(patterns, list) else patterns
        lines.append(f"globs: {globs_value}")

    for key, value in frontmatter.items():
        if key not in ("description", "patterns", "codex_skill"):
            lines.append(f"{key}: {str(value).lower() if isinstance(value, bool) else value}")

    lines.append("---")
    return "\n".join(lines)


def generate_claude_frontmatter(frontmatter: Dict[str, Any]) -> str:
    """Convert unified frontmatter to Claude frontmatter."""
    lines = ["---"]
    if "description" in frontmatter:
        lines.append(f"description: {frontmatter['description']}")

    if "patterns" in frontmatter:
        patterns = frontmatter["patterns"]
        if isinstance(patterns, list):
            lines.append("paths:")
            for pattern in patterns:
                lines.append(f"  - {json.dumps(pattern)}")
        else:
            lines.append(f"paths:\n  - {json.dumps(patterns)}")

    for key, value in frontmatter.items():
        if key not in ("description", "patterns", "codex_skill"):
            lines.append(f"{key}: {str(value).lower() if isinstance(value, bool) else value}")

    lines.append("---")
    return "\n".join(lines)


TOOL_FRONTMATTER_RENDERERS = {
    CURSOR_SPEC.name: generate_cursor_frontmatter,
    CLAUDE_SPEC.name: generate_claude_frontmatter,
}


def build_tool_output(repo_root: Path, rule: SourceRule, tool: ToolSpec, output_dir: Path) -> GeneratedOutput:
    """Render a single Cursor or Claude output file."""
    frontmatter, body = render_rule(rule, tool)
    rendered_frontmatter = TOOL_FRONTMATTER_RENDERERS[tool.name](frontmatter)

    output_content = f"{rendered_frontmatter}\n{body}\n"
    output_path = output_dir / f"{rule.source_path.stem}{tool.extension}"
    return make_generated_output(repo_root, output_path, output_content, ownership=tool.name.lower())


def is_codex_skill_rule(rule: SourceRule) -> bool:
    """Return whether a source rule should become a Codex skill."""
    return rule.frontmatter.get("codex_skill") is True and not is_root_template(rule)


def codex_skill_rules(source_rules: Sequence[SourceRule]) -> List[SourceRule]:
    """Return Codex skill source rules in deterministic order."""
    return sorted((rule for rule in source_rules if is_codex_skill_rule(rule)), key=source_rule_sort_key)


def generated_file_notice(relative_target: str) -> str:
    """Standard generated-file notice."""
    return (
        f"<!-- Generated file: {relative_target}. "
        "Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->"
    )


def render_codex_body(rule: SourceRule) -> str:
    """Render markdown body content for Codex outputs."""
    _, body = render_rule(rule, CODEX_SPEC)
    return body


def render_codex_skill_description(rule: SourceRule) -> str:
    """Build the Codex skill trigger description from rule metadata."""
    description = str(rule.frontmatter.get("description", "")).strip()
    patterns = normalize_string_list(rule.frontmatter.get("patterns"))
    scope = ", ".join(patterns)
    if description and scope:
        return f"Use when working on files matching {scope}. Applies {description}."
    if description:
        return f"Use when the task needs {description}."
    if scope:
        return f"Use when working on files matching {scope}."
    return f"Use when working with guidance from .rules-source/{rule.source_name}."


def render_codex_skill(rule: SourceRule, relative_target: str) -> str:
    """Render a Codex SKILL.md file from one source rule."""
    skill_name = rule.source_path.stem
    metadata = "\n".join(
        [
            "---",
            f"name: {skill_name}",
            f"description: {json.dumps(render_codex_skill_description(rule))}",
            "---",
        ]
    )
    body = render_codex_body(rule)
    sections = [
        metadata,
        generated_file_notice(relative_target),
        f"<!-- Source: .rules-source/{rule.source_name} -->\n{body.strip()}",
    ]
    return "\n\n".join(section for section in sections if section) + "\n"


def render_root_agents(root_rule: SourceRule) -> str:
    """Render the repo-root AGENTS.md file."""
    notice = generated_file_notice("AGENTS.md")
    content = f"{notice}\n\n{render_codex_body(root_rule).strip()}\n"
    encoded = content.encode("utf-8")
    if len(encoded) > CODEX_MAX_PROJECT_BYTES:
        raise ValueError(
            f"generated AGENTS.md is {len(encoded)} bytes, which exceeds Codex's default {CODEX_MAX_PROJECT_BYTES}-byte limit"
        )
    return content


def build_codex_outputs(repo_root: Path, source_rules: Sequence[SourceRule]) -> List[GeneratedOutput]:
    """Build repo-root AGENTS.md and generated Codex skills."""
    root_rule = next((rule for rule in source_rules if rule.source_name == ROOT_SOURCE), None)
    if root_rule is None:
        raise ValueError(f"missing required {ROOT_SOURCE} source template")

    skill_rules = codex_skill_rules(source_rules)
    outputs = [
        make_generated_output(
            repo_root,
            repo_root / "AGENTS.md",
            render_root_agents(root_rule),
            ownership="codex-agents",
        ),
    ]

    for rule in skill_rules:
        relative_target = (CODEX_SKILLS_DIR / rule.source_path.stem / SKILL_FILE).as_posix()
        outputs.append(
            make_generated_output(
                repo_root,
                repo_root / relative_target,
                render_codex_skill(rule, relative_target),
                ownership="codex-skills",
            )
        )
    return outputs


SKILL_OUTPUT_TOOLS = (
    (CLAUDE_SPEC, CLAUDE_SKILLS_DIR),
    (CODEX_SPEC, CODEX_SKILLS_DIR),
)


def render_skill_frontmatter(skill: SourceSkill, tool: ToolSpec) -> str:
    """Render SKILL.md frontmatter. Codex reads only name and description, so other keys go to Claude only."""
    lines = [
        "---",
        f"name: {skill.name}",
        f"description: {json.dumps(str(skill.frontmatter.get('description', '')).strip())}",
    ]
    if tool == CLAUDE_SPEC:
        for key, value in skill.frontmatter.items():
            if key not in ("name", "description"):
                lines.append(f"{key}: {json.dumps(value)}")
    lines.append("---")
    return "\n".join(lines)


def render_skill(skill: SourceSkill, tool: ToolSpec, relative_target: str) -> str:
    """Render a SKILL.md file for one tool from a source skill."""
    sections = [
        render_skill_frontmatter(skill, tool),
        generated_file_notice(relative_target),
        f"<!-- Source: .rules-source/{SKILLS_SOURCE}/{skill.name}/{SKILL_FILE} -->\n"
        f"{replace_placeholders(skill.body, tool).strip()}",
    ]
    return "\n\n".join(sections) + "\n"


def build_skill_outputs(
    repo_root: Path, source_skills: Sequence[SourceSkill], source_rules: Sequence[SourceRule]
) -> List[GeneratedOutput]:
    """Build Claude and Codex skill folders from source skills."""
    rule_skill_names = {rule.source_path.stem for rule in codex_skill_rules(source_rules)}
    outputs: List[GeneratedOutput] = []
    for skill in source_skills:
        if skill.name in rule_skill_names:
            raise ValueError(f"skill {skill.name} has the same name as a codex_skill rule")

        for tool, skills_dir in SKILL_OUTPUT_TOOLS:
            ownership = f"{tool.name.lower()}-skills"
            relative_target = (skills_dir / skill.name / SKILL_FILE).as_posix()
            outputs.append(
                make_generated_output(
                    repo_root, repo_root / relative_target, render_skill(skill, tool, relative_target), ownership
                )
            )
            for relative_file in skill.supporting_files:
                if tool != CODEX_SPEC and relative_file.parts[0] == CODEX_ONLY_SKILL_DIR:
                    continue
                source_path = skill.source_dir / relative_file
                outputs.append(
                    make_generated_output(
                        repo_root,
                        repo_root / skills_dir / skill.name / relative_file,
                        source_path.read_text(encoding="utf-8"),
                        ownership,
                        executable=bool(source_path.stat().st_mode & 0o111),
                    )
                )
    return outputs
