// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const (
	initialRetryDelay = 500 * time.Millisecond
	maximumRetryDelay = 8 * time.Second
	backoffFactor     = 2.0
	retryJitter       = 0.25
)

var (
	firebirdIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*\.[0-9A-HJKMNP-TV-Z]{26}$`)
	projectIDPattern  = regexp.MustCompile(`^project\.[0-9A-HJKMNP-TV-Z]{26}$`)
	bmIDPattern       = regexp.MustCompile(`^bm\.[0-9A-HJKMNP-TV-Z]{26}$`)
)

// Transport retries are limited to reads and repeatable token issuance so a
// lost response cannot cause a mutating RPC to be submitted twice.
var retryableUnaryMethods = map[string]struct{}{
	v1.UserManagementService_Token_FullMethodName:                   {},
	v1.ProjectService_ListProjects_FullMethodName:                   {},
	v1.BMService_GetBM_FullMethodName:                               {},
	v1.BMService_ListBMs_FullMethodName:                             {},
	v1.BMService_ListTenantBMs_FullMethodName:                       {},
	v1.OperationService_GetOperation_FullMethodName:                 {},
	v1.MaintenanceEventService_ListMaintenanceEvents_FullMethodName: {},
	v1.MaintenanceEventService_GetMaintenanceEvent_FullMethodName:   {},
}

type projectService interface {
	ListProjects(context.Context, *v1.ListProjectsRequest, ...grpc.CallOption) (*v1.ListProjectsResponse, error)
}

type bmService interface {
	GetBM(context.Context, *v1.GetBMRequest, ...grpc.CallOption) (*v1.BMResponse, error)
	ListBMs(context.Context, *v1.ListBMsRequest, ...grpc.CallOption) (*v1.ListBMsResponse, error)
	ListTenantBMs(context.Context, *v1.ListTenantBMsRequest, ...grpc.CallOption) (*v1.ListBMsResponse, error)
	PowerOnBM(context.Context, *v1.PowerControlBMRequest, ...grpc.CallOption) (*v1.OperationResponse, error)
	PowerOffBM(context.Context, *v1.PowerControlBMRequest, ...grpc.CallOption) (*v1.OperationResponse, error)
	RebootBM(context.Context, *v1.PowerControlBMRequest, ...grpc.CallOption) (*v1.OperationResponse, error)
}

type operationService interface {
	GetOperation(context.Context, *v1.GetOperationRequest, ...grpc.CallOption) (*v1.OperationResponse, error)
}

type maintenanceService interface {
	ListMaintenanceEvents(context.Context, *v1.ListMaintenanceEventsRequest, ...grpc.CallOption) (*v1.ListMaintenanceEventsResponse, error)
	GetMaintenanceEvent(context.Context, *v1.GetMaintenanceEventRequest, ...grpc.CallOption) (*v1.GetMaintenanceEventResponse, error)
	CreateMaintenanceEventForInstance(context.Context, *v1.CreateMaintenanceEventForInstanceRequest, ...grpc.CallOption) (*v1.MaintenanceEventResponse, error)
	AckMaintenanceEvent(context.Context, *v1.AckMaintenanceEventRequest, ...grpc.CallOption) (*v1.MaintenanceEventResponse, error)
	AckMaintenanceEventsForInstance(context.Context, *v1.AckMaintenanceEventsForInstanceRequest, ...grpc.CallOption) (*v1.MaintenanceEventResponse, error)
}

type tokenService interface {
	Token(context.Context, *v1.TokenRequest, ...grpc.CallOption) (*v1.TokenResponse, error)
}

type client struct {
	projects    projectService
	bms         bmService
	operations  operationService
	maintenance maintenanceService

	requestTimeout time.Duration
	closeFn        func() error
}

func (c *client) close() error {
	if c.closeFn == nil {
		return nil
	}
	return c.closeFn()
}

type clientLease struct {
	client  *client
	once    sync.Once
	release func()
}

func (l *clientLease) releaseOnce() {
	if l == nil {
		return
	}
	l.once.Do(l.release)
}

// ClientRegistry reuses Firebird clients while allowing tenant configuration to rotate safely.
type ClientRegistry struct {
	mu      sync.Mutex
	current map[string]*clientRegistryEntry
	retired map[*clientRegistryEntry]struct{}
}

type clientRegistryEntry struct {
	fingerprint string
	client      *client
	leases      int
}

var defaultClientRegistry = NewClientRegistry()

// NewClientRegistry creates an empty Firebird client registry.
func NewClientRegistry() *ClientRegistry {
	return &ClientRegistry{
		current: make(map[string]*clientRegistryEntry),
		retired: make(map[*clientRegistryEntry]struct{}),
	}
}

// DefaultClientRegistry returns the process-wide registry used by module loaders.
func DefaultClientRegistry() *ClientRegistry {
	return defaultClientRegistry
}

func (r *ClientRegistry) acquire(ctx context.Context, cfg ModuleConfig) (*clientLease, error) {
	fingerprint := clientConfigFingerprint(cfg)
	key := tenantcontext.TenantIDFromActivityContext(ctx)
	if key == "" {
		key = tenantcontext.FromActivityContext(ctx)
	}
	if key == "" {
		// Static loading has one immutable config and no propagated tenant identity.
		key = "static:" + fingerprint
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if entry := r.current[key]; entry != nil && entry.fingerprint == fingerprint {
		return r.lease(entry), nil
	}
	client, err := newClient(cfg, nil)
	if err != nil {
		return nil, err
	}
	if previous := r.current[key]; previous != nil {
		if previous.leases == 0 {
			_ = previous.client.close()
		} else {
			r.retired[previous] = struct{}{}
		}
	}
	entry := &clientRegistryEntry{fingerprint: fingerprint, client: client}
	r.current[key] = entry
	return r.lease(entry), nil
}

// Close closes every client retained by the registry.
func (r *ClientRegistry) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var errs []error
	for key, entry := range r.current {
		errs = append(errs, entry.client.close())
		delete(r.current, key)
	}
	for entry := range r.retired {
		errs = append(errs, entry.client.close())
		delete(r.retired, entry)
	}
	return errors.Join(errs...)
}

func (r *ClientRegistry) lease(entry *clientRegistryEntry) *clientLease {
	entry.leases++
	return &clientLease{
		client: entry.client,
		release: func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			entry.leases--
			if entry.leases == 0 {
				if _, retired := r.retired[entry]; retired {
					_ = entry.client.close()
					delete(r.retired, entry)
				}
			}
		},
	}
}

func clientConfigFingerprint(cfg ModuleConfig) string {
	cfg = cfg.WithDefaults()
	sum := sha256.Sum256([]byte(strings.Join([]string{
		cfg.GRPCEndpoint,
		cfg.ClientID,
		cfg.ClientSecret,
		cfg.RequestTimeout,
		fmt.Sprint(cfg.RetryCount),
	}, "\x00")))
	return hex.EncodeToString(sum[:])
}

type clientOptions struct {
	tlsConfig *tls.Config
	now       func() time.Time
	sleep     func(context.Context, time.Duration) error
	random    func() float64
}

func newClient(cfg ModuleConfig, opts *clientOptions) (*client, error) {
	cfg = cfg.WithDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	endpoint, _ := url.Parse(cfg.GRPCEndpoint)

	if opts == nil {
		opts = &clientOptions{}
	}
	tlsConfig := opts.tlsConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		tlsConfig = tlsConfig.Clone()
		tlsConfig.MinVersion = max(tlsConfig.MinVersion, tls.VersionTLS12)
	}
	if tlsConfig.ServerName == "" {
		tlsConfig.ServerName = endpoint.Hostname()
	}
	now := opts.now
	if now == nil {
		now = time.Now
	}
	sleep := opts.sleep
	if sleep == nil {
		sleep = sleepContext
	}
	random := opts.random
	if random == nil {
		random = rand.Float64
	}

	tokens := newTokenManager(nil, cfg.ClientID, cfg.ClientSecret, now)
	retry := retryUnaryInterceptor(cfg.RetryCount, sleep, random)
	auth := authUnaryInterceptor(tokens)

	conn, err := grpc.NewClient(
		endpoint.Host,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)),
		grpc.WithChainUnaryInterceptor(retry, auth),
	)
	if err != nil {
		return nil, fmt.Errorf("create Firebird gRPC client: %w", err)
	}
	tokens.service = v1.NewUserManagementServiceClient(conn)

	return &client{
		projects:       v1.NewProjectServiceClient(conn),
		bms:            v1.NewBMServiceClient(conn),
		operations:     v1.NewOperationServiceClient(conn),
		maintenance:    v1.NewMaintenanceEventServiceClient(conn),
		requestTimeout: cfg.requestTimeout(),
		closeFn:        conn.Close,
	}, nil
}

func authUnaryInterceptor(tokens *tokenManager) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, callOpts ...grpc.CallOption) error {
		if method == v1.UserManagementService_Token_FullMethodName {
			return invoker(ctx, method, req, reply, cc, callOpts...)
		}
		accessToken, err := tokens.accessToken(ctx)
		if err != nil {
			return err
		}
		callCtx := metadata.AppendToOutgoingContext(withoutAuthorization(ctx), "authorization", "Bearer "+accessToken)
		err = invoker(callCtx, method, req, reply, cc, callOpts...)
		if status.Code(err) != codes.Unauthenticated {
			return err
		}
		tokens.invalidate(accessToken)
		if _, retryable := retryableUnaryMethods[method]; !retryable {
			return err
		}
		accessToken, tokenErr := tokens.accessToken(ctx)
		if tokenErr != nil {
			return tokenErr
		}
		callCtx = metadata.AppendToOutgoingContext(withoutAuthorization(ctx), "authorization", "Bearer "+accessToken)
		return invoker(callCtx, method, req, reply, cc, callOpts...)
	}
}

type tokenManager struct {
	mu sync.Mutex

	service      tokenService
	clientID     string
	clientSecret string
	now          func() time.Time

	access    string
	refresh   string
	refreshAt time.Time
}

func newTokenManager(service tokenService, clientID, clientSecret string, now func() time.Time) *tokenManager {
	return &tokenManager{
		service:      service,
		clientID:     clientID,
		clientSecret: clientSecret,
		now:          now,
	}
}

func (m *tokenManager) accessToken(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.access != "" && m.now().Before(m.refreshAt) {
		return m.access, nil
	}
	if m.refresh != "" {
		if err := m.request(ctx, &v1.TokenRequest{
			GrantType:    "refresh_token",
			ClientId:     m.clientID,
			ClientSecret: m.clientSecret,
			RefreshToken: m.refresh,
		}); err == nil {
			return m.access, nil
		}
		m.clear()
	}
	if err := m.request(ctx, &v1.TokenRequest{
		GrantType:    "client_credentials",
		ClientId:     m.clientID,
		ClientSecret: m.clientSecret,
	}); err != nil {
		return "", fmt.Errorf("authenticate Firebird service account: %w", err)
	}
	return m.access, nil
}

func (m *tokenManager) request(ctx context.Context, request *v1.TokenRequest) error {
	response, err := m.service.Token(withoutAuthorization(ctx), request)
	if err != nil {
		return err
	}
	if response.GetAccessToken() == "" || response.GetExpiresIn() <= 0 {
		return fmt.Errorf("token response did not include a usable access token")
	}
	lifetime := time.Duration(response.GetExpiresIn()) * time.Second
	window := min(lifetime/10, 5*time.Minute)
	if window < time.Second {
		window = time.Second
	}
	m.access = response.GetAccessToken()
	m.refresh = response.GetRefreshToken()
	m.refreshAt = m.now().Add(lifetime - window)
	return nil
}

func withoutAuthorization(ctx context.Context) context.Context {
	outgoing, ok := metadata.FromOutgoingContext(ctx)
	if !ok {
		return ctx
	}
	sanitized := outgoing.Copy()
	sanitized.Delete("authorization")
	return metadata.NewOutgoingContext(ctx, sanitized)
}

func (m *tokenManager) invalidate(rejected string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.access == rejected {
		m.clear()
	}
}

func (m *tokenManager) clear() {
	m.access = ""
	m.refresh = ""
	m.refreshAt = time.Time{}
}

func retryUnaryInterceptor(retries int, sleep func(context.Context, time.Duration) error, random func() float64) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if _, retryable := retryableUnaryMethods[method]; !retryable {
			return invoker(ctx, method, req, reply, cc, opts...)
		}
		var err error
		for attempt := 0; attempt <= retries; attempt++ {
			err = invoker(ctx, method, req, reply, cc, opts...)
			if !isRetryable(status.Code(err), false) || attempt == retries {
				return err
			}
			if sleepErr := sleep(ctx, retryDelay(attempt, random())); sleepErr != nil {
				return sleepErr
			}
		}
		return err
	}
}

func retryDelay(attempt int, random float64) time.Duration {
	base := float64(initialRetryDelay) * math.Pow(backoffFactor, float64(attempt))
	base = min(base, float64(maximumRetryDelay))
	factor := 1 - retryJitter + random*(2*retryJitter)
	return time.Duration(base * factor)
}

func isRetryable(code codes.Code, polling bool) bool {
	switch code {
	case codes.Unavailable, codes.ResourceExhausted, codes.Internal, codes.Unknown:
		return true
	case codes.DeadlineExceeded:
		return polling
	default:
		return false
	}
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
