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
