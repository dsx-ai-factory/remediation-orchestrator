# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""cdc_schedule: program 1 on a schedule for one environment, the status feed.

When this program loads, it registers a Temporal schedule that starts cdc_triage every hour as a
child workflow with this environment's arguments, so the triage's action notice (and the
recovered message that follows it) reach the deployment's Slack channel without anyone starting a
run. One copy of this file per environment, in that environment's script deployment, with the
constants below set for it; the test rig's copy is this one. It lives apart from cdc_triage.star
because it carries one environment's constants and creates a schedule the moment it loads: a
deployment that wants the triage without the schedule simply does not ship this file. The temporal
and childworkflow modules it uses load on every Maestro without configuration.
The child start follows the script API's rule: every documented argument of cdc_triage must be in the
args dict, whatever default its def declares (a missing one ends this entry with status "exception"
and the text "missing required positional argument: <name>" in its result, and no triage runs).
"""

ENV = "test-rig"
KIND = "test-rig"
PRODUCTION = False
REPAIR_ARMED = True
CRON = "30 * * * *"  # hourly, at half past: on a warehouse shared with other hourly jobs a triage that lands inside a heavy refresh can wait minutes for its freshness statement to compile; pick a quiet minute for each environment's warehouse
SETTLE_SECONDS = 120
NOTIFY_CHANNEL = "default"  # the slack module's configured default channel (the CDC watch channel); "none" for silence
NOTIFY_MENTION = ""  # a Slack user id mentioned on an action-needed notice (the channel's convention: alerts carry the mention, the hourly and the recovered posts never do); empty on the test rig
NOTIFY_URL_BASE = ""  # the Maestro base URL written into the notice; empty = paths only
COMPACTION_SCHEMA = ""  # the Delta schema the compaction read looks at; "" = this environment's own (a test rig may name a schema the compaction job covers)

def cdc_triage_scheduled():
    """Run the triage for the environment this file is configured for, as a child workflow (the schedule's entry).

    Returns:
        dict: {env, status, verdict, cause, notice, compaction, drift, result_at_unix, error, child_workflow_id}
    """
    h = childworkflow.run_workflow("cdc_triage.star", "cdc_triage", {
        "env": ENV,
        "kind": KIND,
        "production": PRODUCTION,
        "repair_armed": REPAIR_ARMED,
        "cadence_minutes": 60,
        "settle_seconds": SETTLE_SECONDS,
        "notify_channel": NOTIFY_CHANNEL,
        "notify_repeat_minutes": 360,
        "notify_url_base": NOTIFY_URL_BASE,
        "notify_mention": NOTIFY_MENTION,
        "compaction_schema": COMPACTION_SCHEMA,
    })
    r = h.get()

    # A script workflow's return value travels through the query endpoint, not through the Temporal result this
    # handle reads (r.data is None for a completed child), so the triage leaves its result in kv and the entry reads
    # it here; the child_workflow_id below is the run to open for the full record.
    lr = kv.get("cdc_triage", ENV + "/last_result")
    d = lr.value if (not r.err) and lr.found and lr.value != None else {}  # err is "" on success, never None
    return {
        "env": ENV,
        "status": r.status,
        "verdict": d.get("verdict"),
        "cause": d.get("cause"),
        "notice": d.get("notice"),
        "compaction": d.get("compaction"),
        "drift": d.get("drift"),
        "result_at_unix": d.get("at_unix"),
        "error": r.err,
        "child_workflow_id": r.workflow_id,
    }

scheduled = register_workflow(cdc_triage_scheduled)

# The Temporal schedule id Maestro derives is schedule_<script>-<name>: for this file and ENV = "test-rig",
# schedule_cdc_schedule-cdc-triage-test-rig (`temporal schedule list` shows it; `temporal schedule trigger
# --schedule-id schedule_cdc_schedule-cdc-triage-test-rig` runs the triage once, outside the hour). The
# optional arguments of temporal.schedule are keyword-only.
temporal.schedule("cdc-triage-" + ENV, scheduled, [CRON], args = {}, overlap = "skip", catchup_window = "10m")
