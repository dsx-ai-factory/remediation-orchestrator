# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Bazel rules for JSON Schema validation tests."""

load("@rules_shell//shell:sh_test.bzl", "sh_test")

def schema_validation_test(name, schema, examples, definitions = None, vocabularies = None):
    """Generate validation tests for schema examples.

    Creates a sh_test for each example file that validates it against the schema.

    Args:
        name: Base name for the test suite
        schema: Label to the schema file (e.g., ":screen_test_results_schema")
        examples: List of example file paths (from glob)
        definitions: Optional label to definitions filegroup (for modular schemas)
        vocabularies: Optional label to vocabularies filegroup (for modular schemas)
    """
    test_targets = []

    for example in examples:
        # Generate test name from example path
        # e.g., "examples/snst/single_node_pass.json" -> "validate_examples_snst_single_node_pass"
        example_name = example.replace("/", "_").replace(".json", "").replace("examples_", "")
        test_name = name + "_" + example_name

        # Build data dependencies
        data_deps = [
            "//validation/schemas/tools/validate_schema",
            schema,
            ":" + example,
        ]

        # Add definitions and vocabularies if provided (for modular schemas like v3.0.0)
        if definitions:
            data_deps.append(definitions)
        if vocabularies:
            data_deps.append(vocabularies)

        sh_test(
            name = test_name,
            srcs = ["//validation/schemas/tools/validate_schema"],
            args = [
                "$(location {})".format(schema),
                "$(location :{})".format(example),
            ],
            data = data_deps,
            size = "small",
            tags = ["schema_validation"],
        )
        test_targets.append(":" + test_name)

    # Create test suite that runs all validation tests
    native.test_suite(
        name = name,
        tests = test_targets,
        tags = ["schema_validation"],
    )
