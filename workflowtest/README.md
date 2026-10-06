<a id="maestro-workflow-tests"></a>

# Remediation Orchestrator workflow tests

`maestro_workflow_test` runs caller assertions against a distinct production
`//cmd/maestro:maestro` process. Each test owns embedded PostgreSQL,
a full local Temporal server and namespace, one loopback simulator, bounded
`GET /status` readiness, graceful-then-forced teardown, and continuously drained
Remediation Orchestrator output. The output is streamed to the test log and retained under
`TEST_UNDECLARED_OUTPUTS_DIR`. The Remediation Orchestrator and Temporal listeners bind to host
loopback, and the shared HTTP client returns redirects as errors without a
follow-up request.

Run the BCM example with:

```sh
bazel test //workflowtest:bcm_close_node_workflow_test --test_output=streamed
```

The macro's caller contract is intentionally small: `srcs` contains the Go
assertions, `script` names one public-safe Starlark fixture, `config` names one
public-safe TOML template with exactly one `{{SIMULATOR_URL}}` placeholder, and
`deps` supplies only the caller's simulator/assertion imports. The macro fixes
the production binary, embedded PostgreSQL runfiles, local scheduling tags, CPU
reservation, timeout class, and lifecycle library so callers cannot omit them.

The example composes `testdata/test_close_node.star`, `testdata/maestro.toml`,
and `bcmsim.New()`. It loads the script through Remediation Orchestrator's production folder
loader, submits once through `POST /api/v1/script/test_close_node.star/test_close_node`,
and observes completion through the production query API. It asserts JSON
`queryResult=true`, the exact ordered `cmdevice/getNode` and `cmstatus/close`
requests, one matching close record, and final `node0001=CLOSED` state.

Public-boundary validation for this example is phase-delta scoped. It does not
claim that unrelated report-only findings in the complete projected tree have
been remediated or that the whole tree is ready for release.

To add another test with the same lifecycle, declare one macro target with its
own test source, script, config template, and simulator dependencies. Additional
simulators, generalized state/assertion frameworks, production behavior changes,
and migration of existing integration tests are deliberately outside this
surface.
