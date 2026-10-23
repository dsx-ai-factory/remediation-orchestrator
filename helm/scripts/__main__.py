# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Run native Helm tasks via ``python3 -I ../scripts TASK``.

Delegate to the bootstrap chart's packaged launcher so host commands and mounted
bootstrap jobs share the runtime version check and task dispatcher.
"""

from pathlib import Path
import runpy
import sys

# run_path compiles the target launcher before its own bytecode guard can run.
sys.dont_write_bytecode = True
runpy.run_path(
    str(Path(__file__).parent.parent / "charts/remediation-orchestrator-bootstrap/files/nro-python"),
    run_name="__main__",
)
