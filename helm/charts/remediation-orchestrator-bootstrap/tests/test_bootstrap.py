# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Run the bootstrap chart's component case modules through the shared test runner.

This command-line entrypoint runs all cases or selects existing test names from
its arguments. It assembles chart-contract, mounted-code, readiness and Temporal
reconciliation cases while their implementations and fixtures remain separate.
"""

from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests"))

import chart_contracts
import mounted_code
import readiness
import temporal_reconciliation
from nrotest.helpers import run_suite


if __name__ == "__main__":
    run_suite(globals(), modules=(chart_contracts, mounted_code, readiness, temporal_reconciliation))
