// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"github.com/moby/moby/client"
	"github.com/neilotoole/slogt"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// Populated by Bazel x_defs in integration/BUILD.bazel.
var (
	relayAgentImageTarball   string
	relaySiteSimImageTarball string
)

const relayDockerWorkflow = `
def verify_relay_topology():
    """Verify NICo REST, NICo gRPC, and SSH end to end through the relay Agent."""
    machine = nico.get_machine("site-one", "machine-42").machine
    if machine.id != "machine-42" or machine.status != "Ready":
        fail("unexpected REST machine: " + str(machine.id) + " / " + str(machine.status))

    echo = nico.grpc.echo(
        data_hall = "site-one",
        request = nico.grpc.EchoRequest(message = "hello-over-relay"),
    )
    if echo.message != "hello-over-relay":
        fail("unexpected gRPC echo: " + str(echo.message))

    ssh_res = nico.ssh_bash(
        data_hall = "site-one",
        host = "nico",
        script = "echo relay-ssh-ok",
    )
    if ssh_res.exit_code != 0 or ssh_res.stdout.strip() != "relay-ssh-ok":
        fail("unexpected SSH result: exit=" + str(ssh_res.exit_code) + " stdout=" + str(ssh_res.stdout))

register_workflow(verify_relay_topology)
`

// TestRelayAgentCallHomeTopology exercises a control-plane-to-remote-site
// call-home topology:
//   - Host (control plane): testenv harness (PostgreSQL + Temporal + static
//     modules) and an mTLS call-home gRPC server verifying the Agent's SPIFFE
//     URI SAN.
//   - Isolated site network (site-net): relaysitesim (NICo REST, mTLS Forge
//     gRPC, and Vault-cert SSH) under alias "nico", plus the //cmd/agent
//     container attached to both site-net and the default bridge for outbound
//     call-home.
func TestRelayAgentCallHomeTopology(t *testing.T) {
	// Disable Ryuk so offline/sandboxed runners do not pull testcontainers/ryuk from Docker Hub.
	t.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")

	dockerClient, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatalf("create Docker client: %v", err)
	}
	t.Cleanup(func() { _ = dockerClient.Close() })
	if _, pingErr := dockerClient.Ping(t.Context(), client.PingOptions{}); pingErr != nil {
		t.Fatalf("ping Docker daemon: %v", pingErr)
	}

	bridgeGateway := inspectDockerBridgeGateway(t, dockerClient)
	agentImage := loadOCIImage(t, dockerClient, relayAgentImageTarball, "agent:latest")
	siteSimImage := loadOCIImage(t, dockerClient, relaySiteSimImageTarball, "relaysitesim:latest")

	const (
		trustDomain = "topology.internal"
		siteID      = "site-one"
		orgName     = "test-org"
		oauthToken  = "topology-oauth-token"
		sshUser     = "maestro"
	)
	tenantUUID := tenant.DefaultTenantUUID
	agentURI, err := callhome.AgentIdentityURI(trustDomain, tenantUUID, siteID)
	if err != nil {
		t.Fatalf("AgentIdentityURI() error = %v", err)
	}

	caPEM, issueCert := newEphemeralCA(t)
	callHomeServerCert, callHomeServerKey := issueCert("maestro-callhome.internal", []string{"maestro-callhome.internal"}, nil, x509.ExtKeyUsageServerAuth)
	callHomeClientCert, callHomeClientKey := issueCert("topology-agent", nil, []*url.URL{agentURI}, x509.ExtKeyUsageClientAuth)
	nicoServerCert, nicoServerKey := issueCert("nico", []string{"nico"}, nil, x509.ExtKeyUsageServerAuth)
	nicoClientCert, nicoClientKey := issueCert("remediation-orchestrator-relay-agent", nil, nil, x509.ExtKeyUsageClientAuth)
	inboundServerCert, inboundServerKey := issueCert("agent.topology.internal", []string{"agent.topology.internal"}, nil, x509.ExtKeyUsageServerAuth)

	authPort, sshUserCAPub := startFakeAuthServices(t, oauthToken, sshUser)
	vaultTokenPath := filepath.Join(t.TempDir(), "vault-sa-token")
	if writeErr := os.WriteFile(vaultTokenPath, []byte("topology-sa-jwt"), 0o600); writeErr != nil {
		t.Fatalf("write vault token: %v", writeErr)
	}

	// Bind the call-home dispatcher before NewTestEnvironment so static module
	// loading wires modules/nico, then populate its target once env.Pool exists.
	dispatcher := &lateBoundCallHomeDispatcher{}
	nico.SetCallHomeDispatcher(dispatcher)
	t.Cleanup(func() { nico.SetCallHomeDispatcher(nil) })

	nicoTOML := fmt.Sprintf(`
org = %q

[ssh]
username = %q
connect_timeout = "15s"
command_retry_wait = "200ms"

[ssh.vault_config]
addr = "http://127.0.0.1:%d"
auth_mount_path = "jwt/topology"
auth_role = "topology-ssh-issuer"
service_account_token_path = %q
mount = "ssh/topology"
ssh_role = "maestro"

[[data_halls]]
cluster = %q
agent_call_home = true
`, orgName, sshUser, authPort, vaultTokenPath, siteID)

	env := NewTestEnvironment(t,
		WithTimeout(3*time.Minute),
		WithModuleConfig("nico", nicoTOML),
		WithScript("relay_topology.star", relayDockerWorkflow),
	)

	callHomeRuntime, callHomePort := startCallHomeServer(t, env, trustDomain, bridgeGateway, caPEM, callHomeServerCert, callHomeServerKey)
	dispatcher.target.Store(callHomeRuntime)

	siteNetName, siteSubnet := createInternalDockerNetwork(t, dockerClient)

	// Start the remote-site backend simulator ONLY on the isolated internal network.
	startContainer(t, "relaysitesim", testcontainers.ContainerRequest{
		Image:          siteSimImage,
		Networks:       []string{siteNetName},
		NetworkAliases: map[string][]string{siteNetName: {"nico"}},
		Cmd: []string{
			"--expected-token=" + oauthToken,
			"--expected-org=" + orgName,
			"--ssh-username=" + sshUser,
		},
		Files: []testcontainers.ContainerFile{
			containerFile("/certs/nico-server.crt", nicoServerCert),
			containerFile("/certs/nico-server.key", nicoServerKey),
			containerFile("/certs/nico-ca.crt", caPEM),
			containerFile("/certs/ssh-user-ca.pub", sshUserCAPub),
		},
		WaitingFor: wait.ForLog("relaysitesim ready").WithStartupTimeout(30 * time.Second),
	})

	// Confirm the host cannot resolve the remote-site alias directly, so any
	// request addressing "nico" must have been resolved and dialed by the Agent.
	if addrs, lookupErr := net.LookupHost("nico"); lookupErr == nil && len(addrs) > 0 {
		t.Fatalf("host unexpectedly resolved remote-site alias 'nico' to %v", addrs)
	}

	// Start the real //cmd/agent container bridging site-net and outbound bridge,
	// waiting until call-home registration writes the PostgreSQL lease.
	startContainer(t, "relay-agent", testcontainers.ContainerRequest{
		Image:    agentImage,
		Networks: []string{siteNetName, "bridge"},
		Cmd: []string{
			"--tls-cert-path=/certs/inbound-server.crt",
			"--tls-key-path=/certs/inbound-server.key",
			"--client-ca-path=/certs/ca.crt",
			"--nico-rest-base-url=http://nico:8080",
			fmt.Sprintf("--ssa-token-url=http://%s:%d/token", bridgeGateway, authPort),
			"--ssa-client-id=topology-agent-client",
			"--ssa-client-secret-path=/certs/ssa-secret",
			"--nico-grpc-address=nico:1079",
			"--nico-grpc-authority=nico",
			"--nico-grpc-client-cert-path=/certs/nico-client.crt",
			"--nico-grpc-client-key-path=/certs/nico-client.key",
			"--nico-grpc-root-ca-path=/certs/ca.crt",
			"--ssh-tunnel-allowed-cidrs=" + siteSubnet,
			"--ssh-tunnel-allowed-ports=22",
			fmt.Sprintf("--maestro-address=%s:%d", bridgeGateway, callHomePort),
			"--maestro-authority=maestro-callhome.internal",
			"--site-id=" + siteID,
			"--agent-instance-id=topology-agent-1",
			"--maestro-client-cert-path=/certs/callhome-client.crt",
			"--maestro-client-key-path=/certs/callhome-client.key",
			"--maestro-root-ca-path=/certs/ca.crt",
			"--maestro-reconnect-initial-backoff=200ms",
			"--maestro-reconnect-max-backoff=1s",
		},
		Files: []testcontainers.ContainerFile{
			containerFile("/certs/ca.crt", caPEM),
			containerFile("/certs/inbound-server.crt", inboundServerCert),
			containerFile("/certs/inbound-server.key", inboundServerKey),
			containerFile("/certs/nico-client.crt", nicoClientCert),
			containerFile("/certs/nico-client.key", nicoClientKey),
			containerFile("/certs/callhome-client.crt", callHomeClientCert),
			containerFile("/certs/callhome-client.key", callHomeClientKey),
			containerFile("/certs/ssa-secret", []byte("topology-ssa-secret")),
		},
		WaitingFor: wait.ForLog("Agent call-home session registered").WithStartupTimeout(30 * time.Second),
	})

	run := env.RunWorkflow("relay_topology.star", "verify_relay_topology", nil)
	if run == nil {
		t.Fatal("verify_relay_topology workflow was rejected")
	}
	if getErr := run.Get(t.Context(), nil); getErr != nil {
		t.Fatalf("verify_relay_topology workflow failed: %v", getErr)
	}

	// Disallowed port must be refused by the Agent's tunnel policy.
	denyCtx, cancelDeny := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelDeny()
	_, denyErr := callHomeRuntime.OpenTunnel(denyCtx, callhome.SessionKey{
		TenantUUID: tenantUUID,
		SiteID:     siteID,
	}, "nico:9999")
	var relayErr *callhome.RelayError
	if !errors.As(denyErr, &relayErr) || relayErr.Code != callhomev1.ErrorCode_ERROR_CODE_PERMISSION_DENIED {
		t.Fatalf("OpenTunnel(nico:9999) error = %v, want PERMISSION_DENIED RelayError", denyErr)
	}
}

func containerFile(path string, content []byte) testcontainers.ContainerFile {
	return testcontainers.ContainerFile{
		Reader:            bytes.NewReader(content),
		ContainerFilePath: path,
		FileMode:          0o644,
	}
}

func loadOCIImage(t *testing.T, dockerClient *client.Client, rlocation, tag string) string {
	t.Helper()
	tarPath, err := runfiles.Rlocation(rlocation)
	if err != nil {
		t.Fatalf("resolve OCI tarball %q: %v", rlocation, err)
	}
	tarFile, err := os.Open(tarPath)
	if err != nil {
		t.Fatalf("open OCI tarball %q: %v", tarPath, err)
	}
	defer tarFile.Close()
	resp, err := dockerClient.ImageLoad(t.Context(), tarFile)
	if err != nil {
		t.Fatalf("docker ImageLoad(%s): %v", tag, err)
	}
	defer resp.Close()
	if body, readErr := io.ReadAll(resp); readErr != nil {
		t.Fatalf("read ImageLoad(%s) response: %v", tag, readErr)
	} else if strings.Contains(string(body), `"error"`) {
		t.Fatalf("docker ImageLoad(%s) failed: %s", tag, string(body))
	}
	return tag
}

func startContainer(t *testing.T, label string, req testcontainers.ContainerRequest) {
	t.Helper()
	ctr, err := testcontainers.GenericContainer(t.Context(), testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if ctr != nil {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if t.Failed() {
				if logReader, logErr := ctr.Logs(ctx); logErr == nil {
					defer logReader.Close()
					if raw, readErr := io.ReadAll(io.LimitReader(logReader, 64*1024)); readErr == nil && len(raw) > 0 {
						t.Logf("%s container logs:\n%s", label, string(raw))
					}
				}
			}
			if termErr := ctr.Terminate(ctx); termErr != nil {
				t.Logf("terminate %s container: %v", label, termErr)
			}
		})
	}
	if err != nil {
		t.Fatalf("start %s container: %v", label, err)
	}
}

func inspectDockerBridgeGateway(t *testing.T, dockerClient *client.Client) string {
	t.Helper()
	inspect, err := dockerClient.NetworkInspect(t.Context(), "bridge", client.NetworkInspectOptions{})
	if err != nil {
		t.Fatalf("inspect Docker bridge network: %v", err)
	}
	for _, cfg := range inspect.Network.IPAM.Config {
		if cfg.Gateway.IsValid() {
			return cfg.Gateway.String()
		}
	}
	t.Fatal("Docker bridge network has no IPAM gateway")
	return ""
}

func createInternalDockerNetwork(t *testing.T, dockerClient *client.Client) (string, string) {
	t.Helper()
	netName := "nro-relay-site-" + uuid.NewString()[:8]
	created, err := dockerClient.NetworkCreate(t.Context(), netName, client.NetworkCreateOptions{
		Driver:   "bridge",
		Internal: true,
	})
	if err != nil {
		t.Fatalf("create internal Docker network %q: %v", netName, err)
	}
	t.Cleanup(func() {
		_, _ = dockerClient.NetworkRemove(context.Background(), created.ID, client.NetworkRemoveOptions{})
	})
	inspect, err := dockerClient.NetworkInspect(t.Context(), created.ID, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatalf("inspect internal Docker network %q: %v", netName, err)
	}
	for _, cfg := range inspect.Network.IPAM.Config {
		if cfg.Subnet.IsValid() {
			return netName, cfg.Subnet.String()
		}
	}
	t.Fatalf("internal Docker network %q has no IPAM subnet", netName)
	return "", ""
}

func startCallHomeServer(
	t *testing.T,
	env *TestEnvironment,
	trustDomain, bindIP string,
	caPEM, serverCertPEM, serverKeyPEM []byte,
) (*callhome.Runtime, int) {
	t.Helper()
	verifier, err := callhome.NewTLSIdentityVerifier(trustDomain)
	if err != nil {
		t.Fatalf("NewTLSIdentityVerifier() error = %v", err)
	}
	runtime, err := callhome.NewRuntime(callhome.RuntimeConfig{
		Store:                 callhome.NewPGSessionStore(env.Pool),
		IdentityResolver:      verifier,
		ReplicaClientResolver: topologyNoopReplicaResolver{},
		ReplicaAuthorizer:     verifier,
		ReplicaID:             "maestro-0",
		HeartbeatInterval:     500 * time.Millisecond,
		LeaseDuration:         5 * time.Second,
		OperationTimeout:      15 * time.Second,
		Logger:                slogt.New(t),
	})
	if err != nil {
		t.Fatalf("callhome.NewRuntime() error = %v", err)
	}

	serverCert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		t.Fatalf("load call-home server cert: %v", err)
	}
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(caPEM)

	listener, err := net.Listen("tcp", net.JoinHostPort(bindIP, "0"))
	if err != nil {
		t.Fatalf("listen call-home on %s: %v", bindIP, err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    caPool,
	})))
	runtime.RegisterServices(server)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	return runtime, listener.Addr().(*net.TCPAddr).Port
}

// startFakeAuthServices serves both the fake OAuth token endpoint (reachable
// from containers via the Docker bridge gateway) and the fake Vault SSH signer
// (reachable from Maestro via 127.0.0.1 to satisfy vaultssh's loopback check).
func startFakeAuthServices(t *testing.T, oauthToken, allowedPrincipal string) (int, []byte) {
	t.Helper()
	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate Vault SSH CA key: %v", err)
	}
	caSigner, err := ssh.NewSignerFromKey(caKey)
	if err != nil {
		t.Fatalf("build Vault SSH CA signer: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": oauthToken,
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	})
	mux.HandleFunc("POST /v1/auth/jwt/topology/login", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"auth": map[string]any{"client_token": "topology-vault-token", "lease_duration": 3600},
		})
	})
	mux.HandleFunc("POST /v1/ssh/topology/sign/maestro", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		if decodeErr := json.NewDecoder(r.Body).Decode(&req); decodeErr != nil {
			http.Error(w, decodeErr.Error(), http.StatusBadRequest)
			return
		}
		pub, _, _, _, parseErr := ssh.ParseAuthorizedKey([]byte(req["public_key"]))
		if parseErr != nil {
			http.Error(w, parseErr.Error(), http.StatusBadRequest)
			return
		}
		cert := &ssh.Certificate{
			Key:             pub,
			CertType:        ssh.UserCert,
			ValidPrincipals: []string{allowedPrincipal},
			ValidAfter:      uint64(time.Now().Add(-time.Minute).Unix()),
			ValidBefore:     uint64(time.Now().Add(time.Hour).Unix()),
		}
		if signErr := cert.SignCert(rand.Reader, caSigner); signErr != nil {
			http.Error(w, signErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"signed_key": string(ssh.MarshalAuthorizedKey(cert))},
		})
	})

	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("listen fake auth services: %v", err)
	}
	srv := httptest.NewUnstartedServer(mux)
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return ln.Addr().(*net.TCPAddr).Port, ssh.MarshalAuthorizedKey(caSigner.PublicKey())
}

type certIssuer func(cn string, dnsNames []string, uris []*url.URL, eku x509.ExtKeyUsage) (certPEM, keyPEM []byte)

func newEphemeralCA(t *testing.T) ([]byte, certIssuer) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "relay-topology-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	var serial atomic.Int64
	serial.Store(1)
	issue := func(cn string, dnsNames []string, uris []*url.URL, eku x509.ExtKeyUsage) ([]byte, []byte) {
		key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if keyErr != nil {
			t.Fatalf("generate leaf key: %v", keyErr)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial.Add(1)),
			Subject:      pkix.Name{CommonName: cn},
			DNSNames:     dnsNames,
			URIs:         uris,
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{eku},
		}
		der, certErr := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if certErr != nil {
			t.Fatalf("create leaf cert: %v", certErr)
		}
		keyDER, marshalErr := x509.MarshalECPrivateKey(key)
		if marshalErr != nil {
			t.Fatalf("marshal leaf key: %v", marshalErr)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	}
	return caPEM, issue
}

type lateBoundCallHomeDispatcher struct {
	target atomic.Pointer[callhome.Runtime]
}

func (d *lateBoundCallHomeDispatcher) REST(ctx context.Context, key callhome.SessionKey, req *callhomev1.RestRequest) (*callhomev1.RestResponse, error) {
	return d.target.Load().REST(ctx, key, req)
}

func (d *lateBoundCallHomeDispatcher) GRPC(ctx context.Context, key callhome.SessionKey, req *callhomev1.GrpcRequest) (*callhomev1.GrpcResponse, error) {
	return d.target.Load().GRPC(ctx, key, req)
}

func (d *lateBoundCallHomeDispatcher) OpenTunnel(ctx context.Context, key callhome.SessionKey, target string) (net.Conn, error) {
	return d.target.Load().OpenTunnel(ctx, key, target)
}

type topologyNoopReplicaResolver struct{}

func (topologyNoopReplicaResolver) ResolveReplica(context.Context, string) (callhomev1.MaestroReplicaRelayClient, error) {
	return nil, errors.New("unexpected replica lookup in single-replica topology test")
}
