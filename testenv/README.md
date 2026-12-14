# Restarting an application over persistent test services

`NewServices` owns an isolated PostgreSQL server and Temporal namespace. Pass it
through `Config.Services` to successive `New` calls. Close the old application
before creating its replacement. Its HTTP listener, worker, module connections,
database pool and Temporal client are recreated; stored rows and execution
histories remain in the original services.

Give each application a distinct `WorkerIdentity` when assertions need to match
activity execution to an instance. A caller-owned simulator belongs outside the
application configuration if it must remain alive across the restart. Supply its
address through module configuration; `Config.Simulators` remains application
owned and is stopped with that application.

Services refuses to close while an application borrows it. Close applications
first, then services, then a caller-supplied Temporal server. Failed application
initialization releases its borrow only if cleanup succeeds. If cleanup fails,
`New` returns the error and transfers the retryable application cleanup to Services.
`Services.Close` retries that cleanup before checking leases or closing persistent
dependencies; another failure keeps both the cleanup and lease for the next retry.
Without Services, failed initialization returns a non-nil, cleanup-only
Environment together with the error if a registered cleanup fails. Retry Close
on that handle until it succeeds; it is not a usable application. Successful
constructor cleanup still returns a nil Environment. Register cleanup for any
non-nil constructor result before checking its error. Panic and Goexit paths
attempt cleanup but cannot return a handle; preserve caller-owned cleanup for
resources supplied by setup hooks on those paths.

If `NewServices` itself fails, it attempts the cleanup callbacks already registered
with Services. Its result is nil when those callbacks succeed. If a registered
callback fails, it returns a non-nil cleanup-only handle together with the joined
initialization and cleanup errors. Retry `Close` on that handle until it succeeds;
never pass it to `Config.Services`. A dependency constructor's internal cleanup is
outside this retry handle when it returns no dependency; for example, a failed
`postgres.Start` does not register `pg.Close` with Services.

`Close` stops worker polling, then waits for tracked activity handlers to return
before closing application clients, modules or pools. `Config.ActivityDrainTimeout`
bounds each wait (ten seconds by default). A drain timeout returns an error while
keeping those resources and the Services lease for a later `Close` retry. New
activity handlers are refused once draining begins.

Bootstrap reconciliation uses a buffered schedule trigger. When a previous
application left a reconciliation running, the replacement completes it and then
runs the queued bootstrap reconciliation within the environment deadline.

This exercises application recreation inside the test process. It does not
establish operating-system process death, pod rollout or hardware recovery.

Persistent Services currently supports static module configurations. Dynamic
tenant runtime-cache teardown requires a separate lifecycle contract and is
rejected explicitly.

## Execution metrics

`Config.MetricsHandler` optionally supplies the Temporal client's metrics handler.
It applies to owned servers, namespaces on borrowed servers, and each application
that borrows persistent Services. A nil handler keeps the SDK's default behavior.
The existing secrets, tenant and identity context propagators remain installed.
An explicit handler also enables the application's normal tenant metric tags on
workflow and activity metrics.

The caller owns the handler and its meter provider. Keep them alive until the
application closes; a shared provider can retain cumulative counters across
application replacements. `Environment.MetricReader` separately captures native
module metrics. Tests that export both kinds of telemetry must collect that
reader and the caller's reader; configuring a handler alone does not configure a
Prometheus endpoint or an OTLP destination.

## Execution tracing

`Config.TracingInterceptor` optionally installs the same Temporal interceptor on
the namespace client and its worker, including owned, borrowed and replacement
applications. Construct it with the production `telemetry.TemporalSpanStarter`
and a caller-owned OpenTelemetry tracer. Keep the provider/exporter alive until
the application closes. A nil interceptor preserves existing behavior.

Tracing headers coexist with secrets, tenant and identity context propagation.
This option exports real Temporal workflow/activity spans. With `Config.TraceScriptFunctions` explicitly enabled, a recorded script
workflow also exports nested `Starlark:<function>` spans with execution/tenant
identity. Replay emits no new function spans; function arguments, results and
error text are excluded. Function timestamps use the workflow clock. It neither creates
operator phases nor configures a collector or deployment exporter. Retain the
workflow/run attributes when querying evidence, and validate operator-specific
phase coverage against the actual workflow.
