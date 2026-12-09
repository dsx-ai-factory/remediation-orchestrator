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
`New` returns no Environment and Services continues refusing shutdown; the failed
cleanup is returned to the caller. Existing configurations without Services retain
the original isolated-environment lifecycle.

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
