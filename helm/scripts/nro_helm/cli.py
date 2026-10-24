# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Route deployment task names to readiness and schema operations.

Helmfile runs these tasks natively through `python3 -I ../scripts TASK`, whose
scripts/__main__.py entrypoint calls main. The dispatcher gives argument
failures, task errors and termination signals consistent command-line handling.
"""

import signal
import sys


class TaskError(Exception):
    pass


def positive(value: str) -> int:
    if not value.isascii() or not value.isdecimal() or int(value) < 1:
        raise TaskError("positive integer required")
    return int(value)


def main() -> int:
    # Handle termination even between commands, including retry sleeps.
    # process.run temporarily adds child-group cleanup handlers.
    def interrupted(number, _frame):
        raise SystemExit(128 + number)

    for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, interrupted)

    # Import the task modules here, not at the top: they import TaskError and
    # positive from this module, so a top-level import would be circular.
    from . import gates, schema

    tasks = {
        "extension-schema-check": schema.check,
        "wait-for-cnpg-operator": gates.operator,
        "wait-for-postgresql": gates.postgresql,
    }
    if len(sys.argv) < 2 or sys.argv[1] not in tasks:
        print(
            f"usage: python3 -I ../scripts TASK [ARGS...]\ntasks: {', '.join(tasks)}",
            file=sys.stderr,
        )
        return 2
    try:
        return tasks[sys.argv[1]](sys.argv[2:]) or 0
    except (TaskError, OSError) as error:
        print(str(error), file=sys.stderr)
        return 1
