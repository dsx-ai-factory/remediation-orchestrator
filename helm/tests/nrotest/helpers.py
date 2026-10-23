# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Provide the common execution harness for offline repository Helm tests.

Test entrypoints use these helpers for isolated tool environments, temporary
files, watchdog-protected subprocesses and unittest-based assertions.
The suite runner collects test functions, while fake-tool installation lets
bootstrap and readiness tests exercise commands without live services.
"""

import atexit
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

_assertions = unittest.TestCase()
check = SimpleNamespace(
    eq=_assertions.assertEqual,
    ne=_assertions.assertNotEqual,
    true=_assertions.assertTrue,
    false=_assertions.assertFalse,
)
_temporaries = []


def temp_dir(prefix="nro-test-"):
    directory = tempfile.TemporaryDirectory(prefix=prefix)
    _temporaries.append(directory)
    return directory.name


def _cleanup():
    for directory in reversed(_temporaries):
        directory.cleanup()


atexit.register(_cleanup)


def mkdir(path):
    Path(path).mkdir(parents=True, exist_ok=True)


def read_text(path):
    return Path(path).read_text()


def write_text(path, text, mode=None):
    Path(path).write_text(text)
    if mode is not None:
        Path(path).chmod(mode)


def fail(message):
    raise AssertionError(message)


def command(argv, env=None, stdin="", cwd=None, timeout=180):
    """Run argv without a shell; a watchdog kills descendants and reports all output."""
    argv = [str(arg) for arg in argv]
    with subprocess.Popen(
        argv,
        env=env,
        cwd=cwd,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        start_new_session=True,
    ) as process:
        try:
            stdout, stderr = process.communicate(stdin, timeout=timeout)
        except subprocess.TimeoutExpired:
            os.killpg(process.pid, signal.SIGKILL)
            stdout, stderr = process.communicate()
            fail(f"watchdog expired after {timeout}s: {argv!r}\n{stdout}{stderr}")
        return subprocess.CompletedProcess(argv, process.returncode, stdout, stderr)


def test_env():
    home = temp_dir()
    return isolated_env(home, os.environ["PATH"])


def isolated_env(home, path):
    mkdir(home)
    return {
        "PATH": path,
        "HOME": home,
        "TMPDIR": home,
        "HELM_CACHE_HOME": home + "/helm-cache",
        "HELM_CONFIG_HOME": home + "/helm-config",
        "HELM_DATA_HOME": home + "/helm-data",
        "KUBECONFIG": home + "/absent-kubeconfig",
        "LC_ALL": "C",
        "HELMFILE_UPGRADE_NOTICE_DISABLED": "true",
        "TZ": "UTC",
    }


def run(argv, env, stdin="", cwd=None, timeout=180):
    result = command(argv, env=env, stdin=stdin, cwd=cwd, timeout=timeout)
    check.eq(result.returncode, 0, f"{argv!r}\n{result.stdout}{result.stderr}")
    return result


def has(text, needle, message=""):
    check.true(needle in text, message or "expected to find: " + needle)


def lacks(text, needle, message=""):
    check.true(needle not in text, message or "expected not to find: " + needle)


def install_fake(directory, name):
    """Install a fake and pinned Python; the caller prepends directory to PATH."""
    source = Path(__file__).with_name("fake_cli.py")
    interpreter = Path(directory) / "python3"
    if not interpreter.exists():
        interpreter.symlink_to(sys.executable)
    path = Path(directory) / name
    shutil.copyfile(source, path)
    path.chmod(0o755)
    return str(path)


def run_suite(namespace, min_negatives=0, *, modules=()):
    tests = {}
    scopes = [namespace]
    for module in modules:
        scopes.append(vars(module))
    for scope in scopes:
        for name, function in scope.items():
            # Only collect tests defined in this scope. An aggregator that
            # imports a test function would otherwise collect it a second time.
            if name.startswith("test_") and getattr(function, "__module__", None) == scope["__name__"]:
                if name in tests:
                    raise ValueError(f"duplicate test name: {name}")
                tests[name] = function
    names = sys.argv[1:] or sorted(tests)
    suite = unittest.TestSuite(unittest.FunctionTestCase(tests[name]) for name in names)
    result = unittest.TextTestRunner(verbosity=2).run(suite)
    if result.wasSuccessful() and min_negatives and not sys.argv[1:]:
        from nrotest.chart import chart_states

        negatives = sum(state.negatives for state in chart_states)
        check.true(negatives >= min_negatives, f"negative rendering coverage dropped: {negatives} < {min_negatives}")
        print(f"Negative chart cases: {negatives}")
    sys.exit(0 if result.wasSuccessful() else 1)
