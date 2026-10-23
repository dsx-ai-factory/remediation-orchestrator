# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Provide bounded subprocess execution and retry pauses for deployment tasks.

Readiness gates, schema checks and Temporal operations pass monotonic deadlines
so commands and sleeps fit their caller's time budget. Each command owns a
session whose entire process group is cleaned up, preventing credential helpers
and streaming descendants from lingering after completion or interruption.
"""

import os
import signal
import subprocess
import sys
import time


def _stop(child: subprocess.Popen) -> None:
    try:
        os.killpg(child.pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    else:
        # Give a cooperative parent a chance to reap its children first.
        time.sleep(0.1)
    # Reap an exited leader before addressing its remaining group. On macOS,
    # signaling a group containing only an unreaped child can return EPERM.
    child.poll()
    try:
        os.killpg(child.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    child.wait()


def run(
    argv: list[str],
    *,
    deadline: float,
    input: bytes | None = None,
    env: dict[str, str] | None = None,
) -> subprocess.CompletedProcess:
    """Capture bytes; use /dev/null stdin unless explicit bytes are supplied.

    Timeout returns status 124. INT, TERM and HUP clean up, then exit with the
    conventional 128+signal status. This helper is used from the main thread.
    """
    if not isinstance(argv, list) or not all(isinstance(arg, str) for arg in argv):
        raise TypeError("command must be a list of string arguments")
    if input is not None and not isinstance(input, bytes):
        raise TypeError("command input must be bytes")
    if time.monotonic() >= deadline:
        return subprocess.CompletedProcess(argv, 124, b"", b"")
    child = None
    handlers = {}
    pending_signal = None

    def interrupted(number, _frame):
        nonlocal pending_signal
        # Ignore subsequent termination signals while the finally block reaps.
        for sig in handlers:
            signal.signal(sig, signal.SIG_IGN)
        pending_signal = number
        # A signal can arrive inside Popen before its result is assigned. Finish
        # acquiring the child handle so cleanup can still terminate its group.
        if child is not None:
            raise SystemExit(128 + number)

    try:
        for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            handlers[sig] = signal.signal(sig, interrupted)
        child = subprocess.Popen(
            argv,
            stdin=subprocess.PIPE if input is not None else subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            env=env,
            start_new_session=True,
        )
        if pending_signal is not None:
            raise SystemExit(128 + pending_signal)
        try:
            stdout, stderr = child.communicate(input, timeout=max(0, deadline - time.monotonic()))
            return subprocess.CompletedProcess(argv, child.returncode, stdout, stderr)
        except subprocess.TimeoutExpired:
            return subprocess.CompletedProcess(argv, 124, b"", b"")
    finally:
        try:
            # Stop the group even after a successful communicate(): the leader
            # exiting does not mean its descendants have, and they still hold
            # the session this command owns.
            if child is not None:
                _stop(child)
                child.stdout.close()
                child.stderr.close()
                if child.stdin is not None:
                    child.stdin.close()
        finally:
            for sig, handler in handlers.items():
                signal.signal(sig, handler)


def pause(seconds: float, deadline: float) -> None:
    time.sleep(max(0, min(seconds, deadline - time.monotonic())))


def emit(data: bytes, *, error: bool = False) -> None:
    """Write captured command text through one buffering layer, in order."""
    stream = sys.stderr if error else sys.stdout
    stream.write(data.decode(errors="replace"))
    stream.flush()
