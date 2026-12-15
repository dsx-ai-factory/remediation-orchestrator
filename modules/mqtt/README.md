# MQTT Module

Use `mqtt.on_topic(topic)` to wait for MQTT messages in `patterns.select()`, or
`mqtt.on_machine_state` to start workflows for validated machine-state failure
incidents. One background collector per tenant owns the broker connection.
Admitted messages go to a per-tenant `mqtt/forward` workflow, which signals
captured waiting runs. Creating a module or an `on_topic` event source does not
connect. Activating a different tenant config version ends an unpinned
collector on its next discovery pass; the next activity loads that version.
A pinned collector keeps its selected config version.

The connection and waiters stay separate for each tenant:

```mermaid
flowchart LR
  accTitle: One collector and broker connection per tenant
  B["MQTT broker"]
  subgraph T1["Tenant A"]
    C1["Collector activity A"] -->|reads| S1[("Tenant A waiters")]
  end
  subgraph T2["Tenant B"]
    C2["Collector activity B"] -->|reads| S2[("Tenant B waiters")]
  end
  B <-->|"tenant A client ID"| C1
  B <-->|"tenant B client ID"| C2
```

The broker is illustrative; tenants can configure different brokers. Both
waiter sets are tenant-scoped rows in signalstore, not separate stores.

## Using `on_topic`

Inside a registered workflow, wait for a message with:

```python
payload = patterns.select("mqtt single", {
    mqtt.on_topic("sensors/temp"): lambda p: p.value,
})
```

`p.value` is the received payload string. The topic can be an MQTT filter,
including `+` and `#` wildcards. Consuming this source registers a waiter;
the collector subscribes on a later discovery pass, nominally every ten
seconds. Messages before that subscription may be missed. This wait does not
fail immediately when the broker is unavailable or rejects a filter. Invalid
filters are logged and skipped without stopping healthy subscriptions; use a
workflow timeout when a bounded wait is required. Filters must be valid UTF-8,
1 to 65,535 encoded bytes, with `+` occupying a whole level and `#` the final
whole level. Invalid stored waiters remain pending and do not receive through
another valid subscription.

## Machine-state callbacks

Use `mqtt.on_machine_state(name, workflow, topic = ...)` to launch a workflow
for a NICo machine-state failure. Set `failure_cause` to the exact serialized
variant name, using lowercase ASCII letters and digits and starting with a
letter. Omit it or pass an empty string to accept all causes.

The filter matches the string value or the only key in an object, as described
in the [DSX Exchange NICo schema](https://docs.nvidia.com/dsx-exchange/schema/nico/schemas#failurecause).
For example, `failure_cause = "spdmattestationfailed"` matches
`{"spdmattestationfailed":{"err":"verification failed"}}`.

## Requirements

The `signalstore` module must be configured. MQTT uses signalstore rows as the
durable mapping between MQTT topics and Temporal signal channels.

The tenant-creation API accepts MQTT settings in JSON or TOML. Include both
`mqtt` and `signalstore` in the request. The onboarding wizard includes an MQTT
settings form; configure signalstore as well.

For example, with `MAESTRO_ENABLE_ONBOARDING_UI=true`, create a tenant using
TOML module settings. Set `MAESTRO_URL` to the server URL and `TOKEN` to an access
token with `site:admin` permission:

```bash
curl -X POST "$MAESTRO_URL/api/v1/tenant" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  --data-binary @- <<'JSON'
{
  "id": "tenant-mqtt",
  "display_name": "MQTT Tenant",
  "cluster_name": "mqtt-cluster",
  "module_configs_toml": "[signalstore]\n[mqtt]\nbroker_url = \"tcp://localhost:1883\"\nauth_method = \"none\"\n"
}
JSON
```

Module tables are top-level (`[signalstore]` and `[mqtt]`) in this request.
When MQTT connects, an omitted or empty `mqtt_client_id` becomes
`maestro-mqtt-<tenant UUID>`. This ID stays the same after restart because the
tenant's UUID stays the same. It is computed when connecting and is not written
into the saved configuration. The default tenant retains `maestro-mqtt`.
An explicit `mqtt_client_id` is used exactly as configured. Choose distinct
explicit IDs for tenants sharing a broker.

## Local Development

Start the optional Mosquitto broker profile with the usual local dependencies:

```bash
docker compose -f ./docker-compose.yml --profile mqtt up
```

Use this local config shape:

```toml
[modules.signalstore]

[modules.mqtt]
broker_url = "tcp://localhost:1883"
mqtt_client_id = "maestro-local"
auth_method = "none"
```

## Event Bus Auth

For internal Event Bus endpoints that require OAuth2, keep auth explicit:

```toml
[modules.mqtt]
broker_url = "tcp://event-bus.example.svc.cluster.local:1883"
mqtt_client_id = "maestro-event-bus"
auth_method = "oauth2"
ssa_token_url = "https://ssa.example/token"
client_id = "{env:MQTT_SSA_CLIENT_ID}"
client_secret_path = "/etc/maestro/event-bus/client-secret"
scope = "mqtt"
```

If the broker is exposed with `ssl://` or `tls://`, also configure
`root_ca_path`.

## Registry log correlation

Collector activity logs carry an opaque `registry` attribute for subscription
rebuild, stale-row cleanup and broker subscription events. Each activity attempt
creates a new registry, including after a failed connection; the value is not a
broker client ID, tenant identity or metric label. Rebuild precedes the initial
broker connection, so a failed connection can have a rebuild record without a
successful connection record. Use `registry` to correlate events in one attempt;
shared broker settings or timestamps cannot identify its owner.

## Delivery and sessions

Each tenant's schedule runs `mqtt/launch-collector`. The launcher starts a
fixed-ID, tenant-scoped `mqtt/collect` child and waits through its
Continue-As-New runs. The schedule skips overlapping runs; if the schedule is
deleted and recreated while a collector remains active, a new launcher yields
to that child rather than starting or cancelling another one. Pausing or
deleting the schedule prevents future launches but does not stop its running
launcher or collector. Cancelling the launcher terminates its attached child
workflow; its activity and broker connection learn of cancellation at a later
heartbeat, not synchronously.

Consuming `on_topic` registers a waiter in signalstore; constructing the event
source does not. Two workflows waiting on the same filter share one broker
subscription. The collector discovers filters and reads current waiters again
for each message:

```mermaid
sequenceDiagram
  accTitle: MQTT delivery to waiting workflows through the forwarder
  participant A1 as Workflow A1
  participant A2 as Workflow A2
  participant S as Signalstore
  participant C as Collector activity
  participant F as Forwarder workflow
  participant B as MQTT broker

  A1->>S: register sensors/temp waiter
  A2->>S: register sensors/temp waiter
  Note over S: holds waiters, not messages

  loop discovery, nominally every 10 s
    C->>S: read waiters
    S-->>C: wanted filters
    C->>B: SUBSCRIBE ungranted filters
  end

  B->>C: sensors/temp message
  C->>S: read waiters for this message
  S-->>C: A1 and A2
  C->>F: Update: payload, A1, A2
  F-->>C: Update completed, envelope queued
  par broker acknowledgment
    C->>B: ACK
  and forwarding
    F->>A1: signal with payload
    F->>A2: signal with payload
  end
```

This shows one successful `on_topic` delivery. A completed Update durably admits
the captured payload and recipients into `mqtt/forward`. The broker ACK follows
admission and any matching `on_machine_state` work; forwarding may happen before
or after that ACK. Neither the ACK nor admission proves a recipient processed
the payload.

### Receiving messages

A new filter joins on the next discovery pass, nominally every ten seconds;
messages published before that subscription exists may be missed. On an already
subscribed filter, a waiter added since discovery can receive the next message.
Every received message reads signalstore, including messages for machine-state
subscribers. Without an `on_topic` waiter, the collector skips forwarding. If
there is no matching machine-state subscription either, it ACKs and drops the
message. A failed waiter lookup withholds ACK and reconnects.

`mqtt/forward` fixes recipients when the collector captures a message. Later
waiter changes do not alter an accepted delivery. It signals the captured runs
in order; Temporal retries transient transport failures before a signal
resolves. Missing or rejected recipients are logged and skipped. A waiter whose
workflow ended without signalstore cleanup is captured and skipped on every
matching message. A collector start attempts to remove the stale row; if
cleanup fails, a later discovery pass retries without stopping healthy
subscriptions. Accepted work survives removal of MQTT from the tenant
config but requires a worker to continue. As its history grows, the
forwarder carries unfinished work into new runs.

Admission needs a running forwarder worker and room in its JSON-encoded pending
checkpoint. The 512 KiB limit includes queued messages, topics, payloads,
recipient identities and serialization overhead. Before calling Temporal, the
collector checks whether one captured `on_topic` message fits an empty
checkpoint. Stale waiter rows count toward that size until cleanup succeeds.
If the message cannot fit, the collector warns with byte counts, skips that
`on_topic` delivery and ACKs after matching machine-state starts complete. This
loses the skipped waiter delivery but lets later broker messages through. If
it fits alone but the backlog is full, admission fails, so the collector
leaves the broker message unacknowledged and reconnects for redelivery. Other
failed or uncertain admissions do the same. When required waiter admission
fails, the collector withholds ACK and blocks later messages on that tenant
connection, including machine-state-only messages. It also skips matching
machine-state starts for the failed message. An interrupted machine-state start
also withholds ACK.

`on_machine_state` starts do not use the forwarder. They have bounded retries
and incident-key deduplication. An ordinary exhausted start failure is logged
and ACKed; interruption withholds ACK even if `on_topic` work was admitted.

### Broker sessions and diagnostics

The collector uses MQTT 3.1.1 with a persistent session and requests QoS 1.
If that session survives a disconnect, leaving a QoS 1 delivery unacknowledged
lets the broker resend it on reconnect to the same session. Actual delivery QoS
is the lower of publication QoS and broker-granted subscription QoS; a QoS 0
delivery has no ACK to withhold or this recovery, even when QoS 1 was requested.
The collector subscribes wanted valid filters on every connection, even when
resuming a session; broker-denied filters are retried without stopping healthy
ones. A filter whose SUBACK was lost remains a cleanup hint in the activity
checkpoint, so the next connection can remove it if no waiter remains. The
collector records subscription hints every five seconds with a thirty-second activity heartbeat
timeout; the Temporal SDK may batch sends. Heartbeats are best-effort and cannot
guarantee cleanup after an abrupt crash. Retained messages may replay on each
reconnect. Publisher retries, uncertain admission or interruption after
admission but before ACK can duplicate an accepted message; the forwarder does
not deduplicate it. Activating a different tenant
config version restarts an unpinned collector, even when MQTT settings are
unchanged. QoS 0 messages published during that gap may be lost. The collector
carries topic-filter cleanup hints across activity attempts and config changes.
When the broker reports a resumed session, it unsubscribes hints no longer
wanted and subscribes current filters; a fresh session ignores old hints.
Session Present does not establish which broker supplied the hints. A tenant
must exclusively own its client ID and permit the configured broker to see
old topic filters in an UNSUBSCRIBE, even after a broker change. A switch from
broker A to B and back can lose A's cleanup hints if B starts a fresh session;
a new launcher also starts without hints. Obsolete broker subscriptions may
remain and their messages may be ACKed without a waiter. The collector does
not clean a broker it is no longer connected to; this risk is accepted.
Messages queued in an old session do not transfer to a different one. The
ordered callback waits for bounded admission and machine-state starts, so a
burst can delay PINGRESP and SUBACK past the client's ten-second ping or
subscribe timeout, ending the collector attempt and
redelivering unacknowledged QoS 1 messages; impact is unmeasured.

The collector logs admitted recipient counts; the forwarder logs each
recipient's identity and outcome. MQTT delivery logs use payload byte counts
rather than payload bodies. Accepted payloads and recipient identities persist
in Temporal history and checkpoints. Collector checkpoints carry topic filters
only. The collector uses the configured URL to connect; the connection log
and error prefix use a diagnostic URL without userinfo, query or fragment.
If a connect attempt remains pending for thirty seconds, it logs one warning
and keeps waiting on that attempt; it does not retry or interrupt the connect.
A stalled proxy handshake may require a worker restart, and config changes
are not observed until connect returns. This does not scrub older recorded
histories. Topics, identifiers and other errors may still contain sensitive
data; restrict log and namespace access and retention accordingly. For diagnosis, check the
`schedule_mqtt_ensure_connected` schedule, the `mqtt/collect` workflow and the
`skipping invalid stored MQTT filter` or `MQTT subscription rejected by broker`
warnings. The `maestro_mqtt_consumer_health_checks_total` counter records
collector activity completions: `outcome=config_changed` when a config change ends an activity
successfully and `outcome=error` when it fails. It no longer emits the periodic
`outcome=connected` and `outcome=disconnected` samples, and no label replaces
them.

### Workflow upgrade compatibility

Earlier `on_topic` runs that recorded `mqtt/register` may fail replay after the
registration cutover. When MQTT is in the active or pinned tenant config
selected for an activity, existing `mqtt/deregister-workflow` cleanup commands
complete as no-ops even if cleanup runs more than once. Without MQTT in that
config, the dynamic dispatcher cannot find the activity and fails before
invoking it. New workflows do not schedule cleanup. The former
`ensure_connected` workflow remains registered so scheduled runs can finish or
fail rather than stall. Its activity fails non-retryably without opening a broker
connection. Check running workflows and histories before upgrading.
