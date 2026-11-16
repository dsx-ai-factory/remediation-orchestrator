# Runbooks replay tests

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`runbooks`: Adaptation required.** Recovery routines assume compatible targets, executors and diagnostic tools.
> Prerequisites: Provide SSH or other executors, diagnostic payloads and any required licenses; operator runbooks and external histories are not bundled.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

The `*_replay_test.go` files in this directory include eleven optional history-based
suites for host recovery, validation, diagnostics and runner behavior. They are part
of `//modules/runbooks:runbooks_test` in the public checkout, or
`@nv_maestro//modules/runbooks:runbooks_test` from the primary monorepo root.
Each suite names its required `*_HISTORY_DIR` environment variables and skips when
they are unset. Histories are not distributed; supply matching fixtures and operator
configuration explicitly through Bazel `--test_env`. Host and validation suites
also require the expected-outcome files described in their source and have no
bundled recorder. The self-contained DCGM replay tests run without these external
histories.

## Recording histories

Three suites include opt-in recording:

| Suite and setup instructions | Recording flag |
| --- | --- |
| [Runner boundary](runner_boundary_replay_test.go) | `RUNNER_BOUNDARY_RECORD=1` |
| [Diagnostic boundary](diagnostic_boundary_replay_test.go) | `DIAGNOSTIC_BOUNDARY_RECORD=1` |
| [Legacy runner boundary](runner_boundary_legacy_replay_test.go) | `RUNNER_BOUNDARY_LEGACY_RECORD=1` |

These recorders use a local Temporal test server and fake activities; they do not
execute private tools. Follow the commands, configuration and producer
prerequisites in the linked test files. Legacy recording requires a producer
selecting the supported old version branches; setting a recording flag does not
select them.

These contributor harnesses do not generate fixtures for every suite. Use a fresh
output directory and retain the producer revision and settings. Recording current
code creates a new baseline; replaying a retained baseline tests compatibility
across revisions. Generated histories contain configuration and activity payloads
without redaction. Review them before sharing, and keep private configuration and
histories outside the public repository.
