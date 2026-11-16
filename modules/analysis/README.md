# Analysis Module

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`analysis`: Documented setup.** Log analysis and workflow summaries use the configured LLM and recorded history.
> Prerequisites: Configure the LLM selection policy and populate the history or causal data needed by each function.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

The Analysis module exposes LLM-backed log analysis, causal workflow summaries,
deterministic causal graph query views, and node breakfix chronology for workflow
scripts.

## Configuration

```toml
[modules.analysis]
default_capability = "standard"
# default_model = "model-id" # Optional override; otherwise the configured LLM selection policy is used.
# logs_prompt_template = """Analyze the following GPU compute machine failure logs..."""
```

## Starlark

```python
log_analysis = analysis.analyze_logs(
    recommendations = "System analysis results",
    drain_reason = "Node failure",
    known_issue_owner = "hardware maintenance team",
)

history_summary = analysis.summarize_node_workflow_history(
    node_id = "pool0-00041",
    limit = 5,
    lookback_days = 7,
    include_current = True,
)

graph_index = analysis.query_workflow_causal_graph(
    node_id = "pool0-00041",
    view = "index",
    limit = 5,
    lookback_days = 7,
)

failure_evidence = analysis.query_workflow_causal_graph(
    node_id = "pool0-00041",
    view = "failure_evidence",
)

breakfix_chronology = analysis.query_node_breakfix_chronology(
    node_id = "pool0-00041",
    limit = 5,
    lookback_days = 7,
)
```

### analyze_logs

- `recommendations` (required): collected recommendations from system analysis
- `drain_reason` (optional): the original reason for the node being drained
- `known_issue_owner` (optional): the owner of the known issue; leave empty if unknown

### summarize_node_workflow_history

- `node_id` (required): node hostname to summarize
- `limit` (optional): maximum number of workflows to summarize
- `lookback_days` (optional): node history lookback window
- `include_current` (optional): include the current workflow first when called from a workflow
- `show_evidence` (optional): include the LLM input packets used to produce the summary

### query_workflow_causal_graph

Graph-backed only. The default `index` view is intentionally small so agents
must request evidence views deliberately.

- `node_id` (required): node hostname to inspect
- `view` (optional): one of `index`, `graph_brief`, `failure_evidence`, `resolution_evidence`, `symptom_clusters`
- `limit` (optional): maximum number of workflows to inspect
- `lookback_days` (optional): node history lookback window
- `include_current` (optional): include the current workflow first when called from a workflow

### query_node_breakfix_chronology

History-backed only. Returns chronological `ENTERED_BREAKFIX` and
`EXITED_BREAKFIX` pairs from `node_history`.

- `node_id` (required): node hostname to inspect
- `limit` (optional): maximum number of breakfix entries to inspect
- `lookback_days` (optional): node history lookback window

## Data sent to the configured LLM endpoint

The module sends only the content needed by each LLM-backed operation:

- `analyze_logs` sends the supplied recommendations, drain reason, and known
  issue owner.
- `summarize_node_workflow_history` sends node-history metadata, drain reasons,
  causal signal content, and the selected agents' and tools' input and output
  content.
- `query_workflow_causal_graph` may send compact causal subgraph evidence,
  including selected agent and tool input and output content, when the
  `graph_brief`, `failure_evidence`, or `resolution_evidence` view needs an LLM
  summary that is not cached. The `index` and `symptom_clusters` views do not
  call the LLM endpoint.

The breakfix chronology query is deterministic and does not call the LLM
endpoint.
