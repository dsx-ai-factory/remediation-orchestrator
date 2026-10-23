# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check validation of literal TOML composition for chart-managed configuration.

The chart test runner uses these cases to enforce module-only extension fragments
and additive merging without replacing existing values. Operator-document errors
and extension conflicts must identify the responsible input without exposing values.
"""

import json

from nrotest.chart import BASE, LOCAL, PROD, ChartTest, query
from nrotest.helpers import check, has, lacks

OPERATOR_INVALID = "config.toml, config.extraToml and the chart-generated temporal_ui_base_url and [[environments]] settings do not form a valid TOML document"


def config_conflict(s, overrides, extension, key, owner):
    """Expect extension's configToml to conflict at key with owner, disclosing neither value."""
    s.neg(
        overrides,
        "extensions." + extension + ".configToml conflicts at " + key + ": value differs from the one set by " + owner,
    )
    output = s.result.stdout + s.result.stderr
    has(
        output,
        "conflicts at " + key + ": value differs from the one set by " + owner + "\n",
        "conflict must name its owner",
    )
    lacks(output, "sensitive-operator-value", "config conflict error disclosed an operator value")
    lacks(output, "sensitive-extension-value", "config conflict error disclosed an extension value")


def with_extension(overrides):
    """overrides plus an unrelated, valid extension fragment."""
    return query(["jq", '.extensions = {a: {configToml: "[modules.audit]\\nenabled = true"}}'], overrides)


def operator_invalid(s, overrides, *, files=BASE):
    """Expect the operator document to fail, alone and with an extension fragment, blaming no extension."""
    for values in [overrides, with_extension(overrides)]:
        s.neg(values, OPERATOR_INVALID, files=files)
        output = s.result.stdout + s.result.stderr
        lacks(output, "extensions.a.configToml", "an invalid operator document was blamed on an extension")
        lacks(output, "sensitive-operator-value", "invalid TOML error disclosed configuration contents")


def operator_valid(s, overrides, filter, *, files=BASE):
    """Render with and without an extension fragment; the parsed config.toml must satisfy filter."""
    for values in [overrides, with_extension(overrides)]:
        s.render(values, files=files)
        s.toml_check(filter)


def test_extension_config_conflicts():
    s = ChartTest()
    # Extension config accepts additions only; conflicts report the extension, the key and the
    # owner of the existing value, never the values themselves.
    OPERATOR = "config.toml or config.extraToml"
    config_conflict(
        s,
        '{"config":{"toml":"[modules.relay]\\nendpoint = \\"sensitive-operator-value\\""},"extensions":{"a":{"configToml":"[modules.relay]\\nendpoint = \\"sensitive-extension-value\\""}}}',
        "a",
        "modules.relay.endpoint",
        OPERATOR,
    )
    for value in ["9200", "9100.0", '"9100"', "true", "[9100]", "{nested = 9100}"]:
        config_conflict(
            s,
            query(
                [
                    "jq",
                    "-cn",
                    "--arg",
                    "value",
                    value,
                    '{config: {toml: "[modules.relay]\\nport = 9100"}, extensions: {a: {configToml: ("[modules.relay]\\nport = " + $value)}}}',
                ]
            ),
            "a",
            "modules.relay.port",
            OPERATOR,
        )
    for overrides, extension, key, owner in [
        (
            '{"config":{"toml":"[modules]\\nrelay = \\"sensitive-operator-value\\""},"extensions":{"a":{"configToml":"[modules.relay]\\nenabled = true"}}}',
            "a",
            "modules.relay",
            OPERATOR,
        ),
        (
            '{"config":{"toml":"[modules.relay]\\npeers = [\\"one\\", \\"two\\"]"},"extensions":{"a":{"configToml":"[modules.relay]\\npeers = [\\"two\\", \\"one\\"]"}}}',
            "a",
            "modules.relay.peers",
            OPERATOR,
        ),
        (
            '{"config":{"toml":"[modules.relay]\\npeers = [\\"one\\", \\"two\\"]"},"extensions":{"a":{"configToml":"[modules.relay]\\npeers = [\\"one\\", \\"two\\", \\"three\\"]"}}}',
            "a",
            "modules.relay.peers",
            OPERATOR,
        ),
        # Two integers that a double cannot tell apart still conflict.
        (
            '{"config":{"toml":"[modules.audit]\\nrevision = 9007199254740993"},"extensions":{"a":{"configToml":"[modules.audit]\\nrevision = 9007199254740992"}}}',
            "a",
            "modules.audit.revision",
            OPERATOR,
        ),
        (
            '{"config":{"extraToml":"[modules.relay]\\nenabled = true"},"extensions":{"a":{"configToml":"[modules.relay]\\nenabled = false"}}}',
            "a",
            "modules.relay.enabled",
            OPERATOR,
        ),
        # An earlier extension (in name order) owns the keys it added, including nested leaves of a table it created.
        (
            '{"extensions":{"zeta":{"configToml":"[modules.relay]\\nenabled = false"},"alpha":{"configToml":"[modules.relay]\\nenabled = true"}}}',
            "zeta",
            "modules.relay.enabled",
            "extensions.alpha.configToml",
        ),
        (
            '{"extensions":{"a":{"configToml":"[modules.relay]\\ntls = \\"sensitive-extension-value\\""},"b":{"configToml":"[modules.relay.tls]\\nenabled = true"}}}',
            "b",
            "modules.relay.tls",
            "extensions.a.configToml",
        ),
        (
            '{"extensions":{"a":{"configToml":"[modules.relay.tls]\\nenabled = true"},"b":{"configToml":"[modules.relay]\\ntls = \\"sensitive-extension-value\\""}}}',
            "b",
            "modules.relay.tls",
            "extensions.a.configToml",
        ),
        (
            '{"extensions":{"a":{"configToml":"[modules.relay.tls]\\nserver_name = \\"sensitive-extension-value\\""},"b":{"configToml":"[modules.relay.tls]\\nserver_name = \\"other\\""}}}',
            "b",
            "modules.relay.tls.server_name",
            "extensions.a.configToml",
        ),
    ]:
        config_conflict(s, overrides, extension, key, owner)


def test_extension_config_scope():
    s = ChartTest()
    # A fragment writes only [modules.<module>] tables: comments, nested module tables, arrays of
    # tables inside a module, spaced headers and dotted keys under modules pass. Any other top-level
    # key, including the generated temporal_ui_base_url and [[environments]], a modules that is not a
    # table and a module that is not a table fail and name the key, never the value. A lone carriage
    # return is not a TOML line break, so that fragment does not parse.
    s.render(
        query(
            [
                "jq",
                "-cn",
                "--arg",
                "toml",
                """# operator notes

[modules.scope_probe]
level = 1
[modules.scope_probe.nested] # trailing comment
name = "inner"
[[modules.scope_probe.items]]
id = 7
[ modules . other_probe ]
flag = true
""",
                '{extensions: {a: {configToml: $toml}, b: {configToml: "modules.dotted_probe.level = 2"}}}',
            ]
        ),
        files=PROD,
    )
    s.toml_check(
        '.modules.scope_probe == {level: 1, nested: {name: "inner"}, items: [{id: 7}]} and .modules.other_probe == {flag: true} and .modules.dotted_probe == {level: 2} and .datacenter == "lint"',
    )
    SCOPE = "outside a [modules.<module>] table; an extension may write only module tables, so put other settings in config.toml or config.extraToml"
    for key, toml in [
        ["env_color", 'env_color = "sensitive-extension-value"'],
        ["secret_token", '# comment\\n\\nsecret_token = "sensitive-extension-value"'],
        ["rbac", '[modules.scope_probe]\\nlevel = 1\\n\\n[rbac]\\ndefault_role = "sensitive-extension-value"'],
        ["rbac", '[modules.scope_probe]\\n[[rbac.group_mappings]]\\ngroup = "sensitive-extension-value"'],
        ["secrets", '[secrets]\\ntoken = "sensitive-extension-value"'],
        ["Error", 'Error = "sensitive-extension-value"'],
        ["temporal_ui_base_url", 'temporal_ui_base_url = "sensitive-extension-value"'],
        [
            "environments",
            '[[environments]]\\nname = "sensitive-extension-value"\\nurl = "https://different.example.com"',
        ],
        ["modules", 'modules = "sensitive-extension-value"'],
        ["modules.scope_probe", '[modules]\\nscope_probe = "sensitive-extension-value"'],
        ["modules.scope_probe", "[[modules.scope_probe]]\\nlevel = 1"],
        ["must", '[modules.scope_probe]\\nlevel = 1\\r[rbac]\\ndefault_role = "sensitive-extension-value"'],
    ]:
        message = (
            "extensions.a.configToml must contain valid TOML"
            if key == "must"
            else "extensions.a.configToml sets " + key + " " + SCOPE
        )
        s.neg(
            json.dumps({"extensions": {"a": {"configToml": toml.replace("\\n", "\n").replace("\\r", "\r")}}}),
            message,
            files=PROD,
        )
        lacks(
            s.result.stdout + s.result.stderr,
            "sensitive-extension-value",
            "a module-only failure disclosed the value",
        )
    s.neg(
        '{"config":{"mode":"database","toml":""},"extensions":{"a":{"configToml":"[modules.relay]\\nenabled = true"}}}',
        "extensions.a.configToml requires chart-managed config.toml",
    )
    s.neg(
        '{"config":{"toml":"","existingConfigMap":"tenant-config"},"extensions":{"a":{"configToml":"[modules.relay]\\nenabled = true"}}}',
        "extensions.a.configToml requires chart-managed config.toml",
    )
    s.neg(
        '{"config":{"mode":"database","toml":""},"extensions":{"a":{"configToml":"# comment\\n[modules.relay]"}}}',
        "extensions.a.configToml requires chart-managed config.toml",
    )

    # Blank and comment-only fragments contribute nothing in external-file or database config modes either.
    for overrides in [
        '{"config":{"mode":"database","toml":""}}',
        '{"config":{"toml":"","existingConfigMap":"tenant-config"}}',
    ]:
        no_fragment = s.render(overrides)
        lacks(no_fragment, "checksum/config:")
        for fragment in ['""', '"# only a comment\\n"', '"  \\n# disabled feature\\n\\n"']:
            s.render(
                query(
                    ["jq", "--argjson", "fragment", fragment, ".extensions = {a: {configToml: $fragment}}"], overrides
                )
            )
            check.true(
                s.out == no_fragment, ("config contribution " + fragment + " changed the render with " + overrides)
            )


def test_operator_config_toml_validation():
    s = ChartTest()
    # The assembled operator document is always parsed: the application rejects repeated keys and
    # table headers, so the chart does too, with or without extension fragments. The message names
    # the operator inputs, never an extension, and withholds the parser text and values.
    for overrides, files in [
        (
            '{"config":{"toml":"[modules.relay]\\nendpoint = \\"sensitive-operator-value\\"\\n[modules.relay]\\nenabled = false"}}',
            BASE,
        ),
        (
            '{"config":{"toml":"token = \\"sensitive-operator-value\\"","extraToml":"token = \\"sensitive-operator-value-2\\""}}',
            BASE,
        ),
        (
            '{"config":{"toml":"[modules.relay]\\nendpoint = \\"sensitive-operator-value\\"","extraToml":"[modules.relay]\\ntimeout = 5"}}',
            BASE,
        ),
        ('{"config":{"extraToml":"sensitive-operator-value = ["}}', BASE),
        ('{"config":{"extraToml":"[environments]\\nlabel = \\"sensitive-operator-value\\""}}', PROD),
    ]:
        operator_invalid(s, overrides, files=files)

    # The chart writes temporal_ui_base_url as a top-level key when temporal.uiUrl is set or
    # temporal.uiProxy.enabled=true. The assembled-document parser rejects the operator setting
    # it again at the top level in any key form, and accepts the same key name inside a table.
    # A table opened at the end of config.toml stays open in extraToml.
    LOCAL_UI = "http://localhost:8080/namespaces/default/"
    PROD_UI = "https://remediation-orchestrator.example.com/temporal/namespaces/remediation-orchestrator/"
    operator_invalid(s, '{"config":{"toml":"temporal_ui_base_url = \\"http://example.com\\""}}', files=LOCAL)
    operator_invalid(s, '{"config":{"extraToml":"temporal_ui_base_url = \\"http://example.com\\""}}', files=PROD)
    for key in [
        "temporal_ui_base_url",
        '"temporal_ui_base_url"',
        "'temporal_ui_base_url'",
        '"temporal\\u005Fui_base_url"',
    ]:
        operator_invalid(
            s,
            query(["jq", "-cn", "--arg", "toml", (key + ' = "sensitive-operator-value"'), "{config: {toml: $toml}}"]),
            files=LOCAL,
        )
        operator_invalid(
            s,
            query(
                ["jq", "-cn", "--arg", "toml", (key + ' = "sensitive-operator-value"'), "{config: {extraToml: $toml}}"]
            ),
            files=PROD,
        )
    for overrides, files in [
        (
            query(
                [
                    "jq",
                    "-cn",
                    "--arg",
                    "toml",
                    ('temporal_ui_base_url = "' + LOCAL_UI + '"'),
                    "{config: {extraToml: $toml}}",
                ]
            ),
            LOCAL,
        ),
        (
            query(
                [
                    "jq",
                    "-cn",
                    "--arg",
                    "toml",
                    ('temporal_ui_base_url = "' + PROD_UI + '"'),
                    "{config: {extraToml: $toml}}",
                ]
            ),
            PROD,
        ),
        ('{"config":{"extraToml":"temporal_ui_base_url.path = \\"sensitive-operator-value\\""}}', LOCAL),
        ('{"config":{"extraToml":"[temporal_ui_base_url]\\npath = \\"sensitive-operator-value\\""}}', PROD),
        ('{"config":{"extraToml":"[[temporal_ui_base_url]]\\npath = \\"sensitive-operator-value\\""}}', LOCAL),
    ]:
        operator_invalid(s, overrides, files=files)

    # Each case renders with and without an unrelated extension fragment (literal and reserialized
    # output), and the parsed config.toml satisfies the filter.
    for key in ["temporal_ui_base_url", '"temporal_ui_base_url"', "'temporal_ui_base_url'"]:
        operator_valid(
            s,
            query(
                [
                    "jq",
                    "-cn",
                    "--arg",
                    "toml",
                    ("[modules.example]" + "\n" + (key + ' = "https://scoped.example.com/"')),
                    "{config: {extraToml: $toml}}",
                ]
            ),
            '.temporal_ui_base_url == "'
            + LOCAL_UI
            + '" and .modules.example.temporal_ui_base_url == "https://scoped.example.com/"',
            files=LOCAL,
        )
        operator_valid(
            s,
            query(
                [
                    "jq",
                    "-cn",
                    "--arg",
                    "toml",
                    ("[modules.example]" + "\n" + (key + ' = "https://scoped.example.com/"')),
                    "{config: {extraToml: $toml}}",
                ]
            ),
            '.temporal_ui_base_url == "'
            + PROD_UI
            + '" and .modules.example.temporal_ui_base_url == "https://scoped.example.com/"',
            files=PROD,
        )
    for overrides, filter, files in [
        (
            '{"config":{"toml":"csp = \\"example-provider\\"\\ndatacenter = \\"local\\"\\n[modules.example]\\nlevel = 1","extraToml":"temporal_ui_base_url = \\"https://scoped.example.com/\\""}}',
            '.temporal_ui_base_url == "'
            + LOCAL_UI
            + '" and .modules.example == {level: 1, temporal_ui_base_url: "https://scoped.example.com/"}',
            LOCAL,
        ),
        (
            query(
                [
                    "jq",
                    "-cn",
                    "--arg",
                    "toml",
                    'basic = """\ntemporal_ui_base_url = "https://scoped.example.com/"\n"""\nliteral = \'\'\'\ntemporal_ui_base_url = "https://scoped.example.com/"\n\'\'\'',
                    "{config: {extraToml: $toml}}",
                ]
            ),
            '.temporal_ui_base_url == "'
            + LOCAL_UI
            + '" and .basic == "temporal_ui_base_url = \\"https://scoped.example.com/\\"\\n" and .literal == .basic',
            LOCAL,
        ),
        # Without a generated URL the operator owns the top-level key; a root key named Error stays valid.
        (
            '{"config":{"extraToml":"temporal_ui_base_url = \\"https://ui.example.com/namespaces/remediation-orchestrator/\\"\\nError = \\"not a parse error\\""}}',
            '.temporal_ui_base_url == "https://ui.example.com/namespaces/remediation-orchestrator/" and .Error == "not a parse error"',
            BASE,
        ),
    ]:
        operator_valid(s, overrides, filter, files=files)
    s.neg(
        '{"extensions":{"a":{"configToml":"sensitive-extension-value = ["}}}',
        "extensions.a.configToml must contain valid TOML",
    )
    lacks(
        s.result.stdout + s.result.stderr,
        "sensitive-extension-value",
        "invalid fragment error disclosed configuration contents",
    )
    for config in ["null", "true", "42", "[]", "{}"]:
        s.neg(
            query(["jq", "-cn", "--argjson", "config", config, "{extensions: {a: {configToml: $config}}}"]),
            "at '/extensions/a/configToml': got ",
        )
