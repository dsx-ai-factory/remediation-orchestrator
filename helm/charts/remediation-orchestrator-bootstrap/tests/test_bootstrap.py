# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run the bootstrap chart's component case modules through the shared test runner.

This command-line entrypoint runs all cases or selects existing test names from
its arguments. It assembles chart-contract, packaging, readiness and Temporal
script cases while their implementations and fixtures remain separate.
"""

from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests"))

import chart_contracts
import chart_packaging
import readiness
import temporal_script
from nrotest.helpers import run_suite


if __name__ == "__main__":
    run_suite(globals(), modules=(chart_contracts, chart_packaging, readiness, temporal_script))
