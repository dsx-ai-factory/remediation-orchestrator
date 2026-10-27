# PRISM

**Pattern Recognition & Intelligent Screening Metrics** helps operators review
Screen Test failures. It classifies stored failure details and can suggest a next
action for each run summary. One Screen Test orchestration can produce several
summaries. PRISM handles those summaries separately.

Use your installation's reporting dashboards to explore aggregate failure
categories, dispatch and classification trends, and agent duration. The
[metrics guide](METRICS.md) describes the available operational signals; configure
your own dashboards and data sources.

This guide covers reading results, how analysis works, configuration, feedback,
troubleshooting, and the implementation. PRISM's recommendation is advice: the
operator decides what to do next.

- [Read an analysis](#read-an-analysis)
- [How analysis works](#how-analysis-works)
- [Configure PRISM](#configure-prism)
- [Operator feedback](#operator-feedback)
- [Troubleshooting](#troubleshooting)
- [Developer reference](#developer-reference)

## Read an analysis

### On the Screen Test report

Start with the report for the Screen Test orchestration. In its SNST section:

- Failed cells in the **Node Health Matrix** show category chips when a
  classification is available. Expand the node's failure-analysis row to read
  **Diagnosis**, **Category**, **Test**, **Source**, and available **Category review**
  feedback controls. This row does not show the shadow verdict.

  ![Node Health Matrix with category chips on failed cells and one node's failure-analysis row expanded](media/report_node_health_matrix.png)

- Select the hostname in the matrix's **Node** column to open that host's separate
  **Single Node Test Report** in a new tab at
  `/screen-test/report/{workflowID}/{hostname}`. Expand a test-result row there to
  see **Classifier**, **Shadow verdict**, and **PRISM reasoning** alongside the
  original error. A stored shadow verdict is visible in this detailed report, but
  does not replace the live category.
- The **PRISM run recommendations** card shows suggested actions and reasoning
  for nodes recorded as not passing, with links to their PRISM analyses.

  ![PRISM run recommendations card listing a recommendation, reasoning, and a full-trace link per node](media/report_prism_recommendations.png)

See the [matrix](screentest_ui_report.go),
[failure-analysis row](screentest_ui_report_subrow.go),
[single-node details](screentest_ui_report_single_node_details.go), and
[recommendation card](run_recommendation_card.go).

### On the PRISM pages

1. Open **Screen Tests → PRISM Run Analysis** at `/screen-test/prism-runs`.
2. Find a summary using the workflow, hostname, test type, analysis status, or
   recommendation filters. CSV export offers **Filtered** results or the **Full** list.

   ![PRISM Run Analysis list with one row per summary, a pipeline timeline, analysis status, and the recommendation](media/prism_run_analysis_list.png)

3. Select its **Summary** number to open `/screen-test/prism-runs/{summaryID}`.
   Read the recommendation together with its explanation and status note.
4. Expand failure cards to inspect the original error, category, reasoning, and any
   operator correction. Available Agent links open the indexed agent run.

   ![PRISM Run Summary page showing the recommendation, its stated basis, and the parse, regex, agent fan-out, deliberation, and verdict stages](media/prism_run_summary.png)

5. Follow **Workflow** to open the Screen Test report, where you can inspect test
   results and record category corrections.

A summary is **overridden to pass** through the separate **Screen Tests → Test
Results** page at `/screen-test/test-results`, not through the Screen Test report.
On that page, an operator selects one or more `FAILED` rows and chooses **Mark
False Positive**. The false-positive override categories are
**Infrastructure Error**, **Test Config Error**, **Environment Error**, and
**Threshold Error**. The override changes the selected result and node statuses
to `PASSED`, then recomputes the summary. The summary passes only when no test
results remain `FAILED` or `ERRORED`. **Transient Failure** and **Other** record an
override but leave the result failed. The operator must enter a reason; the code
records that explanation. This result override is separate from correcting a PRISM failure category. See the
[override endpoint](screentest_api_overrides.go),
[override storage](results/store.go), [list query](prism_trace_store.go), and
[page handlers](screentest_ui_prism_runs.go).

Reading PRISM pages requires `screentest:view`. Opening an Agent detail page also
requires `workflow:view`. See [Screen Test routes](screentest_ui.go) and
[Agent routes](../agent/agent.go).

### Understand the results

#### Failure categories

The supported [classification choices](testdata/classification_choices.star)
describe the seven categories used for individual failures. This fixture lists
the choices; it is not an installed classification agent:

| Category | Meaning |
| --- | --- |
| `GPU` | Hardware GPU failure: ECC, NVLink, thermal, or diagnostic. |
| `NETWORK` | InfiniBand, NCCL, or network fabric failure. |
| `MEMORY` | System or GPU memory subsystem failure. |
| `HEALTH` | Health-check failure with an ambiguous sub-check. |
| `INFRASTRUCTURE` | Scheduler, filesystem, storage, power, or environment issue. |
| `SOFTWARE` | Driver, module, or test-harness software issue. |
| `UNKNOWN` | Insufficient signal to classify confidently. |

For category totals, use the operator category when one exists and the classifier category
otherwise. See the [effective-category selection](regex_classifier.go).

For live per-failure classification, an Agent `UNKNOWN` result is recorded as
`unclassifiable`, without assigning a new category. This differs from an operator
explicitly choosing `UNKNOWN`. See the supported
[operator categories](classification_corrections.go).

The [recommendation values](run_recommendation.go) are:

| Recommendation | Suggested next action |
| --- | --- |
| `RETEST` | Run the test again. |
| `ESCALATE_HARDWARE` | Investigate a possible hardware issue. |
| `HOLD_FOR_INVESTIGATION` | Investigate further before deciding the next action. |

### Reference decision policy

The following decision policy can guide an operator-supplied recommendation script.
Implement and test the policy in your script; the Go workflow does not independently
enforce this decision table.

| Condition, in priority order | Requested recommendation |
| --- | --- |
| Workflow-supplied `unclassified_ratio` is at least `0.25` | `HOLD_FOR_INVESTIGATION` |
| Otherwise, any effective category is `GPU`, `NETWORK`, or `MEMORY` | `ESCALATE_HARDWARE` |
| No hardware category; remaining category signals are `SOFTWARE` | `HOLD_FOR_INVESTIGATION` |
| No hardware category; remaining category signals are `INFRASTRUCTURE` | `RETEST` |
| Software/infrastructure mix, or only `HEALTH`/`UNKNOWN` | `HOLD_FOR_INVESTIGATION` |

Under this policy, ignore `HEALTH` and `UNKNOWN` when deciding which action the
categories support, since they do not provide a clear action.

An operator-supplied script can also downgrade `ESCALATE_HARDWARE` to
`HOLD_FOR_INVESTIGATION` when a fresh read succeeds, finds at least one
hardware-category failure, and **all** hardware-category evidence is
`test_name_only`. To follow this exemption policy, leave an escalation unchanged
when the read fails, and do not exempt an operator-confirmed hardware category.
Return `exempted_from` and `exemption_reason` to explain a downgrade; the
[Go response decoder](run_analysis_workflow.go) records the explanation in the
analysis status reason. The script must implement and test this policy; the Go
workflow does not perform the hardware-evidence check.

The current [test-name-only rule](regex_classifier.go) matches names containing
`nccl`, `nvlink`, or `allreduce`, ignoring case, after earlier error-pattern rules.
It assigns `NETWORK` with the reason **NCCL/NVLink communication test failure**
and confidence `0.75`. This identifies the kind of test, rather than establishing
hardware damage. The Go evidence tagging also recognizes stored rows with the
retired reason **Multi-node communication test failure** as `test_name_only`.

## How analysis works

At a high level, each non-passing summary flows through up to three optional
steps. Operator feedback can provide context to later classification agents:

![PRISM analysis flow from Screen Test completion through classification, recommendation, operator review, and correction history](media/prism_analysis_flow.svg)

[Mermaid source](media/prism_analysis_flow.mmd)

The sequence below shows the same flow in more detail: how an analysis is
dispatched and how failures are classified. It shows the normal path with every
PRISM flag enabled.

![PRISM classification sequence from Screen Test completion through fixed rules, agent classification, and optional shadow comparison](media/prism_classification_sequence.svg)

[Mermaid source](media/prism_classification_sequence.mmd)

The [analysis workflow](run_analysis_workflow.go) has three optional steps:

1. **Apply fixed rules.** The step called “regex” actually uses ordered,
   case-insensitive substring rules over the error message, test step, and test
   name. The first matching rule supplies a category and a fixed confidence score.
   The score is not a calibrated probability, it was handwritten. A miss is recorded as
   `regex_unmatched`. Only failures without a classification row are processed;
   existing classifications are retained on retry. See the
   [rule classifier](regex_classifier.go).
2. **Ask agents about unmatched failures.** If enabled, PRISM starts per-failure
   agent work for eligible `regex_unmatched` rows. Agents can read the current
   failure, earlier operator labels for the same test, and hostname-based history.
   Work is limited by the number of selected failures and recorded token usage.
   See [fan-out](agent_classification_fanout_workflow.go) and the
   [per-failure runner](classification_agent_runner.go).
3. **Suggest a next action.** If enabled, the recommendation script can read
   classification coverage and classified failures through its tools. It returns
   a recommendation for the summary. Errors can leave the analysis failed without
   a recommendation. See [recommendation inputs](run_analysis_activities.go).

Optional **shadow mode** runs after the live per-failure work. It asks agents to
classify failures already matched by rules and attempts to save comparison results.
It preserves the live category and classification state. Shadow work shares the
per-summary classification token budget. See the
[shadow runner](classification_agent_runner_shadow.go).

The recommendation step continues from the settled classification:

![PRISM recommendation sequence from settled classifications through the recommendation agent and saved result](media/prism_recommendation_sequence.svg)

[Mermaid source](media/prism_recommendation_sequence.mmd)

### Scope of an analysis

Stored results, analyses, and corrections are scoped to the tenant in its Remediation Orchestrator
database. PRISM does not share correction records between separate
deployments. Fixed rules are compiled into the service and shared by tenants
running that code version; they are not learned from each tenant's corrections.

## Configure PRISM

### Enable PRISM for a tenant

1. Use a Remediation Orchestrator database with the [current schema](../../schema/), including the
   classification, analysis, metrics, and correction tables.
2. For agent-backed stages, configure the Agent, LLM, and Metrics modules as
   described below, then supply and install the required scripts. Verify their
   exact names in **Scripts** for the selected tenant before enabling the stages.
3. Set the master and regex flags below. Enable agent classification and
   recommendations if their dependencies are ready; enable shadow comparison
   and correction capture only when wanted.
4. Execute a new Screen Test v3 orchestration that produces a non-passing summary
   with stored failure details.
5. Confirm the result on the Screen Test report and at
   `/screen-test/prism-runs`. 

### Settings

The six Boolean settings below belong to `[modules.screentest]` and default to
`false`. They can be set independently. For classification using only fixed rules,
enable the master and regex settings. To also use both agent stages, enable the
agent and recommendation settings and provide their dependencies.

| Setting | Effect |
| --- | --- |
| `failure_classification_enabled` | Master setting. When disabled at analysis start, the workflow exits without creating an analysis record. |
| `failure_classification_regex_enabled` | Enables the fixed-rule step. It prepares unmatched rows for subsequent agent work. |
| `failure_classification_agent_enabled` | Enables per-failure agent work for eligible unmatched rows. |
| `run_recommendation_enabled` | Enables the summary recommendation step. If regex is disabled, this records `HOLD_FOR_INVESTIGATION` with a configuration reason. |
| `failure_classification_shadow_mode_enabled` | Enables comparison against rule matches inside enabled agent fan-out. |
| `correction_capture_enabled` | Enables direct category corrections and capture of operator labels supplied with result overrides. Independent of the analysis master setting. |

Minimal fixed-rule configuration:
```toml
[modules.screentest]
failure_classification_enabled = true
failure_classification_regex_enabled = true
failure_classification_agent_enabled = false
run_recommendation_enabled = false
failure_classification_shadow_mode_enabled = false
correction_capture_enabled = false
```
The analysis records its master, regex, agent, and recommendation settings when it
starts. Changing configuration does not replace that snapshot for an existing
execution. The workflow that starts per-failure agents separately reads the agent
setting and later the shadow setting. Enabling PRISM does not schedule analysis of
historical summaries.

See [configuration and flag reads](screentest.go).

### Agent prerequisites and limits

Agent-backed stages require the Agent and LLM modules; loading the Agent module
also requires the Metrics module. Configure the LLM's `base_url`, a nonempty
`api_key`, and a usable `default_model` or model list for the selected capability.
Operator-supplied scripts must select a compatible Agent/LLM capability. See
[module loading](../../moduleloader/moduleloader_toml.go),
[Agent configuration](../agent/config.go), and [LLM configuration](../llm/config.go).

Install the scripts under these exact contracts:

| Step | Script | Entrypoint |
| --- | --- | --- |
| Per-failure classification | `failure_classification.star` | `classify_failure` |
| Summary recommendation | `run_recommendation.star` | `classify_run` |

The [per-failure runner](classification_agent_runner.go) and
[analysis workflow](run_analysis_workflow.go) load those names. Their implementations
are supplied through workflow scripts. The script store matches the exact filename,
including `.star`; enabling a flag does not install it.

Supply implementations for your installation and upload them through the
[script API](../../LOCAL_DEVELOPMENT.md#script-development) in the selected tenant.
The public tree supplies neither agent script implementation. Use the
[reference decision policy](#reference-decision-policy) when designing your
recommendation script, and test its tools, module requirements, and decision
behavior before installation. The classification choices fixture is only a
category list, not a working `classify_failure` implementation.

The per-failure entrypoint receives `failure_id`, `test_name`, `test_step`,
`error_message`, `hostname`, `lookback_days`, and `mode`. The recommendation
entrypoint receives `summary_id`, `total_failures`, `classified_count`, and
`unclassified_ratio`. Register the entrypoints with `register_workflow` and return
results matching the [classification response](classification_agent_runner.go)
and [recommendation response](run_analysis_workflow.go) decoding contracts.
Verify the exact filenames and entrypoints in **Scripts** for the tenant before
enabling either stage. Uploading a script into another tenant does not satisfy
these dependencies.

The normal analysis path selects at most **20 unmatched failures per summary** for
live agent work. Remaining unmatched failures are marked `agent_capped`. Shadow
work is not subject to that 20-failure limit.

Live and shadow classification share a **500,000-token threshold** per summary,
counting recorded input and output tokens. It stops additional work; it is not a
hard spending ceiling. Recommendation usage is counted separately.
These limits are defined in [fan-out](agent_classification_fanout_workflow.go) and
the [usage query](failure_classification_store.go).

### Data used by agents

The current failure prompt includes the full stored error, test name, test step,
and a representative hostname when available. Tools can add operator labels,
failure history, and run context. Historical and classified-failure error excerpts
are limited to 500 characters **per error field**; this does not cap the full prompt or total tool
output.

Agent conversations are sent to the configured LLM `/chat/completions` endpoint.
Agent workflows also attempt to save prompts, messages, and tool inputs and outputs
for debug views. These are data inputs and stored debug records to account for when
configuring the service. See [failure context](failure_classification_activities.go),
[history queries](failure_classification_store.go),
[Agent execution](../agent/agent_workflow.go), and the [LLM data flow](../llm/README.md).

## Operator feedback

Editing a failure’s category saves an operator correction and its history. It does not rerun analysis, replace the recommendation, or change PASS/FAIL. It can influence a recommendation computed afterward, if that analysis reads the corrected failure. Recommendation inputs prefer the operator’s category over the classifier’s.

Category feedback is entered on the **Screen Test report** (`/screen-test/report/{workflowID}/{hostname}`):

1. Expand the relevant node's failed-test details or failure accordion.
2. Use **Confirm CATEGORY** to record the displayed classifier category, or **Edit** to
   choose a category and select **Save category**. **Edit** also revises an existing label.

See the
[report controls](screentest_ui_report_subrow.go) and
[correction endpoint](screentest_api_corrections.go).

A result override is a separate action that changes the test result;
it can also supply an operator category when correction capture is enabled.

PRISM stores the latest operator label separately from the original classifier
category and appends correction history. Later per-failure agents can read labels
recorded in the last 90 days for the same exact test name, within the tenant, through an
optional tool call. Recommendation inputs prefer
an operator label over the classifier category for the eligible failure rows they
read. Saving feedback does not rerun an existing
analysis. See [correction storage](failure_classification_store.go),
[override capture](classification_corrections.go), and
[recommendation input selection](run_analysis_store.go).

Corrections do **not** update the [fixed-rule table](regex_classifier.go), and the
matcher does not read them. The same rule can classify a new identical failure
the same way until the rule is changed in code and deployed. 

## Troubleshooting

### Find the Temporal workflows

The summary number at the end of `/screen-test/prism-runs/{summaryID}` is the
search handle for its analysis. Start with the run-analysis workflow, then follow
its child workflows:

| Layer | Registered workflow name | Deterministic workflow ID |
| --- | --- | --- |
| Summary analysis | `prism-screentest-run-analysis-workflow` | `prism-run-analysis-<summaryID>` |
| Per-summary fan-out | `prism-agent-classification-fanout-workflow` | `screentest-fanout-summary-<summaryID>` |
| Live per-failure classification | `prism-agent-classification-workflow` | `agent-classification-<failureID>` |
| Shadow per-failure classification | `prism-agent-classification-workflow` | `agent-classification-shadow-<failureID>` |

See the [analysis workflow](run_analysis_workflow.go),
[fan-out](agent_classification_fanout_workflow.go), and
[per-failure runner](classification_agent_runner.go).

### Classification states

These states describe a failure's classification, not the status of the summary's
analysis workflow. See the [state model](results/models.go),
[agent outcome handling](classification_agent_runner.go), and
[fan-out limits](agent_classification_fanout_workflow.go).

| State | Meaning |
| --- | --- |
| `pending` | No classification row exists. This is an implied state, not a value stored in the classification table. |
| `regex_matched` | A fixed rule supplied a category. |
| `regex_unmatched` | No fixed rule matched; the failure is eligible for enabled agent work. |
| `agent_running` | A per-failure agent claimed the row. A retry from the same Temporal Run ID can reclaim it; other orphan cases below do not recover automatically. |
| `agent_classified` | The agent supplied a supported category other than `UNKNOWN`. |
| `agent_errored` | Agent classification failed or returned an invalid result. |
| `agent_capped` | Fan-out skipped the failure at its selection limit, or the runner received `MaxIterationsReached` without a script error or an `ERROR` choice. |
| `unclassifiable` | The agent returned `UNKNOWN`; no new category was assigned. |
| `budget_exhausted` | Fan-out skipped the failure because the recorded classification token threshold was reached. |

On iteration exhaustion, the current Agent returns `Choice: "ERROR"` together
with `MaxIterationsReached: true`, without a script error. The runner checks
`ERROR` first, so this result becomes `agent_errored`.

For `agent_running`, search the per-failure workflow ID above and compare its Run
ID with the row's `claimer_run_id`. The current lock can recover only when the same
workflow execution retries. Three orphan classes do not self-heal: older rows with
no `claimer_run_id`, claims whose workflow continued as new or was manually
replayed, and child workflows canceled by their parent fan-out. After confirming
that no live workflow owns the claim, these rows require a manual database update;
the repository has no automated recovery path. See the
[claim rules](failure_classification_store.go).

### Investigate a symptom

Use your installation's dashboards and [metrics guide](METRICS.md)
for dispatch and classification trends and agent duration.

Useful operational signals include dispatch outcomes, rule matches, agent outcomes
and token usage, and correction write errors. Their exact instrument names and
recording code are in [Screen Test metrics](screentest_metrics.go),
[agent and dispatch metrics](screentest_agent_metrics.go), and
[correction metrics](screentest_correction_metrics.go).

## Developer reference

PRISM stores parsed failures, classification state and reasoning, summary analyses,
usage metrics, the latest correction, and correction history in Screen Test tables.
Reads and writes use tenant-scoped keys and queries. Use current stores and the
cumulative [schema](../../schema/) to understand the data model.

| Area | Source |
| --- | --- |
| Dispatch and analysis lifecycle | [Dispatcher](run_analysis_dispatch.go), [workflow](run_analysis_workflow.go) |
| Rule and agent classification | [Rules](regex_classifier.go), [fan-out](agent_classification_fanout_workflow.go), [runner](classification_agent_runner.go) |
| Classification data and feedback | [Models](results/models.go), [classification store](failure_classification_store.go), [correction API](screentest_api_corrections.go) |
| Recommendation data | [Analysis store](run_analysis_store.go), [tool activities](run_analysis_activities.go) |
| PRISM pages | [List](screentest_ui_prism_runs.go), [detail](screentest_ui_prism_detail.go), [trace query](prism_trace_store.go) |


Run these suites from the Remediation Orchestrator repository root
(`remediation-orchestrator/` in the enclosing source checkout):
```sh
bazel test \
  //modules/screentest:screentest_test \
  //modules/screentest/classifiertest:classifiertest_test \
  //schema:schema_test \
  --test_timeout=600 --test_output=errors
```

The Screen Test target uses reviewed reference fixtures under `testdata/`;
these are test inputs, not automatically deployed workflow scripts.
The [classifier fixture suite](classifiertest/regex_accuracy_test.go) checks coverage
and accuracy on a defined subset of its fixtures.
