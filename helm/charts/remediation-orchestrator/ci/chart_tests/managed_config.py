# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Check chart-managed file, existing ConfigMap, and database configuration modes.

The chart test runner uses these cases to verify source selection and Pod wiring.
For chart-managed files, literal TOML composition must preserve values and types,
produce deterministic output, and update the Deployment checksum when config changes.
"""

import json

from nrotest.chart import BASE, LOCAL, PROD, SECURE, ChartTest, config_toml, has_env, query
from nrotest.helpers import check, has, lacks, write_text


def config_checksum(text):
    """The checksum/config pod annotation of the main Deployment in text."""
    docs = query(["yq", "-o", "json"], text)
    return query(
        [
            "jq",
            "-ser",
            '.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator") | .spec.template.metadata.annotations["checksum/config"]',
        ],
        docs,
    )


def checksum_count(text):
    return len([line for line in text.splitlines() if line.startswith("        checksum/config:")])


def test_config_sources():
    s = ChartTest()
    base = s.render()
    s.render('{"config":{"mode":"database","toml":""}}', files=LOCAL)
    has_env(s.out, "MAESTRO_CONFIG_FILE", "/etc/remediation-orchestrator/absent/config.toml")
    lacks(s.out, "mountPath: /etc/remediation-orchestrator")
    lacks(s.out, "custom-remediation-orchestrator-config")
    s.render('{"config":{"toml":"","existingConfigMap":"tenant-config"}}', files=LOCAL)
    has(s.out, 'name: "tenant-config"')
    lacks(s.out, "checksum/config:")

    # Numeric-looking Secret, ConfigMap and key names stay strings.
    s.render(
        '{"database":{"existingSecret":"101","connectionStringKey":"102"},"auth":{"dex":{"existingSecret":"103","clientSecretKey":"104"}},"temporal":{"auth":{"mode":"mtls","mtls":{"existingSecret":"105","certKey":"106","keyKey":"107","caKey":"108"}}},"config":{"toml":"","existingConfigMap":"109"}}'
    )
    s.jq_check(
        """
  (.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator") | .spec.template.spec) as $pod
  | ([$pod.containers[0].env[] | select(.valueFrom.secretKeyRef) | .valueFrom.secretKeyRef] | sort_by(.name)) == [{"name": "101", "key": "102"}, {"name": "103", "key": "104"}]
    and ($pod.volumes | map(select(.name == "temporal-tls"))[0].secret | .secretName == "105" and ([.items[].key] == ["106", "107", "108"]))
    and ($pod.volumes | map(select(.name == "config"))[0].configMap.name == "109")
""",
        "numeric-looking names must render as strings",
    )
    s.render('{"temporal":{"auth":{"mode":"apiKey","apiKey":{"existingSecret":"110","key":"111"}}}}')
    s.jq_check(
        """
  [.[] | select(.kind == "Deployment" and .metadata.name == "custom-remediation-orchestrator") | .spec.template.spec.containers[0].env[]
    | select(.name == "MAESTRO_TEMPORAL_API_KEY") | .valueFrom.secretKeyRef] == [{"name": "110", "key": "111"}]
""",
        "numeric-looking Temporal API key Secret names must render as strings",
    )
    extra = s.render(
        '{"config":{"extraToml":"[modules.kv]\\nenabled = true"},"temporal":{"uiUrl":"https://ui.example.com/namespaces/remediation-orchestrator/"}}'
    )
    has(
        extra,
        'temporal_ui_base_url = "https://ui.example.com/namespaces/remediation-orchestrator/"\n\n    csp = "example-provider"',
    )
    has(extra, "[modules.kv]\n    enabled = true")
    s.toml_check(
        '.temporal_ui_base_url == "https://ui.example.com/namespaces/remediation-orchestrator/" and .csp == "example-provider"',
        text=extra,
    )
    s.toml_check('.modules == {"kv": {"enabled": true}}', text=extra)
    s.render('{"config":{"toml":"name = \\"{{ .Release.Name }}\\""}}')
    has(s.out, 'name = "{{ .Release.Name }}"', "config.toml is literal; tpl is not applied")
    s.toml_check('. == {"name": "{{ .Release.Name }}"}')

    # Extension configuration adds keys to the complete file without replacing operator values.
    # Contributions remain literal and preserve TOML types through parse/serialization.
    literal_config = query(
        [
            "jq",
            "-cn",
            '{config: {toml: "# Preserve operator formatting\\n[modules.relay]\\nlabel=\\"{{ .Release.Name }}\\"\\nports = [9100, 9200]"}}',
        ]
    )
    literal_output = s.render(literal_config)

    # Blank and comment-only fragments parse to an empty table, so they never reserialize the file.
    for fragment in [
        '""',
        '"\\n  \\n"',
        '"# only a comment\\n"',
        '"  \\n# disabled feature\\n# [modules.relay]\\n\\n"',
    ]:
        s.render(
            query(
                ["jq", "--argjson", "fragment", fragment, ".extensions = {empty: {configToml: $fragment}}"],
                literal_config,
            )
        )
        check.true(
            s.out == literal_output, ("config contribution " + fragment + " changed operator TOML bytes or checksum")
        )

    # A table header alone is a real contribution: the empty table is added and the file reserialized.
    s.render(query(["jq", '.extensions = {a: {configToml: "[modules.header_only]"}}'], literal_config))
    check.true(s.out != literal_output, "a header-only fragment must contribute its table")
    s.toml_check(".modules.header_only == {} and .modules.relay.ports == [9100, 9200]")
    operator_toml = """csp = "example-provider"
datacenter = "lint"
revision = 9007199254740993
max_revision = 9223372036854775807
observed_at = 2026-01-02T03:04:05Z
offset_observed_at = 2026-01-02T03:04:05+05:45
[modules.relay]
operator_label = "Operator settings"
port = 9100
ratio = 1.25
enabled = false
peers = ["one", "two"]
[[modules.relay.fallbacks]]
name = "backup"
enabled = true"""
    config_additions = query(
        [
            "jq",
            "-cn",
            "--arg",
            "toml",
            operator_toml,
            """{
  config: {toml: $toml, extraToml: "[modules.audit]\\nenabled = true"},
  extensions: {
    zeta: {configToml: "[modules.relay]\\nendpoint = \\"https://relay.example.com\\"\\nlabel = \\"{{ .Release.Name }}\\"\\nescaped = \\"Line one\\\\n\\\\\\"quoted\\\\\\" C:\\\\\\\\ops\\"\\nretries = 3\\nactive = true\\nempty_list = []\\nweights = [1, 2.5]\\n[[modules.relay.routes]]\\nname = \\"one\\"\\nenabled = true"},
    alpha: {configToml: "[modules.relay]\\nport = 9100\\nratio = 1.25\\nenabled = false\\npeers = [\\"one\\", \\"two\\"]\\nempty_string = \\"\\"\\nzero = 0\\n[[modules.relay.fallbacks]]\\nenabled = true\\nname = \\"backup\\"\\n[modules.audit]\\ndestination = \\"https://audit.example.com\\""}
  }
}""",
        ]
    )
    contributed = s.render(config_additions, files=PROD)
    s.toml_check(
        """
  .csp == "example-provider" and .datacenter == "lint"
  and .modules.relay == {
    operator_label: "Operator settings", port: 9100, ratio: 1.25, enabled: false,
    peers: ["one", "two"], fallbacks: [{name: "backup", enabled: true}], endpoint: "https://relay.example.com", label: "{{ .Release.Name }}",
    escaped: "Line one\\n\\"quoted\\" C:\\\\ops", retries: 3, active: true, empty_list: [],
    weights: [1, 2.5], routes: [{name: "one", enabled: true}], empty_string: "", zero: 0
  }
  and .modules.audit == {enabled: true, destination: "https://audit.example.com"}
  and .temporal_ui_base_url == "https://remediation-orchestrator.example.com/temporal/namespaces/remediation-orchestrator/"
  and .environments == [{name: "staging", url: "https://remediation-orchestrator-staging.example.com", color: "#3b82f6", description: "Pre-production"}]
""",
        text=contributed,
    )

    # Integers above 2^53 keep every digit. jq compares numbers as doubles, so assert on text:
    # the rendered TOML and the probe's JSON.
    contributed_toml = config_toml(contributed)
    has(contributed_toml, "\nrevision = 9007199254740993\n", "an integer above 2^53 changed during config merge")
    has(contributed_toml, "\nmax_revision = 9223372036854775807\n", "the largest int64 changed during config merge")
    contributed_json = s.toml_json(contributed_toml)
    has(contributed_json, '"revision":9007199254740993', "the probe lost an integer above 2^53")
    has(contributed_json, '"max_revision":9223372036854775807', "the probe lost the largest int64")

    # The datetime literal must keep its TOML type, rather than turn into a quoted string.
    has(contributed, "observed_at = 2026-01-02T03:04:05Z", "existing TOML datetime type was changed")
    has(contributed, "offset_observed_at = 2026-01-02T03:04:05+05:45", "existing TOML datetime offset was changed")
    s.render(config_additions, files=PROD)
    check.true(s.out == contributed, "extension config render is nondeterministic")

    # Local date/time JSON follows Helm's time zone; assert the TOML literals directly.
    # These values and their Deployment checksum must not depend on Helm's timezone.
    write_text(
        (s.tmp + "/local-dates.json"),
        query(
            [
                "jq",
                "-cn",
                '{config: {toml: "local_observed_at = 2026-01-02T03:04:05.125\\nmaintenance_date = 2026-01-02\\nmaintenance_time = 03:04:05.125"}, extensions: {a: {configToml: "[modules.audit]\\nenabled = true\\nlocal_observed_at = 2026-01-03T03:04:05.125\\nmaintenance_date = 2026-01-03\\nmaintenance_time = 06:07:08.125"}}}',
            ]
        ),
    )
    native_date_output = ""
    for timezone in ["UTC", "America/New_York", "Asia/Kathmandu", "Pacific/Auckland"]:
        # Only the Helm render and the Helm-based TOML probe run under the test timezone.
        s.env["TZ"] = timezone
        s.helm(
            "template",
            "custom",
            s.chart,
            "--namespace",
            "custom-namespace",
            "-f",
            s.chart + "/" + BASE,
            "-f",
            s.tmp + "/local-dates.json",
        )
        s.env["TZ"] = "UTC"
        for literal in [
            "local_observed_at = 2026-01-02T03:04:05.125",
            "maintenance_date = 2026-01-02",
            "maintenance_time = 03:04:05.125",
            "local_observed_at = 2026-01-03T03:04:05.125",
            "maintenance_date = 2026-01-03",
            "maintenance_time = 06:07:08.125",
        ]:
            has(config_toml(s.out), literal, ("existing TOML date/time changed with timezone " + timezone))
        s.env["TZ"] = timezone
        s.toml_json(config_toml(s.out))
        s.env["TZ"] = "UTC"
        check.true(
            not native_date_output or s.out == native_date_output,
            ("extension config changed with timezone " + timezone),
        )
        native_date_output = s.out

    # Mapping insertion order does not change the ConfigMap or its Deployment checksum.
    reversed_additions = query(["jq", ".extensions |= (to_entries | reverse | from_entries)"], config_additions)
    s.render(reversed_additions, files=PROD)
    check.true(s.out == contributed, "extension config depends on mapping insertion order")
    before_checksum = config_checksum(contributed)
    changed_additions = query(
        ["jq", '.extensions.zeta.configToml |= sub("retries = 3"; "retries = 4")'], config_additions
    )
    s.render(changed_additions, files=PROD)
    after_checksum = config_checksum(s.out)
    check.true(
        before_checksum
        and before_checksum != "null"
        and after_checksum
        and after_checksum != "null"
        and before_checksum != after_checksum,
        "changed extension config must change the Deployment config checksum",
    )

    # NaN defeats deepEqual, so identical arrays with boundary local datetimes reach the
    # encoding comparison before local times are normalized. They merge in both timezones with
    # exact literals and one checksum; a one-second difference still conflicts. NaN has no JSON
    # form, so the valid case uses s.helm and checks literals, like the special floats below.
    # Checksums are compared within this Helm executable only.
    boundary_toml = "[modules.boundary]\nvalues = [nan, 0000-01-01T00:00:00, 9999-12-31T23:59:59]"
    boundary_values = json.dumps(
        {"config": {"toml": boundary_toml}, "extensions": {"a": {"configToml": boundary_toml}}}
    )
    write_text(s.tmp + "/boundary-dates.json", boundary_values)
    boundary_conflict = json.dumps(
        {
            "config": {"toml": boundary_toml},
            "extensions": {"a": {"configToml": boundary_toml.replace("23:59:59", "23:59:58")}},
        }
    )
    boundary_checksum = ""
    for timezone in ["UTC", "America/New_York"]:
        s.env["TZ"] = timezone
        s.helm(
            "template",
            "custom",
            s.chart,
            "--namespace",
            "custom-namespace",
            "-f",
            s.chart + "/" + BASE,
            "-f",
            s.tmp + "/boundary-dates.json",
        )
        s.env["TZ"] = "UTC"
        check.true(
            any(
                [
                    line.strip() == "values = [nan, 0000-01-01T00:00:00, 9999-12-31T23:59:59]"
                    for line in config_toml(s.out).splitlines()
                ]
            ),
            "boundary local datetimes changed with timezone " + timezone,
        )
        after_checksum = config_checksum(s.out)
        check.true(
            len(after_checksum) == 64
            and all([c in "abcdef0123456789" for c in after_checksum])
            and (not boundary_checksum or after_checksum == boundary_checksum),
            "boundary local datetime checksum changed with timezone " + timezone,
        )
        boundary_checksum = after_checksum
        s.env["TZ"] = timezone
        s.neg(
            boundary_conflict,
            "extensions.a.configToml conflicts at modules.boundary.values: value differs from the one set by config.toml or config.extraToml",
        )
        s.env["TZ"] = "UTC"

    # Custom annotations cannot freeze the computed config checksum. Other custom
    # annotations survive, and a config change still changes the workload template.
    annotation_values = '{"podAnnotations":{"checksum/config":"operator-supplied","example.com/note":"keep"},"extensions":{"audit":{"configToml":"[modules.audit]\\nenabled = true"}}}'
    s.render(annotation_values)
    before_checksum = config_checksum(s.out)
    check.true(
        before_checksum != "operator-supplied"
        and len(before_checksum) == 64
        and all([c in "abcdef0123456789" for c in before_checksum]),
        "podAnnotations overrode the chart's config checksum",
    )
    check.true(checksum_count(s.out) == 1, "pod annotations contain duplicate checksum/config keys")
    s.jq_check(
        '\n  .[] | select(.kind == "Deployment")\n  | .spec.template.metadata.annotations["example.com/note"] == "keep"\n',
        "computing the config checksum discarded another pod annotation",
    )
    s.render(
        query(["jq", '.extensions.audit.configToml |= sub("enabled = true"; "enabled = false")'], annotation_values)
    )
    check.true(config_checksum(s.out) != before_checksum, "custom pod annotations prevented a configuration rollout")

    # Helm removes null values during coalescing; unset annotations remain a no-op.
    s.render('{"podAnnotations":null}')
    check.true(s.out == base, "null podAnnotations changed the default render or config checksum")

    # Identical leaves may be contributed by multiple extensions, including atomic arrays.
    s.render(
        '{"extensions":{"zeta":{"configToml":"[modules.relay]\\nenabled = true\\nports = [9100, 9200]"},"alpha":{"configToml":"[modules.relay]\\nenabled = true\\nports = [9100, 9200]"}}}'
    )
    s.toml_check(".modules.relay == {enabled: true, ports: [9100, 9200]}")

    # Equal integers above 2^53 merge; a neighbour that a double cannot tell apart conflicts (see below).
    s.render(
        '{"config":{"toml":"[modules.audit]\\nrevision = 9007199254740993"},"extensions":{"a":{"configToml":"[modules.audit]\\nrevision = 9007199254740993\\nenabled = true"}}}'
    )
    check.true(
        "revision = 9007199254740993" in [line.strip() for line in config_toml(s.out).splitlines()],
        "an equal integer above 2^53 changed during config merge",
    )

    # TOML syntax the parser normalizes keeps its values through the merge: hex, octal, binary and
    # underscore integers, multi-line basic and literal strings, inline tables, dotted keys,
    # nested and mixed arrays, and quoted keys (including one that contains a dot).
    # Preserve the literal backslash-newline in the multiline basic string.
    syntax_toml = 'csp = "example-provider"\ndatacenter = "lint"\nhex = 0xDEAD\noctal = 0o755\nbinary = 0b1101\nunderscored = 1_000_000\nsmall = 6.626e-34\nbasic_multiline = """\nLine one\n  "quoted" line two \\\n  continued"""\nliteral_multiline = \'\'\'\nC:\\ops\\{{ .Release.Name }}\nsecond line\'\'\'\ninline = { name = "inline", nested = { depth = 2 } }\nsite.region.zone = "zone-a"\nnested_arrays = [[1, 2], ["a", "b"], [[true]]]\nmixed = [1, "two", 3.5]\n"quoted key" = "quoted"\n"dotted.quoted" = "not nested"\n'
    syntax_filter = """
  .hex == 57005 and .octal == 493 and .binary == 13 and .underscored == 1000000 and .small == 6.626e-34
  and .basic_multiline == "Line one\\n  \\"quoted\\" line two continued"
  and .literal_multiline == "C:\\\\ops\\\\{{ .Release.Name }}\\nsecond line"
  and .inline == {name: "inline", nested: {depth: 2}} and .site == {region: {zone: "zone-a"}}
  and .nested_arrays == [[1, 2], ["a", "b"], [[true]]] and .mixed == [1, "two", 3.5]
  and .["quoted key"] == "quoted" and .["dotted.quoted"] == "not nested" and (has("dotted") | not)"""
    s.render(query(["jq", "-cn", "--arg", "toml", syntax_toml, "{config: {toml: $toml}}"]))
    s.toml_check(syntax_filter)
    s.render(
        query(
            [
                "jq",
                "-cn",
                "--arg",
                "toml",
                syntax_toml,
                '{config: {toml: $toml}, extensions: {a: {configToml: "[modules.audit]\\nenabled = true"}}}',
            ]
        )
    )
    s.toml_check(syntax_filter + " and .modules == {audit: {enabled: true}}")

    # Array-of-tables order survives a fragment that adds keys to the parent table.
    s.render(
        '{"config":{"toml":"[modules.nico]\\nendpoint = \\"https://nico.example.com\\"\\n[[modules.nico.data_halls]]\\nname = \\"hall-c\\"\\n[[modules.nico.data_halls]]\\nname = \\"hall-a\\"\\n[[modules.nico.data_halls]]\\nname = \\"hall-b\\""},"extensions":{"a":{"configToml":"[modules.nico]\\nadmin_endpoint = \\"https://nico-admin.example.com\\""}}}'
    )
    s.toml_check(
        '.modules.nico == {endpoint: "https://nico.example.com", admin_endpoint: "https://nico-admin.example.com", data_halls: [{name: "hall-c"}, {name: "hall-a"}, {name: "hall-b"}]}',
    )

    # Error is a valid TOML key in the operator document and in a module table.
    s.render(
        '{"config":{"toml":"Error = \\"operator marker\\""},"extensions":{"a":{"configToml":"[modules.audit]\\nError = \\"extension marker\\""}}}'
    )
    s.toml_check('. == {Error: "operator marker", modules: {audit: {Error: "extension marker"}}}')

    # TOML special floats have no JSON representation; check their literals directly.
    # Repeating nan is valid even though IEEE equality compares nan unequal to itself.
    write_text(
        (s.tmp + "/special-floats.json"),
        query(
            [
                "jq",
                "-cn",
                '{config: {toml: "[modules.audit]\\nsample = nan\\nsamples = [nan, inf, -inf]"}, extensions: {a: {configToml: "[modules.audit]\\nsample = nan\\nsamples = [nan, inf, -inf]"}}}',
            ]
        ),
    )
    s.helm(
        "template",
        "custom",
        s.chart,
        "--namespace",
        "custom-namespace",
        "-f",
        s.chart + "/" + BASE,
        "-f",
        s.tmp + "/special-floats.json",
    )
    special_floats = config_toml(s.out)
    has(special_floats, "sample = nan")
    check.true(
        any(
            [
                line.strip() in ["samples = [nan, inf, -inf]", "samples = [nan, +inf, -inf]"]
                for line in special_floats.splitlines()
            ]
        ),
        "identical special-float arrays changed during config merge",
    )
    s.render(
        '{"temporal":{"auth":{"mode":"apiKey","apiKey":{"existingSecret":"temporal-token"},"mtls":{"existingSecret":"","caKey":"","serverName":""}}}}',
        files=SECURE,
    )
    has(s.out, 'name: "temporal-token"')
    lacks(s.out, "mountPath: /var/remediation-orchestrator/temporal-tls")
    s.render(
        '{"kubernetesAccess":{"enabled":true,"rules":[{"apiGroups":[""],"resources":["pods"],"verbs":["get","list"]}]},"networkPolicy":{"enabled":true,"restrictEgress":true,"egress":[]}}',
        files=LOCAL,
    )
    has(s.out, "kind: RoleBinding")
    lacks(s.out, "kind: ClusterRole")
    has(s.out, 'namespace: "custom-namespace"')
    has(s.out, "automountServiceAccountToken: true")
    has(s.out, "egress:\n    []")
    s.render(
        '{"extraVolumes":[{"name":"certs","secret":{"secretName":"postgres-ca"}}],"extraVolumeMounts":[{"name":"certs","mountPath":"/certs","readOnly":true}],"extraEnv":[{"name":"MODULE_TOKEN","valueFrom":{"secretKeyRef":{"name":"module","key":"token"}}}]}',
        files=LOCAL,
    )

    check.true(s.parsed_configs >= 20, "TOML parse coverage dropped")


def test_invalid_config_sources():
    s = ChartTest()
    # config
    s.neg('{"config":{"toml":""}}', "exactly one of config.toml or config.existingConfigMap", files=LOCAL)
    s.neg(
        '{"config":{"existingConfigMap":"config"}}',
        "exactly one of config.toml or config.existingConfigMap",
        files=LOCAL,
    )
    s.neg('{"config":{"mode":"database"}}', "to be empty", files=LOCAL)
    s.neg(
        '{"config":{"mode":"database","toml":"","extraToml":"a = 1"}}', "require config.mode=managedFile", files=LOCAL
    )

    # extraToml is rejected, not ignored, beside existingConfigMap (values.yaml says so).
    s.neg(
        '{"config":{"toml":"","existingConfigMap":"c","extraToml":"[modules.x]\\na = 1"}}',
        "config.extraToml and relatedEnvironments are appended to the chart-managed config and require config.mode=managedFile with config.toml set",
        files=LOCAL,
    )
    s.neg(
        '{"config":{"toml":"","existingConfigMap":"c"},"relatedEnvironments":[{"name":"a","url":"https://a.example.com"}]}',
        "require config.mode=managedFile",
        files=LOCAL,
    )
    s.neg('{"relatedEnvironments":[{"name":"a","url":""}]}', "relatedEnvironments", files=LOCAL)
