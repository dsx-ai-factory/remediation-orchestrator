# maestro_env_check

Snippet scripts surfaced in the Remediation Orchestrator REPL UI.

Each `.star` file here is staged into Remediation Orchestrator's binary at build time
(per-file `copy_file` rule driven by the `SNIPPET_SCRIPTS` list in
`//internal/replserver:BUILD.bazel`, then embedded via Go's
`embed.FS`) and exposed in the REPL through:

- **Create REPL Session** dialog → "Script (optional)" dropdown that
  pre-populates the new session with the script.
- **Editor toolbar** in an active session → "Snippets" dropdown that injects
  the script at the current cursor position so the operator can edit before
  running.

## Adding a new snippet

1. Drop `<your_snippet>.star` in this directory.
2. Append the filename to `SNIPPET_SCRIPTS` in
   [`internal/replserver/BUILD.bazel`](../../internal/replserver/BUILD.bazel).
3. Append a matching entry to the `Snippets` slice in
   [`internal/replserver/repl_server.go`](../../internal/replserver/repl_server.go):
   ```go
   {
       ID:       "your_snippet",
       Name:     "Your Snippet (display name)",
       Filename: "your_snippet.star",
   },
   ```
4. Rebuild Remediation Orchestrator.

## Existing snippets

| File                                | UI name                       | Purpose |
| ----------------------------------- | ----------------------------- | ------- |
| `maestro_node_health_check.star`    | Remediation Orchestrator Node Health Check     | Check one node with `runbooks.health_check` via direct SSH, with an allocated-node guard. |
| `maestro_single_node_validation.star` | Remediation Orchestrator Single Node Validation | Run `runbooks.single_node_validation` on one node using an env-specific `cluster_config`. |
| `maestro_slurm_env_validation.star` | Remediation Orchestrator Slurm Env Validation  | End-to-end heartbeat: noderegistry + ssh+sg+sudo path on a mgmt and compute canary. |
| `maestro_ssh_validation.star`       | Remediation Orchestrator SSH Validation        | Check required direct SSH reachability and compute command transport, with advisory diagnostics. |

## Ad-hoc use

The `.star` files are plain text — copy any of them straight into the REPL
manually if you'd rather not go through the dropdowns.
