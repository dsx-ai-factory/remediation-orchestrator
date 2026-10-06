# MQTT Module

Provides MQTT event sources for `patterns.select()` via `mqtt.on_topic(topic)`.
The module holds one MQTT broker connection and keeps topic subscriptions in
memory while persisting signal metadata in signalstore so subscriptions can be
rebuilt after a Remediation Orchestrator restart.

## Requirements

The `signalstore` module must be configured. MQTT uses signalstore rows as the
durable mapping between MQTT topics and Temporal signal channels.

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

## Known Gaps

MQTT is push-based and depends on a long-lived broker connection. Static module
loading gives the process one module instance, which is the path this module is
intended to use first.

Before enabling MQTT beyond the default tenant, rebuild and stale-row cleanup
should carry tenant context so signalstore rows are restored and removed for all
tenants, not only the default tenant.
