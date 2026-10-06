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
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

const (
	identityScheme = "spiffe"
	identityRoot   = "maestro"
	agentRole      = "agent"
	replicaRole    = "replica"
)

var (
	identityComponentPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,253}[A-Za-z0-9])?$`)
	dnsLabelPattern          = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
)

// TLSIdentityVerifier binds Agent registration and internal replica access to
// identities asserted by a verified client certificate.
type TLSIdentityVerifier struct {
	trustDomain string
}

// NewTLSIdentityVerifier rejects ambiguous trust domains before the gRPC
// listener begins accepting connections.
func NewTLSIdentityVerifier(trustDomain string) (*TLSIdentityVerifier, error) {
	if err := validateDNSName(trustDomain); err != nil {
		return nil, fmt.Errorf("invalid call-home trust domain: %w", err)
	}
	return &TLSIdentityVerifier{trustDomain: trustDomain}, nil
}

// ResolveAgentIdentity accepts only an Agent URI SAN issued inside the
// configured trust domain.
func (v *TLSIdentityVerifier) ResolveAgentIdentity(ctx context.Context) (AgentIdentity, error) {
	identity, err := v.peerIdentity(ctx, agentRole)
	if err != nil {
		return AgentIdentity{}, err
	}
	tenantUUID, err := uuid.Parse(identity.components[0])
	if err != nil || tenantUUID == uuid.Nil {
		return AgentIdentity{}, errors.New("Agent certificate tenant UUID is invalid")
	}
	return AgentIdentity{TenantUUID: tenantUUID, SiteID: identity.components[1]}, nil
}

// AuthorizeReplica accepts only a replica URI SAN issued inside the configured
// trust domain. Agent certificates therefore cannot call the internal relay.
func (v *TLSIdentityVerifier) AuthorizeReplica(ctx context.Context) error {
	_, err := v.peerIdentity(ctx, replicaRole)
	return err
}

type certificateIdentity struct {
	role       string
	components []string
}

func (v *TLSIdentityVerifier) peerIdentity(ctx context.Context, expectedRole string) (certificateIdentity, error) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return certificateIdentity{}, errors.New("gRPC peer is unavailable")
	}
	tlsInfo, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(tlsInfo.State.VerifiedChains) == 0 || len(tlsInfo.State.VerifiedChains[0]) == 0 {
		return certificateIdentity{}, errors.New("verified client certificate is unavailable")
	}

	var matched []certificateIdentity
	for _, identityURI := range tlsInfo.State.VerifiedChains[0][0].URIs {
		identity, recognized, err := parseCertificateIdentity(identityURI, v.trustDomain)
		if err != nil {
			return certificateIdentity{}, err
		}
		if recognized {
			matched = append(matched, identity)
		}
	}
	if len(matched) != 1 {
		return certificateIdentity{}, fmt.Errorf("client certificate must contain exactly one Maestro identity, found %d", len(matched))
	}
	if matched[0].role != expectedRole {
		return certificateIdentity{}, fmt.Errorf("client certificate role %q cannot access %q service", matched[0].role, expectedRole)
	}
	return matched[0], nil
}

func parseCertificateIdentity(identityURI *url.URL, trustDomain string) (certificateIdentity, bool, error) {
	if identityURI == nil || identityURI.Scheme != identityScheme || identityURI.Host != trustDomain {
		return certificateIdentity{}, false, nil
	}
	if identityURI.User != nil || identityURI.RawQuery != "" || identityURI.Fragment != "" || identityURI.Port() != "" {
		return certificateIdentity{}, false, errors.New("Maestro certificate identity contains unsupported URI fields")
	}
	components := strings.Split(strings.TrimPrefix(identityURI.EscapedPath(), "/"), "/")
	if len(components) < 2 || components[0] != identityRoot {
		return certificateIdentity{}, false, nil
	}
	for i := range components {
		decoded, err := url.PathUnescape(components[i])
		if err != nil || decoded == "" || strings.Contains(decoded, "/") {
			return certificateIdentity{}, false, errors.New("Maestro certificate identity path is invalid")
		}
		components[i] = decoded
	}
	switch components[1] {
	case agentRole:
		if len(components) != 4 || !identityComponentPattern.MatchString(components[3]) {
			return certificateIdentity{}, false, errors.New("Agent certificate identity is invalid")
		}
		return certificateIdentity{role: agentRole, components: components[2:]}, true, nil
	case replicaRole:
		if len(components) != 3 || !dnsLabelPattern.MatchString(components[2]) {
			return certificateIdentity{}, false, errors.New("replica certificate identity is invalid")
		}
		return certificateIdentity{role: replicaRole, components: components[2:]}, true, nil
	default:
		return certificateIdentity{}, false, nil
	}
}

// AgentIdentityURI returns the URI SAN a certificate issuer must place on one
// Data Hall Agent certificate.
func AgentIdentityURI(trustDomain string, tenantUUID uuid.UUID, siteID string) (*url.URL, error) {
	if err := validateDNSName(trustDomain); err != nil {
		return nil, fmt.Errorf("invalid trust domain: %w", err)
	}
	if tenantUUID == uuid.Nil {
		return nil, errors.New("tenant UUID is required")
	}
	if !identityComponentPattern.MatchString(siteID) {
		return nil, errors.New("site ID is not a valid certificate identity component")
	}
	return &url.URL{Scheme: identityScheme, Host: trustDomain, Path: "/maestro/agent/" + tenantUUID.String() + "/" + siteID}, nil
}

// ReplicaIdentityURI returns the URI SAN a certificate issuer must place on a
// Remediation Orchestrator replica certificate.
func ReplicaIdentityURI(trustDomain, replicaID string) (*url.URL, error) {
	if err := validateDNSName(trustDomain); err != nil {
		return nil, fmt.Errorf("invalid trust domain: %w", err)
	}
	if !dnsLabelPattern.MatchString(replicaID) {
		return nil, errors.New("replica ID must be a DNS label")
	}
	return &url.URL{Scheme: identityScheme, Host: trustDomain, Path: "/maestro/replica/" + replicaID}, nil
}

// ReplicaResolverConfig constrains replica routing to one DNS domain and port;
// database ownership rows cannot redirect Remediation Orchestrator to arbitrary destinations.
type ReplicaResolverConfig struct {
	DNSDomain string
	Port      uint16
	TLSConfig *tls.Config
}

// Validate requires server verification and a client certificate before an
// internal relay client can be constructed.
func (c ReplicaResolverConfig) Validate() error {
	if err := validateDNSName(c.DNSDomain); err != nil {
		return fmt.Errorf("invalid replica DNS domain: %w", err)
	}
	switch {
	case c.Port == 0:
		return errors.New("replica gRPC port is required")
	case c.TLSConfig == nil:
		return errors.New("replica TLS configuration is required")
	case c.TLSConfig.InsecureSkipVerify:
		return errors.New("replica TLS server verification cannot be disabled")
	case c.TLSConfig.RootCAs == nil:
		return errors.New("replica root CA pool is required")
	case len(c.TLSConfig.Certificates) == 0 && c.TLSConfig.GetClientCertificate == nil:
		return errors.New("replica client certificate is required")
	default:
		return nil
	}
}

// TLSReplicaClientResolver caches gRPC channels by the database-selected
// replica ID. gRPC owns reconnects and reruns the TLS handshake after failures.
type TLSReplicaClientResolver struct {
	dnsDomain string
	port      uint16
	tlsConfig *tls.Config

	mu          sync.Mutex
	connections map[string]*grpc.ClientConn
	closed      bool
}

// NewTLSReplicaClientResolver constructs a resolver with TLS 1.3 as the
// minimum protocol version.
func NewTLSReplicaClientResolver(config ReplicaResolverConfig) (*TLSReplicaClientResolver, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	tlsConfig := config.TLSConfig.Clone()
	if tlsConfig.MinVersion == 0 {
		tlsConfig.MinVersion = tls.VersionTLS13
	}
	if tlsConfig.MinVersion < tls.VersionTLS13 {
		return nil, errors.New("replica TLS minimum version must be TLS 1.3 or newer")
	}
	return &TLSReplicaClientResolver{
		dnsDomain:   config.DNSDomain,
		port:        config.Port,
		tlsConfig:   tlsConfig,
		connections: make(map[string]*grpc.ClientConn),
	}, nil
}

// ResolveReplica builds addresses only from validated DNS labels and the
// configured service domain.
func (r *TLSReplicaClientResolver) ResolveReplica(ctx context.Context, replicaID string) (callhomev1.MaestroReplicaRelayClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !dnsLabelPattern.MatchString(replicaID) {
		return nil, errors.New("replica ID must be a DNS label")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("replica client resolver is closed")
	}
	if connection := r.connections[replicaID]; connection != nil {
		return callhomev1.NewMaestroReplicaRelayClient(connection), nil
	}
	address := net.JoinHostPort(replicaID+"."+r.dnsDomain, strconv.Itoa(int(r.port)))
	connection, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials.NewTLS(r.tlsConfig.Clone())))
	if err != nil {
		return nil, fmt.Errorf("create replica gRPC client for %q: %w", replicaID, err)
	}
	r.connections[replicaID] = connection
	return callhomev1.NewMaestroReplicaRelayClient(connection), nil
}

// Close releases every cached channel during Remediation Orchestrator shutdown.
func (r *TLSReplicaClientResolver) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	var closeErr error
	for replicaID, connection := range r.connections {
		if err := connection.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("close replica %q connection: %w", replicaID, err))
		}
		delete(r.connections, replicaID)
	}
	return closeErr
}

func validateDNSName(name string) error {
	if name == "" || len(name) > 253 || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
		return errors.New("DNS name is empty or malformed")
	}
	for _, label := range strings.Split(name, ".") {
		if !dnsLabelPattern.MatchString(label) {
			return fmt.Errorf("DNS label %q is invalid", label)
		}
	}
	return nil
}

var (
	_ IdentityResolver      = (*TLSIdentityVerifier)(nil)
	_ ReplicaAuthorizer     = (*TLSIdentityVerifier)(nil)
	_ ReplicaClientResolver = (*TLSReplicaClientResolver)(nil)
)
