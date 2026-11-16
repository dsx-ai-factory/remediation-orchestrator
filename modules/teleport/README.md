# Teleport

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`teleport`: Documented setup.** The outbound API integration connects to an operator-managed Teleport cluster.
> Prerequisites: Obtain [Teleport](https://goteleport.com/docs/installation/) under its applicable license and configure API access and identity; this is separate from NRO inbound authentication. Compatible server versions have not been qualified for this public release; review the Teleport API client version pinned in go.mod and verify compatibility with your server.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

The Teleport module lists the nodes registered in a Teleport cluster for Starlark scripts.
It can also sync those nodes into the knowledge graph on a schedule. It is separate from
Teleport sign-in (`auth.mode: teleport` in the Helm chart, `MAESTRO_ENABLE_TELEPORT_AUTH`),
which [Teleport authentication](../../sdk/auth/README.md#teleport-authentication) covers.

## Configuration

Enable the module with a `[modules.teleport]` table:

```toml
[modules.teleport]
identity_path = "/etc/tbot/identity/identity"
proxy_address = "teleport.example.com:443"

[modules.teleport.labels]
cluster = "cluster01"
```

| Key | Required or default | Meaning |
| --- | --- | --- |
| `identity_path` | Required | Path to a Teleport identity file inside the Remediation Orchestrator (NRO) container. |
| `proxy_address` | Required | Teleport proxy address with port, for example `teleport.example.com:443`. |
| `labels` | Empty | Label filters merged into every node query. They win over a caller's value for the same key. |
| `enable_knowledge_graph_sync` | `false` | Turns on the [knowledge graph sync](#knowledge-graph-sync). |
| `knowledge_graph_labels` | Empty | Extra label filters for the sync query. `labels` win on a shared key. |
| `knowledge_graph_property_labels` | `cluster`, `environment`, `node-type`, `node_category`, `provider`, `resource-group`, `site` | Allow-list of node label keys stored as fact properties. A non-empty list replaces the defaults; an omitted or empty list uses them. |

The module fails to load when `identity_path` or `proxy_address` is empty. With
`enable_knowledge_graph_sync = true`, it also fails unless `labels` or
`knowledge_graph_labels` is set. The module does not read the identity file at load, so
a missing or unreadable file shows up later, when the first `get_nodes` call or sync
run fails.

Before you turn on the sync, check its labels with `get_nodes`. A filter that matches no
nodes closes every Teleport fact ([knowledge graph sync](#knowledge-graph-sync)).

## Identity file

The module opens a new Teleport client for every page it requests and rereads the
identity file each time. A renewed file, such as one `tbot` writes, takes effect without a
restart. The module lists only the nodes Teleport returns to that identity.

Mount the identity file into the NRO container, for example with the NRO chart's
`extraVolumes` and `extraVolumeMounts` values
([chart passthroughs](../../helm/docs/configuration/environments.md#tune-the-charts-through-passthroughs)).
With the Helmfile stack, the `[modules.teleport]` table goes in the state file's
`config.toml`. This state example mounts a Secret whose `identity` key holds the identity
file. With plain Helm, `extraVolumes`, `extraVolumeMounts` and the `config.toml` value
that holds the `[modules.teleport]` table sit at the root of the chart values, without the
`remediation-orchestrator:` wrapper.

```yaml
remediation-orchestrator:
  extraVolumes:
    - name: teleport-identity
      secret:
        secretName: teleport-identity
  extraVolumeMounts:
    - name: teleport-identity
      mountPath: /etc/tbot/identity
      readOnly: true
config:
  toml: |
    # ... your existing settings ...

    [modules.teleport]
    identity_path = "/etc/tbot/identity/identity"
    proxy_address = "teleport.example.com:443"
```

The chart does not run `tbot`, so your renewal process must keep that Secret current.
The example mounts the Secret without `subPath`, so Kubernetes can refresh the mounted
file after the Secret changes.
When the identity expires, `get_nodes` and the sync fail until a renewed file appears.

## Starlark

`teleport.get_nodes(hostname="", labels={})` returns a list of `teleport.Node` values with
these attributes: `name` (the Teleport resource name), `hostname`, `friendly_name` and
`labels`.

`hostname` is a case-insensitive search keyword, not an exact hostname filter. Teleport
returns every node whose name, hostname, address, public address, label key or value, or
command label contains it. Compare `node.hostname` for an exact match:

```python
target = "gpu-1"
nodes = [n for n in teleport.get_nodes(hostname=target) if n.hostname == target]
node = nodes[0] if nodes else None
```

`labels` is a dict of label filters. The module merges them with the configured
`labels`, and the configured value wins on a shared key. A script can therefore narrow
the configured scope but not widen it. The module requests 1,000 nodes per page and
returns the nodes from every page.

## Knowledge graph sync

With `enable_knowledge_graph_sync = true`, the module registers a Temporal schedule with
the logical ID `teleport-sync-knowledge-graph`. A multitenant deployment prefixes the ID
with `<tenant ID>:<tenant UUID>:`. The schedule starts the workflow
`teleport/sync_knowledge_graph` every 5 minutes, with up to 3 attempts, a 5-second first
retry interval and a backoff coefficient of 2. Within one attempt, the `get_nodes`
activity retries a failed listing under the default activity retry policy until 30
minutes have passed since the activity was scheduled. A listing that fails at once, such
as an access-denied error, stops after about 20 minutes, because the next retry would fall
past that limit. While a run is still in progress, the
schedule skips its 5-minute starts. A script's `teleport.get_nodes` call waits through
the same retries. The sync lists nodes with `knowledge_graph_labels` merged with
`labels`.

Each node becomes a fact in the `teleport` system, keyed by the node name. A fact carries
`hostname`, `teleport_node_id` (the node name), `friendly_name` when it is non-empty (for a
node, the same value as `hostname`), and each allow-listed label that has a non-empty value.

Each successful sync replaces the tenant's Teleport facts with what Teleport returns, and
closes the facts of nodes that Teleport no longer returns. Closed facts remain queryable
as history. A failed node listing changes nothing. A successful listing that returns no
nodes closes every Teleport fact on the next run. A label filter that matches no nodes
causes this, and so does an identity whose roles show it no nodes.

## Metrics

`maestro_teleport_get_nodes_duration_seconds` is a histogram of the time `get_nodes`
takes across all pages. Its attributes are `success` (`true` or `false`),
`proxy_address`, `datacenter_name` and `tenant`. The metrics module adds the last two.

## Limits

- `hostname` is a keyword search, not an exact filter. Refer to [Starlark](#starlark).
- The sync passes every discovered node to one activity as a single Temporal payload. A
  very large fleet can exceed Temporal's payload size limit.
- `get_nodes` has no check for a repeated pagination cursor and no limit on the number
  of pages. While the Teleport server keeps returning a cursor, the call keeps
  requesting pages.
- A node that Teleport returns on two pages appears twice in the result. The sync then
  fails with `duplicate key in batch` and changes nothing until a listing returns each
  node once.

## Testing scripts

`test.teleport_fake` serves a fake Teleport node listing for script tests. Refer to
[SCRIPT_TESTS.md](../../cmd/maestroctl/SCRIPT_TESTS.md) for how to use it.
