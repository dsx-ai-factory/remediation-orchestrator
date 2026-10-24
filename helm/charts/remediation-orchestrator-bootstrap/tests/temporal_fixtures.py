# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run the chart's Temporal prerequisite script against a scripted fake Temporal CLI.

The responses below are trimmed copies of Temporal CLI 1.9.0 output from the
temporalio/admin-tools:1.32.0 image, so the script's text parsing is tested on
the same shape it meets in a cluster: pretty-printed JSON, one key per line.
"""

from pathlib import Path
from types import SimpleNamespace
import json
import os
import time
from nrotest.helpers import command, install_fake, temp_dir, test_env, write_text
from bootstrap_fixtures import SCRIPT, chart


ATTRIBUTES = ["CreatedBy", "ScriptWorkflowName", "Hostname", "ClusterID", "TenantUUID"]
BASE_ENV = {
    "TEMPORAL_ADDRESS": "test:7233",
    "TEMPORAL_NAMESPACE": "remediation-orchestrator",
    "TEMPORAL_TLS": "false",
    "NAMESPACE_RETENTION": "72h",
    "TIMEOUT_SECONDS": "30",
    "INTERVAL_SECONDS": "0",
    "COMMAND_TIMEOUT_SECONDS": "5",
}


def describe(state="NAMESPACE_STATE_REGISTERED"):
    # namespaceInfo.state comes first; the description and replicationConfig.state
    # repeat state-like tokens later in the document.
    return f"""{{
  "namespaceInfo": {{
    "name": "remediation-orchestrator",
    "state": "{state}",
    "description": "NAMESPACE_STATE_DEPRECATED",
    "id": "3cbea8ed-88d6-43c0-bd2d-cd396dfdbaf3",
    "capabilities": {{
      "eagerWorkflowStart": true,
      "syncUpdate": true
    }},
    "supportsSchedules": true
  }},
  "config": {{
    "workflowExecutionRetentionTtl": "259200s",
    "badBinaries": {{}},
    "historyArchivalState": "ARCHIVAL_STATE_DISABLED",
    "visibilityArchivalState": "ARCHIVAL_STATE_DISABLED"
  }},
  "replicationConfig": {{
    "activeClusterName": "active",
    "clusters": [
      {{
        "clusterName": "active"
      }}
    ],
    "state": "REPLICATION_STATE_NORMAL"
  }}
}}"""


SYSTEM_ATTRIBUTES = """  "systemAttributes": {
    "BatcherNamespace": "INDEXED_VALUE_TYPE_KEYWORD",
    "BinaryChecksums": "INDEXED_VALUE_TYPE_KEYWORD_LIST",
    "CloseTime": "INDEXED_VALUE_TYPE_DATETIME",
    "ExecutionStatus": "INDEXED_VALUE_TYPE_KEYWORD",
    "HistoryLength": "INDEXED_VALUE_TYPE_INT",
    "TemporalSchedulePaused": "INDEXED_VALUE_TYPE_BOOL",
    "WorkflowId": "INDEXED_VALUE_TYPE_KEYWORD",
    "WorkflowType": "INDEXED_VALUE_TYPE_KEYWORD"
  }"""


def attribute_list(**overrides):
    """A list response with the five attributes as Keyword, sorted like the CLI.

    An override value of None leaves that attribute out."""
    types = {name: "INDEXED_VALUE_TYPE_KEYWORD" for name in ATTRIBUTES} | overrides
    lines = [f'    "{name}": "{types[name]}"' for name in sorted(types) if types[name] is not None]
    return '{\n  "customAttributes": {\n' + ",\n".join(lines) + "\n  },\n" + SYSTEM_ATTRIBUTES + "\n}"


DESCRIBE = describe()
KEYWORD_LIST = attribute_list()
# A fresh namespace has no customAttributes key at all.
FRESH_LIST = "{\n" + SYSTEM_ATTRIBUTES + "\n}"
ALREADY_EXISTS = (
    'Error: unable to create namespace remediation-orchestrator: Namespace "remediation-orchestrator" already exists'
)
CONFLICT = "Error: search attribute ClusterID already exists and has different type Text"
REFUSED = """Error: failed connecting to Temporal server at test:7233: connection refused
  Namespace: remediation-orchestrator
  TLS: false"""


def ok(out=""):
    return {"rc": 0, "out": out}


def err(out, delay=0):
    return {"rc": 1, "out": out, "delay": delay}


def healthy(overrides=None):
    """Responses under which both modes succeed; overrides replace whole subcommand scripts."""
    responses = {
        "namespace create": [ok()],
        "namespace describe": [ok(DESCRIBE)],
        "search-attribute create": [ok()],
        "search-attribute list": [ok(KEYWORD_LIST)],
    }
    return responses | (overrides or {})


def prepare(responses, overrides):
    """Install the fake first on PATH and return the script environment."""
    env = test_env()
    directory = temp_dir(prefix="temporal script ")
    install_fake(directory, "temporal")
    env["PATH"] = directory + os.pathsep + env["PATH"]
    env["MOCK_RESPONSES"] = directory + "/responses.json"
    env["MOCK_STATE"] = directory + "/state.json"
    write_text(env["MOCK_RESPONSES"], json.dumps(responses))
    env |= BASE_ENV | overrides
    return env


def calls(env):
    path = Path(env["MOCK_STATE"])
    return json.loads(path.read_text())["calls"] if path.exists() else []


def run_script(responses, overrides, watchdog=60):
    """Run the script and return its outcome."""
    env = prepare(responses, overrides)
    started = time.monotonic()
    result = command(["/bin/sh", chart() + "/" + SCRIPT], env=env, timeout=watchdog)
    return SimpleNamespace(
        code=result.returncode,
        output=result.stdout + result.stderr,
        calls=calls(env),
        env=env,
        elapsed=time.monotonic() - started,
    )
