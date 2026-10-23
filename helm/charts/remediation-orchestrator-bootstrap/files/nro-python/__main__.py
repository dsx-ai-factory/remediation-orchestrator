# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run deployment tasks when Python executes the nro-python directory.

This entrypoint enforces Python 3.12+, disables bytecode writes and delegates to
the shared command router. It keeps the chart-mounted runtime directly executable
without installing a Python package.
"""

import sys

sys.dont_write_bytecode = True

if sys.version_info < (3, 12):
    sys.exit(
        "NRO Helm tasks require Python 3.12 or later; found {} at {}. Put Python 3.12+ first on PATH as python3.".format(
            sys.version.split()[0], sys.executable
        )
    )

from nro_helm.cli import main

sys.exit(main())
