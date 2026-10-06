// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nicogrpc_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/dsx-ai-factory/remediation-orchestrator/workflowtest"
)

const workflowTestServerName = "nico.test"

type nicoWorkflowTestServer struct {
	nicopb.UnimplementedForgeServer
	requests       chan string
	machineQueries chan *nicopb.MachineSearchConfig
	attempts       atomic.Int32
	clientCertPath string
	clientKeyPath  string
	rootCAPath     string
}

type workflowTestPKI struct {
	serverTLSConfig *tls.Config
	clientCertPath  string
	clientKeyPath   string
	rootCAPath      string
}

type workflowTestCertificate struct {
	tlsCertificate tls.Certificate
	certificatePEM []byte
	privateKeyPEM  []byte
}

func (s *nicoWorkflowTestServer) Echo(_ context.Context, request *nicopb.EchoRequest) (*nicopb.EchoResponse, error) {
	s.requests <- request.GetMessage()
	if s.attempts.Add(1) == 1 {
		return nil, errors.New("temporary failure")
	}
	return &nicopb.EchoResponse{Message: request.GetMessage()}, nil
}

func (s *nicoWorkflowTestServer) FindMachineIds(_ context.Context, request *nicopb.MachineSearchConfig) (*nicopb.MachineIdList, error) {
	s.machineQueries <- request
	return &nicopb.MachineIdList{MachineIds: []*nicopb.MachineId{{Id: "machine-1"}}}, nil
}

func TestModuleWorkflowPassesDataHallAndRetryPolicy(t *testing.T) {
	endpoint, server := startWorkflowTestNICoServer(t)
	t.Setenv("NICOGRPC_TEST_ENDPOINT", endpoint)
	t.Setenv("NICOGRPC_TEST_CLIENT_CERT", server.clientCertPath)
	t.Setenv("NICOGRPC_TEST_CLIENT_KEY", server.clientKeyPath)
	t.Setenv("NICOGRPC_TEST_ROOT_CA", server.rootCAPath)

	environment := workflowtest.New(t, http.NotFoundHandler())
	workflowContext, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	const message = "hello from Starlark"
	workflow, err := environment.StartWorkflow(
		workflowContext,
		"module_workflow.star",
		"test_nicogrpc_echo",
		map[string]any{"message": message},
	)
	if err != nil {
		t.Fatalf("start NICo gRPC workflow: %v", err)
	}
	observation, err := environment.AwaitWorkflow(
		workflowContext,
		"module_workflow.star",
		"test_nicogrpc_echo",
		workflow,
	)
	if err != nil {
		t.Fatalf("await NICo gRPC workflow: %v", err)
	}
	if observation.Status != "WORKFLOW_EXECUTION_STATUS_COMPLETED" {
		t.Fatalf("workflow status = %q, want WORKFLOW_EXECUTION_STATUS_COMPLETED", observation.Status)
	}

	var result struct {
		Echo struct {
			Message string `json:"message"`
		} `json:"echo"`
		Machines struct {
			MachineIDs []struct {
				ID string `json:"id"`
			} `json:"machine_ids"`
		} `json:"machines"`
	}
	if err := json.Unmarshal(observation.QueryResult, &result); err != nil {
		t.Fatalf("decode workflow result %s: %v", observation.QueryResult, err)
	}
	if result.Echo.Message != message {
		t.Errorf("workflow message = %q, want %q", result.Echo.Message, message)
	}
	if len(result.Machines.MachineIDs) != 1 || result.Machines.MachineIDs[0].ID != "machine-1" {
		t.Errorf("workflow machine IDs = %+v, want machine-1", result.Machines.MachineIDs)
	}

	if attempts := server.attempts.Load(); attempts != 2 {
		t.Errorf("NICo gRPC Echo attempts = %d, want 2", attempts)
	}
	for range 2 {
		select {
		case request := <-server.requests:
			if request != message {
				t.Errorf("NICo gRPC request message = %q, want %q", request, message)
			}
		default:
			t.Fatal("NICo gRPC server did not receive both Echo requests")
		}
	}
	select {
	case query := <-server.machineQueries:
		if !query.IncludeDpus || query.GetRackId().GetId() != "rack-1" {
			t.Errorf("machine search = %+v, want include_dpus and rack-1", query)
		}
	default:
		t.Fatal("NICo gRPC server did not receive the typed machine search")
	}
}

func startWorkflowTestNICoServer(t *testing.T) (string, *nicoWorkflowTestServer) {
	t.Helper()

	pki := newWorkflowTestPKI(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for NICo gRPC workflow test: %v", err)
	}
	service := &nicoWorkflowTestServer{requests: make(chan string, 2), machineQueries: make(chan *nicopb.MachineSearchConfig, 1)}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(pki.serverTLSConfig)))
	nicopb.RegisterForgeServer(server, service)
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- server.Serve(listener)
	}()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
		if serveErr := <-serveDone; serveErr != nil {
			t.Errorf("serve NICo gRPC workflow test: %v", serveErr)
		}
	})

	service.clientCertPath = pki.clientCertPath
	service.clientKeyPath = pki.clientKeyPath
	service.rootCAPath = pki.rootCAPath
	return listener.Addr().String(), service
}

func newWorkflowTestPKI(t *testing.T) workflowTestPKI {
	t.Helper()

	now := time.Now()
	caKey := newWorkflowTestPrivateKey(t)
	caTemplate := &x509.Certificate{
		SerialNumber:          newWorkflowTestSerialNumber(t),
		Subject:               pkix.Name{CommonName: "NICo gRPC workflow test CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create NICo gRPC workflow test CA: %v", err)
	}
	caCertificate, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse NICo gRPC workflow test CA: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	serverCertificate := newWorkflowTestCertificate(
		t,
		caCertificate,
		caKey,
		"NICo gRPC workflow test server",
		[]string{workflowTestServerName},
		[]x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	)
	clientCertificate := newWorkflowTestCertificate(
		t,
		caCertificate,
		caKey,
		"NICo gRPC workflow test client",
		nil,
		[]x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	)

	clientCAPool := x509.NewCertPool()
	clientCAPool.AddCert(caCertificate)
	directory := t.TempDir()
	return workflowTestPKI{
		serverTLSConfig: &tls.Config{
			Certificates: []tls.Certificate{serverCertificate.tlsCertificate},
			ClientAuth:   tls.RequireAndVerifyClientCert,
			ClientCAs:    clientCAPool,
			MinVersion:   tls.VersionTLS12,
		},
		clientCertPath: writeWorkflowTestFile(t, directory, "client.crt", clientCertificate.certificatePEM),
		clientKeyPath:  writeWorkflowTestFile(t, directory, "client.key", clientCertificate.privateKeyPEM),
		rootCAPath:     writeWorkflowTestFile(t, directory, "ca.crt", caPEM),
	}
}

func newWorkflowTestCertificate(
	t *testing.T,
	caCertificate *x509.Certificate,
	caKey *ecdsa.PrivateKey,
	commonName string,
	dnsNames []string,
	extendedKeyUsage []x509.ExtKeyUsage,
) workflowTestCertificate {
	t.Helper()

	privateKey := newWorkflowTestPrivateKey(t)
	template := &x509.Certificate{
		SerialNumber: newWorkflowTestSerialNumber(t),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    caCertificate.NotBefore,
		NotAfter:     caCertificate.NotAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  extendedKeyUsage,
		DNSNames:     dnsNames,
	}
	certificateDER, err := x509.CreateCertificate(rand.Reader, template, caCertificate, &privateKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create %s certificate: %v", commonName, err)
	}
	privateKeyDER, err := x509.MarshalECPrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal %s private key: %v", commonName, err)
	}
	certificatePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER})
	privateKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: privateKeyDER})
	tlsCertificate, err := tls.X509KeyPair(certificatePEM, privateKeyPEM)
	if err != nil {
		t.Fatalf("load %s key pair: %v", commonName, err)
	}
	return workflowTestCertificate{
		tlsCertificate: tlsCertificate,
		certificatePEM: certificatePEM,
		privateKeyPEM:  privateKeyPEM,
	}
}

func newWorkflowTestPrivateKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate NICo gRPC workflow test private key: %v", err)
	}
	return privateKey
}

func newWorkflowTestSerialNumber(t *testing.T) *big.Int {
	t.Helper()
	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatalf("generate NICo gRPC workflow test serial number: %v", err)
	}
	return serialNumber
}

func writeWorkflowTestFile(t *testing.T, directory, name string, contents []byte) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatalf("write NICo gRPC workflow test file %s: %v", name, err)
	}
	return path
}
