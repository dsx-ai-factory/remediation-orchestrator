# MQTT Module

Provides MQTT event sources for `patterns.select()` via `mqtt.on_topic(topic)`.
Each module instance owns a `Runtime` that holds one MQTT broker connection and
keeps topic subscriptions in memory. Signal metadata is persisted in signalstore
so subscriptions can be rebuilt after a Remediation Orchestrator restart.
Creating a module does not connect to the broker; the first MQTT activity that
needs a connection opens it.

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
`mqtt` and `signalstore` in the request. The onboarding wizard does not yet have
an MQTT settings form.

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
Explicit IDs are preserved; choose a distinct explicit ID for each tenant using
the same broker.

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

Registry-owned logs carry an opaque `registry` attribute, including initial
connection, subscription rebuild, stale-row cleanup and reconnect resubscription
records. This identity stays the same across repeated activity calls and broker
reconnects. A newly initialized registry gets a different identity, including
after application replacement or a failed connection attempt. It is a log
correlation value, not an MQTT client ID, tenant identity or metric label.

Rebuild runs during registry initialization before the initial broker connection.
A failed connection attempt can therefore have a rebuild record without a
successful connection record. Broker reconnects reuse the live registry and
resubscribe its in-memory topics. Correlate records by `registry`; shared broker
settings or nearby timestamps cannot identify the owning registry.

## Known Gaps

MQTT is push-based and depends on a long-lived broker connection. Static module
loading gives the process one module instance, which is the path this module is
intended to use first.

Before enabling MQTT beyond the default tenant, rebuild and stale-row cleanup
should carry tenant context so signalstore rows are restored and removed for all
tenants, not only the default tenant.

`RuntimeManager` provides a cache for sharing one runtime per tenant within a
process. Each tenant needs separate connection and subscription state, even
when its MQTT settings match another tenant's. Tenants can also configure their
own broker and credentials.

The manager keeps a copy of the first configuration and rejects later loads
with different settings, leaving the existing runtime alone. Cache lookups do
not open a broker connection or read signalstore. Module loading is not wired
to this manager yet; each module instance still creates its own runtime.
