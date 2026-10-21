// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/proto"
)

func fixtureCertificates(t *testing.T) (TLS, *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test fixture CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "test fixture"}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	c := TLS{CA: filepath.Join(directory, "ca.pem"), Certificate: filepath.Join(directory, "client.pem"), Key: filepath.Join(directory, "client.key")}
	for path, data := range map[string][]byte{c.CA: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), c.Certificate: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), c.Key: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})} {
		if err = os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	server, err := loadTLS(c)
	if err != nil {
		t.Fatal(err)
	}
	server.ClientCAs = server.RootCAs
	server.ClientAuth = tls.RequireAndVerifyClientCert
	return c, server
}

func TestBuiltInAdapterControlAndGRPCTransports(t *testing.T) {
	f, u, _, tc := newAdapterFixture(t, "restart", "ambiguous")
	certificate, serverTLS := fixtureCertificates(t)
	cfg := f.cfg
	leaf, parseErr := x509.ParseCertificate(serverTLS.Certificates[0].Certificate[0])
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	fingerprint := sha256.Sum256(leaf.Raw)
	cfg.Fixture.ClientCertificateSHA256 = []string{hex.EncodeToString(fingerprint[:])}
	serverTLS.VerifyConnection = func(state tls.ConnectionState) error { return verifyFixturePeer(cfg.Fixture, state) }
	cfg.Fixture.ServerTLS = certificate
	cfg.Fixture.ControlTLS = certificate
	cfg.Fixture.GRPCTLS = certificate
	cfg.Fixture.ClientCA = certificate.CA
	cfg.Fixture.GRPCUpstream = "127.0.0.1:1"
	cfg.Fixture.RESTListen = "127.0.0.1:1"
	cfg.Fixture.GRPCListen = "127.0.0.1:2"
	cfg.Fixture.MQTTListen = "127.0.0.1:3"
	cfg.Fixture.ControlListen = "127.0.0.1:4"
	cfg.Fixture.ControlTokenEnv = "DPU_FIXTURE_TEST_CONTROL"
	token := strings.Repeat("t", 32)
	t.Setenv(cfg.Fixture.ControlTokenEnv, token)
	control := httptest.NewUnstartedServer(f.control(token))
	control.TLS = serverTLS
	control.StartTLS()
	defer control.Close()
	cfg.Fixture.ControlURL = control.URL
	f.cfg = cfg
	raw, _ := json.Marshal(AdapterRequest{Operation: "prepare", Case: tc})
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := SiteAdapter(ctx, cfg, bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var before Snapshot
	if json.Unmarshal(out.Bytes(), &before) != nil || len(before.Event) == 0 {
		t.Fatal("control adapter did not prepare an event")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	admin := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	nicopb.RegisterForgeServer(admin, &fixtureCore{f: f})
	defer admin.Stop()
	go func() { _ = admin.Serve(listener) }()
	clientTLS, err := loadTLS(certificate)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)), grpc.WithDisableRetry())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	client := nicopb.NewForgeClient(connection)
	_, err = client.AdminPowerControl(ctx, &nicopb.AdminPowerControlRequest{MachineId: proto.String("dpu-1"), Action: nicopb.AdminPowerControlRequest_GracefulRestart})
	if err == nil || u.powers != 1 {
		t.Fatal("lost-response fixture did not forward exactly one real upstream operation")
	}
	raw, _ = json.Marshal(AdapterRequest{Operation: "observe", Case: tc})
	out.Reset()
	if err = SiteAdapter(ctx, cfg, bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var after Snapshot
	if json.Unmarshal(out.Bytes(), &after) != nil || after.PowerSubmissions != 1 || !after.UpstreamAccepted || !slices.Contains(after.FixtureFaults, "lost-action-response") {
		t.Fatal("control ledger lost acknowledgement or injection proof")
	}
	untrusted := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: clientTLS.RootCAs}}, Timeout: time.Second}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, control.URL+"/operation", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := untrusted.Do(request)
	if err == nil {
		response.Body.Close()
		t.Fatal("control accepted a client without mTLS")
	}
}

func TestFixtureRejectsUnpinnedClientEvenWithCertificate(t *testing.T) {
	cfg := FixtureConfig{ClientCertificateSHA256: []string{strings.Repeat("0", 64)}}
	if err := verifyFixturePeer(cfg, tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Raw: []byte("different approved-CA leaf")}}}); err == nil {
		t.Fatal("trusted-CA certificate bypassed the test-client pin")
	}
}
