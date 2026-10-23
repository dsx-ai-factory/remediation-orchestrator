# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Route deployment task names to readiness, schema and bootstrap operations.

Native and chart-mounted entrypoints share this dispatcher so argument failures,
task errors and termination signals receive consistent command-line handling.
These are deployment commands rather than repository test helpers.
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
    # Container PID 1 must handle termination even between commands, including
    # retry sleeps. process.run temporarily adds child-group cleanup handlers.
    def interrupted(number, _frame):
        raise SystemExit(128 + number)

    for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, interrupted)

    # Import the task modules here, not at the top: they import TaskError and
    # positive from this module, so a top-level import would be circular.
    from . import gates, schema, temporal

    tasks = {
        "extension-schema-check": schema.check,
        "wait-for-cnpg-operator": gates.operator,
        "wait-for-postgresql": gates.postgresql,
        "wait-temporal": temporal.wait,
        "temporal-prerequisites": temporal.prerequisites,
    }
    if len(sys.argv) < 2 or sys.argv[1] not in tasks:
        print(
            "usage: python3 -I ../scripts TASK [ARGS...]\n"
            "       python3 -I -B /opt/nro-python TASK [ARGS...]\n"
            f"tasks: {', '.join(tasks)}",
            file=sys.stderr,
        )
        return 2
    try:
        return tasks[sys.argv[1]](sys.argv[2:]) or 0
    except (TaskError, OSError) as error:
        print(str(error), file=sys.stderr)
        return 1
    except KeyError as error:
        print(f"Task environment is missing required setting {error.args[0]}", file=sys.stderr)
        return 1
    except ValueError:
        print("Task environment contains an invalid value", file=sys.stderr)
        return 1
