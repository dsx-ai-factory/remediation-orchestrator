// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package callhome

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

const testTrustDomain = "callhome.example.test"

func TestTLSIdentityVerifierResolvesAgentIdentity(t *testing.T) {
	tenantUUID := uuid.New()
	identityURI, err := AgentIdentityURI(testTrustDomain, tenantUUID, "site-one")
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewTLSIdentityVerifier(testTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := verifier.ResolveAgentIdentity(verifiedPeerContext(identityURI))
	if err != nil {
		t.Fatalf("ResolveAgentIdentity() error = %v", err)
	}
	if identity != (AgentIdentity{TenantUUID: tenantUUID, SiteID: "site-one"}) {
		t.Fatalf("ResolveAgentIdentity() = %+v", identity)
	}
}

func TestTLSIdentityVerifierSeparatesAgentAndReplicaRoles(t *testing.T) {
	agentURI, err := AgentIdentityURI(testTrustDomain, uuid.New(), "site-one")
	if err != nil {
		t.Fatal(err)
	}
	replicaURI, err := ReplicaIdentityURI(testTrustDomain, "maestro-0")
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewTLSIdentityVerifier(testTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.AuthorizeReplica(verifiedPeerContext(agentURI)); err == nil {
		t.Fatal("AuthorizeReplica() accepted an Agent certificate")
	}
	if _, err := verifier.ResolveAgentIdentity(verifiedPeerContext(replicaURI)); err == nil {
		t.Fatal("ResolveAgentIdentity() accepted a replica certificate")
	}
	if err := verifier.AuthorizeReplica(verifiedPeerContext(replicaURI)); err != nil {
		t.Fatalf("AuthorizeReplica() error = %v", err)
	}
}

func TestTLSIdentityVerifierRejectsMultipleMaestroIdentities(t *testing.T) {
	first, err := ReplicaIdentityURI(testTrustDomain, "maestro-0")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ReplicaIdentityURI(testTrustDomain, "maestro-1")
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewTLSIdentityVerifier(testTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.AuthorizeReplica(verifiedPeerContext(first, second)); err == nil {
		t.Fatal("AuthorizeReplica() accepted multiple Maestro identities")
	}
}

func TestTLSIdentityVerifierRequiresVerifiedCertificate(t *testing.T) {
	verifier, err := NewTLSIdentityVerifier(testTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	ctx := peer.NewContext(context.Background(), &peer.Peer{AuthInfo: credentials.TLSInfo{
		State: tls.ConnectionState{PeerCertificates: []*x509.Certificate{{}}},
	}})
	if _, err := verifier.ResolveAgentIdentity(ctx); err == nil {
		t.Fatal("ResolveAgentIdentity() accepted an unverified certificate")
	}
}

func TestTLSReplicaClientResolverConstrainsAddresses(t *testing.T) {
	resolver, err := NewTLSReplicaClientResolver(ReplicaResolverConfig{
		DNSDomain: "maestro-headless.namespace.svc",
		Port:      9443,
		TLSConfig: testReplicaTLSConfig(),
	})
	if err != nil {
		t.Fatalf("NewTLSReplicaClientResolver() error = %v", err)
	}
	t.Cleanup(func() {
		if err := resolver.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	if _, err := resolver.ResolveReplica(t.Context(), "maestro-0"); err != nil {
		t.Fatalf("ResolveReplica() error = %v", err)
	}
	connection := resolver.connections["maestro-0"]
	if connection == nil || connection.Target() != "maestro-0.maestro-headless.namespace.svc:9443" {
		t.Fatalf("replica target = %v", connection)
	}
	if _, err := resolver.ResolveReplica(t.Context(), "attacker.example.test:443"); err == nil {
		t.Fatal("ResolveReplica() accepted a non-label replica ID")
	}
	if err := resolver.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := resolver.ResolveReplica(t.Context(), "maestro-0"); err == nil {
		t.Fatal("ResolveReplica() succeeded after Close()")
	}
}

func TestTLSReplicaClientResolverRejectsInsecureTLS(t *testing.T) {
	config := testReplicaTLSConfig()
	config.InsecureSkipVerify = true
	_, err := NewTLSReplicaClientResolver(ReplicaResolverConfig{
		DNSDomain: "maestro-headless.namespace.svc",
		Port:      9443,
		TLSConfig: config,
	})
	if err == nil {
		t.Fatal("NewTLSReplicaClientResolver() error = nil")
	}
}

func verifiedPeerContext(identityURIs ...*url.URL) context.Context {
	certificate := &x509.Certificate{URIs: identityURIs}
	return peer.NewContext(context.Background(), &peer.Peer{AuthInfo: credentials.TLSInfo{
		State: tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{certificate}}},
	}})
}

func testReplicaTLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      x509.NewCertPool(),
		Certificates: []tls.Certificate{{}},
	}
}
