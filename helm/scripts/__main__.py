# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run native Helm tasks via ``python3 -I ../scripts TASK``.

Python puts this directory on sys.path when it executes it, even under -I, so
the sibling nro_helm package imports without installation. This entrypoint
requires Python 3.12+, disables bytecode writes and dispatches to
nro_helm.cli.main.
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
