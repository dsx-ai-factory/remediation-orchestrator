// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func tunnelTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	return tenantcontext.WithTenantUUIDInContext(ctx, uuid.NewString())
}

func TestDialAgentTunnelRouting(t *testing.T) {
	halls := []dataHallEntry{
		{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true},
		{cluster: "dh-direct", siteID: "site-direct"},
	}

	t.Run("unknown hall is a permanent route failure", func(t *testing.T) {
		acts := &activities{halls: halls, callHomeDispatcher: &recordingCallHomeDispatcher{}}
		_, err := acts.dialAgentTunnel(tunnelTestContext(t), "dh-missing", "node:22")
		if !errors.Is(err, errSSHRoute) {
			t.Errorf("error = %v, want errSSHRoute", err)
		}
	})

	t.Run("direct hall is a permanent route failure", func(t *testing.T) {
		acts := &activities{halls: halls, callHomeDispatcher: &recordingCallHomeDispatcher{}}
		_, err := acts.dialAgentTunnel(tunnelTestContext(t), "dh-direct", "node:22")
		if !errors.Is(err, errSSHRoute) {
			t.Errorf("error = %v, want errSSHRoute", err)
		}
	})

	t.Run("nil dispatcher fails instead of panicking", func(t *testing.T) {
		acts := &activities{halls: halls}
		_, err := acts.dialAgentTunnel(tunnelTestContext(t), "dh-agent", "node:22")
		if !errors.Is(err, errSSHRoute) {
			t.Errorf("error = %v, want errSSHRoute", err)
		}
	})

	t.Run("capability refusal is a permanent route failure", func(t *testing.T) {
		acts := &activities{halls: halls, callHomeDispatcher: &recordingCallHomeDispatcher{tunnelErr: callhome.ErrCapabilityUnavailable}}
		_, err := acts.dialAgentTunnel(tunnelTestContext(t), "dh-agent", "node:22")
		if !errors.Is(err, errSSHRoute) {
			t.Errorf("error = %v, want errSSHRoute", err)
		}
	})

	t.Run("a missing session passes through retryably", func(t *testing.T) {
		// An Agent mid-reconnect reports ErrSessionNotFound; classifying it as
		// a route failure would permanently fail a routine reconnect.
		acts := &activities{halls: halls, callHomeDispatcher: &recordingCallHomeDispatcher{tunnelErr: callhome.ErrSessionNotFound}}
		_, err := acts.dialAgentTunnel(tunnelTestContext(t), "dh-agent", "node:22")
		if !errors.Is(err, callhome.ErrSessionNotFound) {
			t.Errorf("error = %v, want ErrSessionNotFound to pass through", err)
		}
		if errors.Is(err, errSSHRoute) {
			t.Error("a missing session must not read as a permanent route failure")
		}
	})

	t.Run("the key carries the hall's site and the context's tenant", func(t *testing.T) {
		tenantUUID := uuid.New()
		client, server := net.Pipe()
		t.Cleanup(func() { client.Close(); server.Close() })
		dispatcher := &recordingCallHomeDispatcher{tunnelConn: client}
		acts := &activities{halls: halls, callHomeDispatcher: dispatcher}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		t.Cleanup(cancel)
		ctx = tenantcontext.WithTenantUUIDInContext(ctx, tenantUUID.String())

		conn, err := acts.dialAgentTunnel(ctx, "dh-agent", "node:22")
		if err != nil {
			t.Fatalf("dialAgentTunnel() error = %v", err)
		}
		defer conn.Close()
		if dispatcher.tunnelKey != (callhome.SessionKey{TenantUUID: tenantUUID, SiteID: "site-agent"}) {
			t.Errorf("session key = %+v, want tenant %s site site-agent", dispatcher.tunnelKey, tenantUUID)
		}
		if dispatcher.tunnelTarget != "node:22" {
			t.Errorf("tunnel target = %q, want node:22", dispatcher.tunnelTarget)
		}
	})

	t.Run("a missing tenant is a config fault, not an unknown error", func(t *testing.T) {
		acts := &activities{halls: halls, callHomeDispatcher: &recordingCallHomeDispatcher{}}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		t.Cleanup(cancel)
		_, err := acts.dialAgentTunnel(ctx, "dh-agent", "node:22")
		if !errors.Is(err, errSSHConfig) {
			t.Errorf("error = %v, want errSSHConfig", err)
		}
	})

	t.Run("a relay refusal passes through with its retry guidance intact", func(t *testing.T) {
		// The Agent reports an allowlist denial as a terminal RelayError and
		// slot exhaustion as a retryable one; the dial path must hand both to
		// the activity unflattened so its classification can read the fields.
		for _, relayErr := range []*callhome.RelayError{
			{Code: callhomev1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, Message: "target denied", Retryable: false},
			{Code: callhomev1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "too many tunnels", Retryable: true},
		} {
			acts := &activities{halls: halls, callHomeDispatcher: &recordingCallHomeDispatcher{tunnelErr: relayErr}}
			_, err := acts.dialAgentTunnel(tunnelTestContext(t), "dh-agent", "node:22")
			var got *callhome.RelayError
			if !errors.As(err, &got) || got.Code != relayErr.Code || got.Retryable != relayErr.Retryable {
				t.Errorf("error = %v, want the RelayError with code %v intact", err, relayErr.Code)
			}
			if errors.Is(err, errSSHRoute) {
				t.Errorf("RelayError %v must not be collapsed into errSSHRoute", relayErr.Code)
			}
		}
	})

	t.Run("a context without a deadline is refused", func(t *testing.T) {
		acts := &activities{halls: halls, callHomeDispatcher: &recordingCallHomeDispatcher{}}
		ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.NewString())
		if _, err := acts.dialAgentTunnel(ctx, "dh-agent", "node:22"); err == nil {
			t.Error("dialAgentTunnel() without a deadline should fail")
		}
	})
}

// faultyConn feeds tunnelConn controlled errors.
type faultyConn struct {
	net.Conn
	readErr    error
	closeWrite func() error
}

func (c *faultyConn) Read([]byte) (int, error)  { return 0, c.readErr }
func (c *faultyConn) Write([]byte) (int, error) { return 0, c.readErr }
func (c *faultyConn) Close() error              { return nil }
func (c *faultyConn) CloseWrite() error {
	if c.closeWrite == nil {
		return nil
	}
	return c.closeWrite()
}

func TestTunnelConnLatchesTransportErrors(t *testing.T) {
	transportDeath := errors.New("tunnel transport died")

	t.Run("a real error latches once", func(t *testing.T) {
		conn := &tunnelConn{Conn: &faultyConn{readErr: transportDeath}}
		if _, err := conn.Read(nil); !errors.Is(err, transportDeath) {
			t.Fatalf("Read() error = %v", err)
		}
		if !errors.Is(conn.TransportError(), transportDeath) {
			t.Errorf("TransportError() = %v, want the transport death", conn.TransportError())
		}
		// A later, different error must not displace the first.
		later := &faultyConn{readErr: errors.New("later error")}
		conn.Conn = later
		_, _ = conn.Write(nil)
		if !errors.Is(conn.TransportError(), transportDeath) {
			t.Errorf("TransportError() = %v, want the first error retained", conn.TransportError())
		}
	})

	// The caller's own cleanup races the SSH transport's read loop on every
	// exit path; these must never read as a transport death.
	for _, benign := range []error{io.EOF, net.ErrClosed, os.ErrDeadlineExceeded} {
		t.Run("ignores "+benign.Error(), func(t *testing.T) {
			conn := &tunnelConn{Conn: &faultyConn{readErr: benign}}
			_, _ = conn.Read(nil)
			_, _ = conn.Write(nil)
			if conn.TransportError() != nil {
				t.Errorf("TransportError() = %v, want nil", conn.TransportError())
			}
		})
	}
}

func TestTunnelConnCloseWrite(t *testing.T) {
	closeWriteCalls := 0
	conn := &tunnelConn{Conn: &faultyConn{closeWrite: func() error {
		closeWriteCalls++
		return nil
	}}}
	if err := conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}
	if closeWriteCalls != 1 {
		t.Errorf("CloseWrite forwarded %d times, want 1", closeWriteCalls)
	}

	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	withoutHalfClose := &tunnelConn{Conn: client}
	if err := withoutHalfClose.CloseWrite(); err == nil {
		t.Error("CloseWrite() on a conn without half-close should fail")
	}
}

// tcpPipe returns two ends of a loopback TCP connection. net.Pipe cannot host
// an SSH handshake: it is unbuffered, so both sides deadlock writing their
// version strings.
func tcpPipe(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	type acceptResult struct {
		conn net.Conn
		err  error
	}
	accepted := make(chan acceptResult, 1)
	go func() {
		conn, err := listener.Accept()
		accepted <- acceptResult{conn: conn, err: err}
	}()
	clientSide, dialErr := net.Dial("tcp", listener.Addr().String())
	if dialErr != nil {
		t.Fatalf("dial: %v", dialErr)
	}
	result := <-accepted
	if result.err != nil {
		clientSide.Close()
		t.Fatalf("accept: %v", result.err)
	}
	t.Cleanup(func() {
		clientSide.Close()
		result.conn.Close()
	})
	return clientSide, result.conn
}

// signingCAKeySource is a Vault stand-in that really signs: Sign returns a
// certificate for the requested principal issued by the test CA.
type signingCAKeySource struct {
	caSigner ssh.Signer
	signErr  error
}

func newSigningCAKeySource(t *testing.T) *signingCAKeySource {
	t.Helper()
	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caSigner, err := ssh.NewSignerFromKey(caKey)
	if err != nil {
		t.Fatalf("build CA signer: %v", err)
	}
	return &signingCAKeySource{caSigner: caSigner}
}

func (s *signingCAKeySource) CAPublicKey(context.Context, string) (string, error) {
	return string(ssh.MarshalAuthorizedKey(s.caSigner.PublicKey())), nil
}

func (s *signingCAKeySource) IssueCertificateSigner(_ context.Context, principal string) (ssh.Signer, error) {
	if s.signErr != nil {
		return nil, s.signErr
	}
	_, userKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	userSigner, err := ssh.NewSignerFromKey(userKey)
	if err != nil {
		return nil, err
	}
	certificate := &ssh.Certificate{
		Key:             userSigner.PublicKey(),
		CertType:        ssh.UserCert,
		ValidPrincipals: []string{principal},
		ValidBefore:     ssh.CertTimeInfinity,
	}
	if err := certificate.SignCert(rand.Reader, s.caSigner); err != nil {
		return nil, err
	}
	return ssh.NewCertSigner(certificate, userSigner)
}

// startSSHServer answers one SSH handshake on conn, accepting only user
// certificates issued by trustedCA, and reports the authenticated principals.
func startSSHServer(t *testing.T, conn net.Conn, trustedCA ssh.PublicKey) <-chan []string {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatalf("build host signer: %v", err)
	}
	checker := &ssh.CertChecker{
		IsUserAuthority: func(authority ssh.PublicKey) bool {
			return bytes.Equal(authority.Marshal(), trustedCA.Marshal())
		},
	}
	principals := make(chan []string, 1)
	config := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			permissions, err := checker.Authenticate(meta, key)
			if err != nil {
				return nil, err
			}
			if certificate, ok := key.(*ssh.Certificate); ok {
				select {
				case principals <- certificate.ValidPrincipals:
				default:
				}
			}
			return permissions, nil
		},
	}
	config.AddHostKey(hostSigner)
	go func() {
		serverConn, channels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for newChannel := range channels {
			_ = newChannel.Reject(ssh.UnknownChannelType, "test server accepts no channels")
		}
		serverConn.Close()
	}()
	return principals
}

// sshDialHistogram backs activities.sshDialDuration in tests and reports the
// single recorded outcome.
func sshDialHistogram(t *testing.T) (*sdkmetric.ManualReader, metric.Float64Histogram) {
	t.Helper()
	reader, meter := dpuMetricReader(t)
	histogram, err := meter.Float64Histogram("maestro_nico_ssh_dial_duration_seconds")
	if err != nil {
		t.Fatal(err)
	}
	return reader, histogram
}

func assertSSHDialOutcome(t *testing.T, reader *sdkmetric.ManualReader, wantOutcome string) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatal(err)
	}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "maestro_nico_ssh_dial_duration_seconds" {
				continue
			}
			histogram, ok := m.Data.(metricdata.Histogram[float64])
			if !ok || len(histogram.DataPoints) != 1 {
				t.Fatalf("dial histogram = %#v; want one point", m.Data)
			}
			point := histogram.DataPoints[0]
			if point.Count != 1 {
				t.Fatalf("dial histogram count = %d; want 1", point.Count)
			}
			if got, ok := point.Attributes.Value(attribute.Key("outcome")); !ok || got.AsString() != wantOutcome {
				t.Fatalf("dial histogram attributes = %v; want outcome=%s", point.Attributes, wantOutcome)
			}
			return
		}
	}
	t.Fatal("missing metric maestro_nico_ssh_dial_duration_seconds")
}

func TestSSHClientThroughTunnel(t *testing.T) {
	halls := []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}}

	t.Run("unconfigured ssh is a config error, not a panic", func(t *testing.T) {
		acts := &activities{halls: halls, callHomeDispatcher: &recordingCallHomeDispatcher{}}
		_, _, _, err := acts.sshClientThroughTunnel(tunnelTestContext(t), "dh-agent", "node:22", "")
		if !errors.Is(err, errSSHConfig) {
			t.Errorf("error = %v, want errSSHConfig", err)
		}
	})

	t.Run("handshake presents a certificate for the configured principal", func(t *testing.T) {
		signerSource := newSigningCAKeySource(t)
		clientSide, serverSide := tcpPipe(t)
		principals := startSSHServer(t, serverSide, signerSource.caSigner.PublicKey())

		reader, histogram := sshDialHistogram(t)
		acts := &activities{
			halls:              halls,
			callHomeDispatcher: &recordingCallHomeDispatcher{tunnelConn: clientSide},
			sshSigner:          signerSource,
			sshConfig:          &SSHConfig{},
			metrics:            nicoActivityMetrics{sshDialDuration: histogram},
		}
		client, conn, closeAll, err := acts.sshClientThroughTunnel(tunnelTestContext(t), "dh-agent", "node:22", "")
		if err != nil {
			t.Fatalf("sshClientThroughTunnel() error = %v", err)
		}
		defer closeAll()
		if client == nil || conn == nil {
			t.Fatal("sshClientThroughTunnel() returned a nil client or conn")
		}
		select {
		case got := <-principals:
			if len(got) != 1 || got[0] != defaultSSHUsername {
				t.Errorf("certificate principals = %v, want [%s]", got, defaultSSHUsername)
			}
		case <-time.After(time.Second):
			t.Fatal("server never authenticated the client")
		}
		if conn.TransportError() != nil {
			t.Errorf("TransportError() = %v, want nil after a clean handshake", conn.TransportError())
		}
		assertSSHDialOutcome(t, reader, sshDialOutcomeConnected)
	})

	t.Run("an explicit username overrides the configured one", func(t *testing.T) {
		signerSource := newSigningCAKeySource(t)
		clientSide, serverSide := tcpPipe(t)
		principals := startSSHServer(t, serverSide, signerSource.caSigner.PublicKey())

		acts := &activities{
			halls:              halls,
			callHomeDispatcher: &recordingCallHomeDispatcher{tunnelConn: clientSide},
			sshSigner:          signerSource,
			sshConfig:          &SSHConfig{},
		}
		_, _, closeAll, err := acts.sshClientThroughTunnel(tunnelTestContext(t), "dh-agent", "node:22", "operator")
		if err != nil {
			t.Fatalf("sshClientThroughTunnel() error = %v", err)
		}
		defer closeAll()
		select {
		case got := <-principals:
			if len(got) != 1 || got[0] != "operator" {
				t.Errorf("certificate principals = %v, want [operator]", got)
			}
		case <-time.After(time.Second):
			t.Fatal("server never authenticated the client")
		}
	})

	t.Run("a signing failure surfaces before any tunnel is opened", func(t *testing.T) {
		signerSource := newSigningCAKeySource(t)
		signerSource.signErr = errors.New("vault is down")
		dispatcher := &recordingCallHomeDispatcher{}
		acts := &activities{
			halls:              halls,
			callHomeDispatcher: dispatcher,
			sshSigner:          signerSource,
			sshConfig:          &SSHConfig{},
		}
		_, _, _, err := acts.sshClientThroughTunnel(tunnelTestContext(t), "dh-agent", "node:22", "")
		if err == nil || !strings.Contains(err.Error(), "vault is down") {
			t.Errorf("error = %v, want the signing failure", err)
		}
		if dispatcher.tunnelTarget != "" {
			t.Error("a tunnel was opened despite the signing failure")
		}
	})

	t.Run("a host that accepts TCP but never speaks SSH times out", func(t *testing.T) {
		signerSource := newSigningCAKeySource(t)
		clientSide, serverSide := net.Pipe()
		t.Cleanup(func() { serverSide.Close() })

		reader, histogram := sshDialHistogram(t)
		acts := &activities{
			halls:              halls,
			callHomeDispatcher: &recordingCallHomeDispatcher{tunnelConn: clientSide},
			sshSigner:          signerSource,
			sshConfig:          &SSHConfig{ConnectTimeout: 50 * time.Millisecond},
			metrics:            nicoActivityMetrics{sshDialDuration: histogram},
		}
		start := time.Now()
		_, _, _, err := acts.sshClientThroughTunnel(tunnelTestContext(t), "dh-agent", "node:22", "")
		if err == nil || !errors.Is(err, errSSHHandshakeTimeout) {
			t.Fatalf("error = %v, want errSSHHandshakeTimeout", err)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("timed out after %s; the timeout branch did not fire", elapsed)
		}
		// The losing branch must close the tunnel so the Agent slot frees up.
		if _, readErr := clientSide.Read(make([]byte, 1)); !errors.Is(readErr, io.ErrClosedPipe) && !errors.Is(readErr, net.ErrClosed) {
			t.Errorf("conn read after timeout = %v, want it closed", readErr)
		}
		assertSSHDialOutcome(t, reader, sshDialOutcomeHandshakeTimeout)
	})
}

func TestSSHClientThroughTunnelStampsLatchedTransportErrors(t *testing.T) {
	// The tunnel dies on the first handshake read with an error carrying no
	// recognizable type. The stamp is what lets a caller tell this apart from
	// an SSH-level failure: without it the latched error is indistinguishable
	// in the chain from the anonymous handshake error it is joined with.
	acts := &activities{
		halls:              []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}},
		callHomeDispatcher: &recordingCallHomeDispatcher{tunnelConn: &faultyConn{readErr: errors.New("stream reset by peer")}},
		sshSigner:          newSigningCAKeySource(t),
		sshConfig:          &SSHConfig{ConnectTimeout: time.Second},
	}
	_, _, _, err := acts.sshClientThroughTunnel(tunnelTestContext(t), "dh-agent", "node:22", "")
	if err == nil {
		t.Fatal("sshClientThroughTunnel() succeeded on a dead tunnel")
	}
	if !errors.Is(err, errSSHTransport) {
		t.Errorf("error = %v, want it stamped with errSSHTransport", err)
	}

	// A handshake that fails without any latched transport error must not
	// carry the stamp: the tunnel was healthy, SSH itself failed.
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { serverSide.Close() })
	acts.callHomeDispatcher = &recordingCallHomeDispatcher{tunnelConn: clientSide}
	acts.sshConfig = &SSHConfig{ConnectTimeout: 50 * time.Millisecond}
	_, _, _, err = acts.sshClientThroughTunnel(tunnelTestContext(t), "dh-agent", "node:22", "")
	if err == nil || errors.Is(err, errSSHTransport) {
		t.Errorf("error = %v, want a failure without the transport stamp", err)
	}
}
