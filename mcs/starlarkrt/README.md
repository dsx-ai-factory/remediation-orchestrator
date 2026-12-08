# Local renderer runtime

This package connects trusted local Starlark renderers to MCS state and command
execution. It uses the SDK's [`CoreStarlarkBuiltins`](../../sdk/scriptrt) and the
same `ExecFileOptions` / `starlark.Call` execution path as `sdk/scripttest`.
Both hosts use [`mcs/renderer`](../renderer) for registration, queue reservation,
primitive dispatch, cancellation and response validation. That shared package
has no dependency on either script executor; `sdk/scripttest` retains its own
execution lifecycle. Application protocols stay in external script bundles.

## Entrypoint

Use `New(ctx, cluster, options)` as the SSH bridge command handler. Call
`Load(root, entrypoint, config)` before starting the bridge, supplying an explicit
module root, a root-relative entrypoint and a configuration dict. The entrypoint
exports:

```starlark
def configure(cluster, config):
    def render(call):
        return {"stdout": call.node.state + "\n", "exit_code": 0}
    cluster.on_render("node-01", "example-probe", render)
```

Renderer node selections come from the explicit configuration dict.
`cluster.on_render(node, substring, handler, nodes=None)` tries matching substrings for each executed primitive, longest first.
Equal-length matches use lexical order. The control target is `mcs-scontrol`.
The default bridge aliases (`""`, `"default"`, and `"unknown"`) use that control
route when they do not name an actual simulated node. Other unknown targets do
not acquire a control route.

The optional `nodes` list limits copying for callbacks that need only part of
the inventory. Omitted or `None` retains the full snapshot; `[]` leaves
`call.nodes` empty while keeping `call.node` available. A list of node IDs or
serials captures only those nodes, keyed by canonical ID, with duplicates removed.
The list is validated and copied during registration, so later list mutations
do not change the scope. Control-route aliases are not snapshot node IDs.

A selected handler receives a post-action `call` value with `target`, `command`,
`sequence`, `mode`, `action`, `node`, `nodes`, and `env`, following the script test
SDK's snapshot contract. `call.env` is a frozen dict of the current SSH request's
environment variables, including exports from the managed command wrapper. It
is empty when the request supplies none and never inherits the server process's
environment. Managed exports override SSH session values. Captured environment
names and values are limited to 1 MiB in total per request. Ordinary handlers
without render routes keep streaming unused environment values without capture.
Renderer configuration and explicit command arguments remain available.
Returning `None` tries the next matching handler. If all handlers decline, the Go
renderer uses its ordinary unfiltered, lazy live inventory and reservations;
the snapshot scope applies only to the callback. The command action is not
executed again. A response dict can contain
`stdout`, `stderr`, and `exit_code`. Errors fail the command after any state
changes already applied. They do not roll back those changes.

The ordinary shell dispatcher retains gates, cleanup, and grouped execution.
Only matching executed primitives reach the callback. State snapshots remain
isolated while callbacks or uploads run. Each route retains submission order;
callbacks run serially outside the MCS state lock. `Options.CallbackTimeout`
bounds initialization (including imports and `configure`) and each active callback.
All script execution also has a 10-million-step limit. Waiting for a callback's
execution slot does not consume its execution timeout; parent cancellation still
interrupts the queue wait. See [the test API](../../cmd/maestroctl/SCRIPT_TESTS.md)
for the snapshot fields and command execution contract.

## Host capabilities

Renderers import the native host in entrypoints and imported scripts:

```starlark
load("mcs_runtime", "host")
```

The host provides:

- `host.now()` returns a UTC RFC3339 timestamp.
- `host.decode_base64(text, default=...)` decodes a base64 string. An invalid
  value returns the explicit default, or raises an error when no default is set.
- `host.post_form(url, fields, file_field, file_name, body,
  content_type="application/json")` sends a multipart POST. It returns
  `status_code`, `body`, and `error`. HTTP errors retain their status. Network
  failures return status zero with an error. Cancellation propagates.

HTTP calls have a 10-second timeout and a 1 MiB response limit. Redirects are
not followed. The host exposes no subprocess, process environment, or filesystem
capabilities to Starlark. Imported files, including symlink targets, must stay
within the explicit root. Cyclic imports and missing configuration entrypoints
are errors.

The caller supplies renderer settings through `config`. Application-specific
upload configuration belongs in command arguments or the SSH request environment. Renderers can use
`host.post_form` to upload results to the destination supplied by their caller;
the loader does not configure an object-store client or credentials.
