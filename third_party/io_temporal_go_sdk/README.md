# Temporal Go SDK patches

## workflow_replayer_isolated_cache.patch

Temporal's workflow replayer creates a `WorkerCache` backed by the process-wide
sticky workflow cache. When replaying an incomplete history, the workflow
context remains cached even though the one-shot replayer cannot receive another
workflow task. Maestro's script indexer repeatedly analyzes running workflows,
so those retained replay contexts displace live workflow state and retain their
Starlark runtimes.

This patch gives each workflow replay an isolated cache with caching disabled.
The replay still processes the complete supplied history, while its workflow
context is cleared when the call returns. Live Temporal workers continue using
the process-wide sticky cache.

The patch targets `go.temporal.io/sdk` v1.39.0. When upgrading the SDK, verify
whether workflow replays still use `NewWorkerCache`. Remove the patch if replay
state is isolated upstream; otherwise regenerate it against the new version.

To regenerate the patch:

1. Check out the SDK version from `go.mod`.
2. Apply the isolated-cache change.
3. Run `gofmt` on the changed SDK files.
4. Generate a zero-context patch with `git diff --unified=0`.
5. Anchor insert-only hunks on the surrounding function declaration or closing
   brace so Bazel's patch tool places them correctly.
