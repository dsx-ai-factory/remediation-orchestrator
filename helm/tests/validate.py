# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Orchestrate offline Helmfile stack validation in an isolated tool environment.

Run the shared state and chart checks in dependency order, starting with base
rendering and cache setup, and retain each run's evidence in a separate directory.
"""

import os
import secrets
import sys
from pathlib import Path

# rules_python exports PYTHONSAFEPATH=1, so this script's directory is not on sys.path.
sys.path.insert(0, str(Path(__file__).resolve().parent))

from nrotest.helpers import isolated_env, mkdir, run_suite
from nrotest.validation_helpers import Stack
from nrotest.validation_images import check_images, check_passthrough
from nrotest.validation_services import check_datastores, check_temporal_schema
from nrotest.validation_state import (
    check_authentication,
    check_base,
    check_context,
    check_custom_environment,
    check_ownership,
    check_rejections,
    check_state_paths,
)


def test_helmfile_stack():
    root = os.getenv("NRO_HELM_ROOT") or os.getcwd()
    evidence = os.getenv("STATE_DIR", root + "/.state")
    directory = evidence + "/helmfile-validation/runs/" + secrets.token_hex(6)
    mkdir(directory)
    print("Evidence: " + directory, file=sys.stderr, flush=True)
    stack = Stack(root, directory, isolated_env(directory + "/home", os.getenv("PATH")))
    # check_base must run first: it sets stack.dev, seeds the chart caches and
    # writes the local/dev evidence that later checks read back.
    check_base(stack)
    check_state_paths(stack)
    check_context(stack)
    check_custom_environment(stack)
    check_rejections(stack)
    check_ownership(stack)
    check_authentication(stack)
    check_datastores(stack)
    check_temporal_schema(stack)
    check_images(stack)
    check_passthrough(stack)
    sys.stdout.write(
        "Helm validation passed (local/dev, authentication, schema, backing services, passthrough and lock)\n"
    )


if __name__ == "__main__":
    run_suite(globals())
