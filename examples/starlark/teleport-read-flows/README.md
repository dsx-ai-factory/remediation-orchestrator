# Read flows through Teleport

Three programs that only read, and reach every host and cluster through Teleport with an identity that cannot change one:

| Program | What it does |
| --- | --- |
| `node_lookup.star` | Look up a node: first what a node page would show (Slurm state and reason, who set it and when, jobs, reservations, the cluster manager's device record with the power state, the orchestrator's own record), then the agent picks further reads from a fixed catalog, one at a time, depending on what the earlier reads showed, and ends with one of eight outcome options and a short answer. |
| `kube_node_lookup.star` | The same lookup for a node of a Kubernetes cluster: first what `kubectl describe node` would show (ready or not, cordon, taints, conditions, the pods on the node with the state of their containers, the node's events), then the agent picks further reads from a catalog of six, and ends with one of the same eight outcome options. |
| `node_watch.star` | Wait for a condition, then report: the operator describes one or more conditions in one text, the model turns the text into a plan of fixed checks, the program repeats the checks until they hold or the time is up, and the model writes the report. |

![The components of the read flows and the data flow of one lookup](read-flows-components.svg)

No program asks a policy engine or a person before a read. What keeps them safe is fixed in three places:

1. **The Teleport role.** The two Slurm programs connect with the Teleport identity `readonly` (`teleport_identity = "readonly"` on
   every `ssh.execute`). Its role allows one login that has no sudo, on the cluster's login node and compute nodes, with
   short-lived certificates and no forwarding or file copy. A command that would change something is refused by the
   host, and a host outside the role is refused by Teleport.
2. **The catalog.** The lookup's agent chooses among up to sixteen named read tools. It never names a host and never writes a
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

The fixed reads, on the Slurm control host: `scontrol show node`, `sacctmgr show event` (who set the state, when and
why), `squeue` for the node, `scontrol show reservation` when the node is in one, and the cluster manager's device
record with the power state.

The catalog the agent chooses from:

| Tool | Reads | Where |
| --- | --- | --- |
| `read_node_uptime` | `uptime`: does the node answer, did it restart, is it under load | node |
| `read_slurmd_service` | `systemctl is-active slurmd` | node |
| `read_failed_services` | `systemctl --failed`: which services are in a failed state | node |
| `read_kernel_log` | kernel messages of warning level and above: GPU errors, link changes, memory and file system errors | node |
| `read_slurmd_log` | the last lines of the Slurm daemon's log | node |
| `read_gpu_state` | `nvidia-smi` | node |
| `read_gpu_diagnostic` | `dcgmi diag -r 1`; loads the GPUs briefly, so only on a node without a job | node |
| `read_partition_overview` | `sinfo -N -l` | control host |
| `read_recent_jobs` | `sacct` for the node, the last two days, ended jobs included | control host |
| `read_job_queue_again` | `squeue` for the node | control host |
| `read_health_check` | the site's own health check in its report-only mode; offered only when the program names one | node |
| `read_bmc_event_log` | the hardware event log of the node's management controller (`ipmitool sel elist`); offered only when the program names the command | node |
| `read_bmc_chassis_status` | power state, power and cooling faults, the last power event (`ipmitool chassis status`); offered only when the program names the command | node |
| `read_lustre_state` | `lfs df -h`: usage per storage target, inactive targets | node |
| `read_filesystems` | `df -hT`, the shared file systems included | node |
| `read_fabric_ports` | `ibstat` | node |

The catalog starts with the reads operators use most widely (service and host state, logs) and ends with the ones
used least.

The outcome options:

| Outcome | Meaning |
| --- | --- |
| `IN_SERVICE` | in service, and nothing read points at a problem |
| `IN_SERVICE_DEGRADED` | in service, but a read shows a problem on it |
| `OUT_PLANNED` | out of service on purpose, and nothing read points at a fault |
| `OUT_FAULT` | out of service, and the reads show a fault that is still there |
| `OUT_RECOVERED` | out of service in Slurm, but what took it out is over and the node is healthy again; returning it is a person's decision |
| `UNREACHABLE` | the node is down or did not answer |
| `NOT_ALLOWED` | Teleport refused the read-only identity on this node |
| `UNCLEAR` | the reads do not settle it |

`REFUSED` comes from the program itself, before any read: the node is not in the node registry.

The result holds the outcome (`verdict`), a short answer, the facts of the fixed reads, the tools that were offered
and, for every fixed read, the host, the command and the id of the Teleport session it ran in. The agent's own reads
are on the agent run page (`/system/agents`), each with its Teleport session id, which is the `sid` of the session's
events in Teleport's audit log.

Settings, at the top of the program: `EXTRA_READS` (how many catalog reads the agent may spend, default 8; a
deployment may override the number with `{"extra_reads": N}` under kv collection `teleport_read_flows`, key
`lookup_settings`), `CLUSTER_MANAGER_COMMAND` (default `cmsh -c "device use {node}; status; power status"`; empty
skips the record) and `HEALTH_CHECK_COMMAND` (empty by default; set it to the site's health check in a mode that only
reports), `BMC_EVENT_LOG_COMMAND` and `BMC_CHASSIS_COMMAND` (empty by default). The commands are part of the program
on purpose: a command never comes from a stored setting or from the model.

The two reads of the management controller need a grant on the node. `ipmitool` needs root, and a login with access
to the IPMI device could also power the node off, so the safe grant is one sudoers line for exactly the two read
commands, and the program then names them with `sudo -n`:

```
svc-read ALL=(root) NOPASSWD: /usr/bin/ipmitool sel elist last 30, /usr/bin/ipmitool chassis status
```

What the read-only login needs on the hosts for these reads: no sudo; read access to the journal (membership in the
group that may read it); on the control host, a cluster manager profile that can read device state.

## Look up a Kubernetes node

```bash
curl -X POST "$NRO/api/v1/script/kube_node_lookup.star/kube_node_lookup" -H 'Content-Type: application/json' \
  -d '{"node": "worker-07", "question": ""}'
```

The fixed reads, through the Kubernetes module: the cluster's nodes (ready, cordon, taints, GPUs), this node's
conditions, the pods scheduled on it across namespaces with the state of their containers (ready count, restarts,
the waiting or termination reason, how the most restarted container last ended), and the node's newest twenty
events. An event that says the node was not ready or was rebooted becomes a fact of its own, `went_not_ready`.
Whether the node is in service is computed from them: it is ready, not cordoned, and holds no taint that keeps pods
away.

The catalog the agent chooses from. No tool takes an argument: the tools that read pods take the unhealthy pods of
this node, at most four, and the module refuses a pod that is not scheduled on the node.

| Tool | Reads |
| --- | --- |
| `read_unhealthy_pod_events` | the events of the node's unhealthy pods: why a container cannot start, is restarted or was killed |
| `read_unhealthy_pod_logs` | the end of their logs; of a restarting container, what its previous run wrote |
| `read_node_events` | the node's newest thirty events |
| `read_node_agents` | the node's own agents: its DaemonSet pods and its pods in the system namespaces |
| `read_all_pods` | every pod on the node with its state |
| `read_cluster_nodes` | all nodes of the cluster: ready, cordon, taints |

The outcome options are the eight of `node_lookup.star`, read for Kubernetes: a workload pod that fails for its own
reasons (its command, its image name) leaves the node `IN_SERVICE`; a failing agent of the node, a pressure
condition or missing GPUs make it `IN_SERVICE_DEGRADED`; a node whose ready condition is Unknown is `UNREACHABLE`.
A cordon or a taint says that a node is out of service, not why, so a node that is out is sorted in this order: a
fault that is still there (a condition that is not as it should be, a taint that Kubernetes set for one, an
unhealthy agent of the node) is `OUT_FAULT`; a node whose events show a time in which it was not ready or did not
report, and that is healthy again, is `OUT_RECOVERED`; a node with neither is `OUT_PLANNED`, and the answer says
that Kubernetes does not record who cordoned it or why. `REFUSED` comes from the program: the name is not a node
name, or the cluster has no such node.

The program checks the agent's outcome against four facts and corrects an outcome that contradicts one of them:
whether the node is in service, whether it reports at all (a ready condition of Unknown), whether one of its own
agents is unhealthy, and whether its events show a time in which it was not ready. The agent's own choice stays in
the result, and the program's reason is added to the end of the answer.

The program uses four functions this branch adds to the Kubernetes module, each bounded and each returning values
instead of a file: `kubernetes.list_node_workload(node)`, `kubernetes.read_node_events(node)`,
`kubernetes.read_pod_events(namespace, pod, on_node)` and `kubernetes.read_pod_log_tail(namespace, pod, ...,
on_node)`. The log text reaches the model and the workflow history without redaction.

What makes it read-only is the kubeconfig the Kubernetes module is given: it must come from an identity that may
only get, list and watch, such as a Teleport bot with a role like the one below and a Kubernetes group bound to the
built-in `view` role plus nodes, namespaces and events. The Kubernetes module has one kubeconfig for all programs,
so a deployment whose other programs change the cluster cannot run this one with a narrower identity yet.

```yaml
kind: role
version: v7
metadata:
  name: cluster-a-kube-read-flows
spec:
  allow:
    kubernetes_labels:
      cluster: cluster-a
    kubernetes_groups: [read-flows]
    kubernetes_resources:
      - kind: '*'
        namespace: '*'
        name: '*'
        verbs: [get, list, watch]
```

It needs the `llm`, `agent` and `kubernetes` modules. The agent's reads are on the agent run page; Teleport's audit
log has each of them as a `kube.request` event of the bot.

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
