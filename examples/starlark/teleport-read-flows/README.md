# Read flows through Teleport

Two programs that only read, and reach every host through Teleport with an identity that cannot change one:

| Program | What it does |
| --- | --- |
| `node_lookup.star` | Look up a node: a short fixed baseline (Slurm state and reason, who set it and when, jobs, reservations, the orchestrator's own record), then the agent picks further reads from a fixed catalog, one at a time, depending on what the earlier reads showed, and answers. |
| `node_watch.star` | Wait for a condition, then report: the operator describes one or more conditions in one text, the model turns the text into a plan of fixed checks, the program repeats the checks until they hold or the time is up, and the model writes the report. |

Neither program asks a policy engine or a person before a read. What keeps them safe is fixed in three places:

1. **The Teleport role.** Both programs connect with the Teleport identity `readonly` (`teleport_identity = "readonly"` on
   every `ssh.execute`). Its role allows one login that has no sudo, on the cluster's login node and compute nodes, with
   short-lived certificates and no forwarding or file copy. A command that would change something is refused by the
   host, and a host outside the role is refused by Teleport.
2. **The catalog.** The lookup's agent chooses among six named read tools. It never names a host and never writes a
   command: the program binds the node into every tool through `tool_params`. The watch's model maps the text to a
   list of check kinds; the commands behind each kind are fixed in the program.
3. **The program's own checks.** The node must be in the node registry. Every node, job, reservation and service in a
   watch plan must appear word for word in the operator's text. Every call is bound to the login node and the nodes
   of the run (`allowed_hosts`), and the watch has bounds on interval, duration, number of conditions and nodes.

## Configuration

The programs need the SSH module with a named Teleport identity, next to whatever identity the module uses for its
other work:

```toml
[modules.ssh.teleport]
identity_path = "/etc/tbot/automation/identity"   # the module's own connection, unchanged
proxy_address = "teleport.example.com:443"

[modules.ssh.teleport.identities.readonly]
identity_path = "/etc/tbot/readonly/identity"     # a second Machine ID output, with the read-only role
user = "svc-read"                                 # the login without sudo that the role allows
```

A role for the identity, as a sketch (adapt the labels to your cluster):

```yaml
kind: role
version: v7
metadata:
  name: cluster-a-read-flows
spec:
  allow:
    logins: [svc-read]
    node_labels:
      cluster: cluster-a
      node_category: [login, gpu-compute]
    rules:
      - resources: [node]
        verbs: [list, read]
  options:
    max_session_ttl: 1h
    forward_agent: false
    port_forwarding: false
    ssh_file_copy: false
```

They also need the `llm`, `agent`, `slurm`, `noderegistry`, `history` and `kv` modules.

## Look up a node

```bash
curl -X POST "$NRO/api/v1/script/node_lookup.star/node_lookup" -H 'Content-Type: application/json' \
  -d '{"node": "gpu-node-02", "question": ""}'
```

The result holds a verdict (`IN_SERVICE`, `OUT_PLANNED`, `OUT_FAULT`, `UNREACHABLE`, `NOT_ALLOWED`, `UNCLEAR`, or
`REFUSED` for a node the registry does not know), a short answer, the facts of the baseline and, for every read, the
host, the command and the id of the Teleport session it ran in. The agent's own reads are on the agent run page
(`/system/agents`), each with its Teleport session id, which is the `sid` of the session's events in Teleport's audit log.

## Wait for a condition, then report

One argument, `conditions`: a text. Two examples:

- `Tell me when gpu-node-07 is drained and has no jobs left. Check every 2 minutes, stop after 6 hours.`
- `gpu-node-12 is coming back from maintenance. Let me know once it is back in service, reservation maint-gpu12 is gone from it, and job 884213 has started. Give it 12 hours.`

The checks a text can be turned into:

| Check | Holds when |
| --- | --- |
| node state | the node is `drained`, `draining`, `idle`, `allocated`, `down`, `up` or `in_service` |
| node has no jobs | no job runs on the node |
| job state | the job has `started`, is `running`, or has `finished` |
| reservation | the reservation is `gone_from_node` or `on_node` |
| service active | the systemd service on the node is active |
| node reachable | the node answers a command |

All conditions must hold, unless the text clearly asks for the first of several. A text that needs anything else (an
order of events, a count, a metric, a change) is refused with the reason, and nothing is read. Without an interval or
a limit in the text the watch checks every minute for six hours; the floor of the interval, the ceiling of the
duration and the size limits are the `SETTINGS` of the program, which a deployment overrides with a dict under kv
collection `teleport_read_flows`, key `watch_settings`.

The result holds the outcome (`MET`, `TIMED_OUT`, `CANNOT_CHECK`, `REFUSED`), the report, a one-line summary made
without the model, the plan, what every condition looked like at the end, each change seen with its time, and the
Teleport sessions of the last round.

## From an assistant

`cmd/read-flows-mcp` is a small MCP server over stdio with three tools: `nro_node_lookup`, `nro_node_watch` and
`nro_flow_result`. It only calls the script API above as the caller whose token it is given.
