# Monitor

The Monitor module provides a unified interface for cluster and node information so operators and engineers can investigate node issues. It requires the History module. Slurm and Node Registry are optional; configure them separately when their node details or Teleport identifiers are needed.

## Configuration

Enable the module with a `[modules.monitor]` table. All fields are optional unless noted by the feature description below.

```toml
[modules.monitor]
jira_issue_base_url = "https://jira.example.com/browse/"
jira_issue_projects = ["OPS", "PLATFORM"]
provider_issue_base_url = "https://support.example.com/portal/"
provider_issue_prefix = "VENDOR"
hostname_group_pattern = "^(\\w+)-"
hostname_group_label = "Rack"

[[modules.monitor.dashboard_links]]
title = "Node Health Dashboard"
url = "https://dashboards.example.com/d/node-health?datacenter={datacenter}"

[modules.monitor.teleport_console]
proxy_address = "teleport.example.com:443"
identifier_key = "teleport"
```

The issue fields configure ticket and queue links. Leave `provider_issue_prefix` empty when the provider uses numeric or UUID ticket IDs. Explicit Jira and provider prefixes take precedence over this unprefixed provider fallback. `dashboard_links` are displayed in their declared order; omitting the list hides the Cluster Health card. Dashboard URLs must be absolute HTTP(S) URLs. They may contain the literal `{datacenter}` token in query-parameter values, where it is replaced with the URL-escaped request datacenter. The value comes from the top-level `datacenter` field in the Remediation Orchestrator deployment configuration. Other placeholders and token locations are rejected. URLs without the token are unchanged.

The hostname fields optionally group rows on the overview page. Both Teleport fields must be set to enable console links, and the configured identifier must exist in Node Registry.

## Local Development

1. Follow the Configuring local Remediation Orchestrator instructions in [SCRIPT_DEVELOPMENT.md](../../SCRIPT_DEVELOPMENT.md). The example configuration at local_config.example.toml includes Monitor, History, Slurm, and Node Registry.
2. To load local UI test data, set `MAESTRO_POPULATE_HISTORY_DB=true`. Also set `MAESTRO_POPULATE_SLURM_DB=true` if you want Slurm-backed node data. See the [configuration README](../../config/README.md).
3. Follow the Running local Remediation Orchestrator instructions in [SCRIPT_DEVELOPMENT.md](../../SCRIPT_DEVELOPMENT.md).

The overview is available at <http://localhost:6787/monitor>. Individual node pages use the `node` endpoint, for example <http://localhost:6787/monitor/node?nodeId=node-0130>.

## Running Tests

Run `bazel test //modules/monitor:monitor_test`.
