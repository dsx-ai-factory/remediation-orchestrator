# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Render the relay chart's workload, optional integrations and identity guards offline."""

import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests"))
from nrotest.helpers import check, command, has, run, run_suite, temp_dir, test_env

CHART = Path(__file__).resolve().parents[1]


def helm(values=None, *, namespace="relay", error=None, defaults=False):
    env = test_env()
    args = ["helm", "template", "relay", CHART, "--namespace", namespace]
    if not defaults:
        args += ["-f", CHART / "ci/lint-values.yaml"]
    if values:
        path = Path(temp_dir()) / "values.json"
        path.write_text(json.dumps(values))
        args += ["-f", path]
    result = command(args, env=env)
    if error:
        check.ne(result.returncode, 0, result.stdout)
        has(result.stderr, error)
        return []
    check.eq(result.returncode, 0, result.stderr)
    encoded = run(["yq", "-o", "json", "-I0", "."], env, stdin=result.stdout).stdout
    return [doc for line in encoded.split("\n") if line and (doc := json.loads(line)) is not None]


def one(docs, kind):
    matches = [doc for doc in docs if doc["kind"] == kind]
    check.eq(len(matches), 1, (kind, docs))
    return matches[0]


def container(docs):
    return one(docs, "Deployment")["spec"]["template"]["spec"]["containers"][0]


def certificate_values(mode, namespace):
    return {
        "certificates": {
            "vault": {"server": "https://vault.example.com", "path": "pki/sign/relay", "namespace": "example-vault"},
            mode: {
                "enabled": True,
                "namespace": namespace,
                "dnsName": "relay.example.com",
                "commonName": "relay-client",
                "auth": {"mountPath": "/v1/auth/jwt/cluster", "role": "custom-role", "serviceAccountName": "custom-sa"},
            },
        }
    }


def test_disabled_default_and_lint():
    check.eq(helm(defaults=True), [])
    for args in ([], ["-f", CHART / "ci/lint-values.yaml"]):
        run(["helm", "lint", "--strict", CHART, *args], test_env())


def test_agent_image_and_existing_flag_environment_contract():
    docs = helm()
    pod = one(docs, "Deployment")["spec"]["template"]["spec"]
    app = container(docs)
    check.eq(app["image"], "agent:latest")
    check.false("command" in app, "the chart must use the Agent image's /bin/agent entrypoint")
    check.eq(
        app["env"], [{"name": "SSA_CLIENT_ID", "valueFrom": {"secretKeyRef": {"name": "nico-ssa", "key": "client_id"}}}]
    )
    check.true("--ssa-client-id=$(SSA_CLIENT_ID)" in app["args"])
    check.true("--nico-grpc-root-ca-path=/var/run/secrets/nico-grpc/ca.crt" in app["args"])
    check.false(any(arg.startswith("--maestro-") for arg in app["args"]))
    check.eq(pod["automountServiceAccountToken"], False)
    check.eq(pod["securityContext"]["runAsUser"], 65532)
    check.eq(app["securityContext"]["readOnlyRootFilesystem"], True)
    check.eq(sorted(doc["kind"] for doc in docs), ["Deployment", "Service", "ServiceMonitor"])
    service = one(docs, "Service")
    check.eq(service["spec"]["selector"], one(docs, "Deployment")["spec"]["selector"]["matchLabels"])
    check.eq([p["port"] for p in service["spec"]["ports"]], [8443, 9443, 9090])


def test_explicit_image_tag_or_digest():
    check.eq(container(helm({"image": {"tag": 123}}))["image"], "agent:123")
    digest = "sha256:" + "a" * 64
    check.eq(container(helm({"image": {"tag": "", "digest": digest}}))["image"], "agent@" + digest)
    for image in ({"tag": ""}, {"digest": digest}):
        helm({"image": image}, error="set exactly one of image.tag or image.digest")
    helm({"image": {"tag": "", "digest": "not-a-digest"}}, error="image.digest must be sha256")
    helm({"image": {"repository": ""}}, error="image.repository is required")


def test_missing_workload_inputs_fail_rendering():
    for path in (
        "nicoRESTBaseURL",
        "ssa.tokenURL",
        "ssa.secretName",
        "tls.serverSecretName",
        "nicoGRPC.address",
        "nicoGRPC.tlsServerName",
        "nicoGRPC.clientTLSSecretName",
    ):
        value = ""
        for key in reversed(path.split(".")):
            value = {key: value}
        helm(value, error=path + " is required")


def test_client_certificate_namespace_and_custom_identity():
    values = certificate_values("client", "custom-server")
    docs = helm(values, namespace="custom-server", defaults=True)
    issuer = one(docs, "Issuer")
    check.eq(issuer["spec"]["vault"]["namespace"], "example-vault")
    auth = issuer["spec"]["vault"]["auth"]["kubernetes"]
    check.eq(auth["role"], "custom-role")
    check.eq(auth["serviceAccountRef"]["name"], "custom-sa")
    check.eq(one(docs, "ServiceAccount")["metadata"]["name"], "custom-sa")
    check.eq(one(docs, "Role")["rules"][0]["resourceNames"], ["custom-sa"])
    check.eq(one(docs, "CertificateRequestPolicy")["spec"]["selector"]["namespace"]["matchNames"], ["custom-server"])
    check.eq(one(docs, "Certificate")["spec"]["usages"][-1], "client auth")
    helm(values, namespace="wrong", defaults=True, error="must be installed in namespace")
    values["certificates"]["server"] = {"enabled": True}
    helm(values, defaults=True, error="enable either certificates.server or certificates.client")


def test_server_certificate_guard_and_explicit_vault_inputs():
    values = certificate_values("server", "custom-agent")
    docs = helm(values, namespace="custom-agent", defaults=True)
    check.eq(one(docs, "Certificate")["spec"]["dnsNames"], ["relay.example.com"])
    helm(values, defaults=True, error="must be installed in namespace")
    for key in ("server", "path", "namespace"):
        saved = values["certificates"]["vault"][key]
        values["certificates"]["vault"][key] = ""
        helm(values, namespace="custom-agent", defaults=True, error="certificates.vault." + key + " is required")
        values["certificates"]["vault"][key] = saved


def test_call_home_flags_and_certificate_identities():
    call_home = {
        "enabled": True,
        "address": "server.example.com:9444",
        "authority": "server.example.com",
        "siteID": "site-a",
    }
    docs = helm({"callHome": call_home})
    app = container(docs)
    for flag in (
        "--maestro-address=server.example.com:9444",
        "--maestro-authority=server.example.com",
        "--site-id=site-a",
        "--agent-instance-id=$(POD_NAME)",
        "--maestro-client-cert-path=/var/run/secrets/maestro-call-home/tls.crt",
        "--maestro-client-key-path=/var/run/secrets/maestro-call-home/tls.key",
        "--maestro-root-ca-path=/var/run/secrets/maestro-call-home/ca.crt",
    ):
        check.true(flag in app["args"], flag)
    check.eq(app["env"][0]["name"], "POD_NAME")
    helm({"callHome": {"enabled": True}}, error="callHome.address is required")
    for mode, peer, identity in (
        ("server", "agentClient", "agent/11111111-1111-4111-8111-111111111111/site-a"),
        ("client", "maestroServer", "replica/server-0"),
    ):
        values = certificate_values(mode, "identities")
        cert = {
            "enabled": True,
            "dnsName": "peer.example.com",
            "uriSAN": "spiffe://example.com/maestro/" + identity,
            "vaultPath": "pki/sign/call-home",
            "auth": {"mountPath": "/v1/auth/jwt/cluster"},
        }
        values["certificates"]["callHome"] = {peer: cert}
        docs = helm(values, namespace="identities", defaults=True)
        check.eq(
            [d["spec"]["uris"] for d in docs if d["kind"] == "Certificate" and "uris" in d["spec"]], [[cert["uriSAN"]]]
        )
        cert["uriSAN"] = "spiffe://example.com/other/identity"
        helm(values, namespace="identities", defaults=True, error="SPIFFE URI")


def test_existing_secret_and_configmap_trust_modes():
    docs = helm({"tls": {"clientCASecretName": "existing-trust"}, "metrics": {"serviceMonitor": {"enabled": False}}})
    pod = one(docs, "Deployment")["spec"]["template"]["spec"]
    check.eq(
        next(v for v in pod["volumes"] if v["name"] == "relay-client-ca")["secret"]["secretName"], "existing-trust"
    )
    check.false(any(d["kind"] == "ServiceMonitor" for d in docs))
    values = {"nicoGRPC": {"rootCAConfigMap": {"name": "nico-ca", "create": True, "caCertificate": "test-ca"}}}
    docs = helm(values)
    check.eq(one(docs, "ConfigMap")["metadata"]["name"], "nico-ca")
    check.true("--nico-grpc-root-ca-path=/var/run/secrets/nico-grpc-ca/ca.crt" in container(docs)["args"])
    helm({"nicoGRPC": {"rootCAConfigMap": {"create": True}}}, error="nicoGRPC.rootCAConfigMap.name is required")


def test_optional_vault_resources():
    values = {
        "nicoGRPC": {"vaultPKI": {"enabled": True, "vaultAuthMount": "jwt/cluster", "vaultNamespace": "example-vault"}},
        "ssa": {
            "vaultStaticSecret": {"enabled": True, "name": "relay-ssa", "vaultAuthRef": "ssa-auth", "mount": "ssa"}
        },
    }
    docs = helm(values)
    check.eq(one(docs, "VaultAuth")["spec"]["mount"], "jwt/cluster")
    check.eq(one(docs, "VaultAuth")["spec"]["namespace"], "example-vault")
    values["nicoGRPC"]["vaultPKI"]["vaultNamespace"] = ""
    helm(values, error="nicoGRPC.vaultPKI.vaultNamespace is required")
    check.eq(one(docs, "VaultPKISecret")["spec"]["destination"]["name"], "nico-client-tls")
    check.eq(one(docs, "VaultStaticSecret")["spec"]["destination"]["name"], "nico-ssa")


def test_gateway_and_passthrough_routes():
    values = {
        "gateway": {"enabled": True, "hostname": "relay.example.com", "loadBalancerIP": "192.0.2.10"},
        "route": {
            "enabled": True,
            "gatewayName": "relay-gateway",
            "gatewayNamespace": "relay",
            "gatewayListenerName": "rest",
            "hostname": "relay.example.com",
            "grpc": {
                "enabled": True,
                "gatewayName": "relay-gateway",
                "gatewayNamespace": "relay",
                "gatewayListenerName": "grpc",
                "hostname": "relay.example.com",
            },
        },
    }
    docs = helm(values)
    gateway = one(docs, "Gateway")
    check.eq([item["tls"]["mode"] for item in gateway["spec"]["listeners"]], ["Passthrough", "Passthrough"])
    check.eq(one(docs, "DNSEndpoint")["spec"]["endpoints"][0]["targets"], ["192.0.2.10"])
    one(docs, "EnvoyProxy")
    routes = [d for d in docs if d["kind"] == "TLSRoute"]
    check.eq(sorted(d["spec"]["rules"][0]["backendRefs"][0]["port"] for d in routes), [8443, 9443])
    helm({"gateway": {"enabled": True}}, error="gateway.")


if __name__ == "__main__":
    run_suite(globals())
