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
	"errors"
	"sync"
	"testing"
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type fakeTokenService struct {
	mu        sync.Mutex
	requests  []*v1.TokenRequest
	responses []*v1.TokenResponse
	errors    []error
	sawAuth   bool
}

func (f *fakeTokenService) Token(ctx context.Context, request *v1.TokenRequest, _ ...grpc.CallOption) (*v1.TokenResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if outgoing, ok := metadata.FromOutgoingContext(ctx); ok && len(outgoing.Get("authorization")) > 0 {
		f.sawAuth = true
	}
	f.requests = append(f.requests, request)
	index := len(f.requests) - 1
	if index < len(f.errors) && f.errors[index] != nil {
		return nil, f.errors[index]
	}
	if index >= len(f.responses) {
		return nil, errors.New("unexpected token request")
	}
	return f.responses[index], nil
}

func TestTokenManagerRefreshAndClientCredentialsFallback(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	service := &fakeTokenService{
		responses: []*v1.TokenResponse{
			{AccessToken: "access-1", RefreshToken: "refresh-1", ExpiresIn: 100},
			nil,
			{AccessToken: "access-2", RefreshToken: "refresh-2", ExpiresIn: 100},
		},
		errors: []error{nil, status.Error(codes.Unauthenticated, "expired refresh")},
	}
	manager := newTokenManager(service, "client", "secret", func() time.Time { return now })

	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer rejected")
	token, err := manager.accessToken(ctx)
	if err != nil || token != "access-1" {
		t.Fatalf("first accessToken() = %q, %v", token, err)
	}
	now = now.Add(91 * time.Second)
	token, err = manager.accessToken(ctx)
	if err != nil || token != "access-2" {
		t.Fatalf("refreshed accessToken() = %q, %v", token, err)
	}
	if got := service.requests[0].GetGrantType(); got != "client_credentials" {
		t.Fatalf("first grant_type = %q", got)
	}
	if got := service.requests[1].GetGrantType(); got != "refresh_token" {
		t.Fatalf("second grant_type = %q", got)
	}
	if got := service.requests[2].GetGrantType(); got != "client_credentials" {
		t.Fatalf("fallback grant_type = %q", got)
	}
	if service.sawAuth {
		t.Fatal("token RPC received authorization metadata")
	}
}

func TestClientRegistryRetiresChangedConfigAfterLeaseCompletes(t *testing.T) {
	t.Parallel()
	registry := NewClientRegistry()
	ctx := tenantcontext.WithTenantIDInContext(context.Background(), "tenant-a")
	base := ModuleConfig{
		GRPCEndpoint: "https://example.test",
		ClientID:     "client-1",
		ClientSecret: "secret",
	}.WithDefaults()

	first, err := registry.acquire(ctx, base)
	if err != nil {
		t.Fatalf("acquire(first) error = %v", err)
	}
	var firstClosed int
	first.client.closeFn = func() error {
		firstClosed++
		return nil
	}
	secondConfig := base
	secondConfig.ClientID = "client-2"
	second, err := registry.acquire(ctx, secondConfig)
	if err != nil {
		t.Fatalf("acquire(second) error = %v", err)
	}
	if firstClosed != 0 {
		t.Fatal("retired client closed before its active lease completed")
	}
	first.releaseOnce()
	if firstClosed != 1 {
		t.Fatalf("retired client close count = %d, want 1", firstClosed)
	}
	second.releaseOnce()
	if err := registry.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestClientFingerprintIgnoresWorkflowOnlyConfig(t *testing.T) {
	t.Parallel()
	base := ModuleConfig{
		GRPCEndpoint: "https://example.test",
		ClientID:     "client",
		ClientSecret: "secret",
	}.WithDefaults()
	workflowOnly := base
	workflowOnly.DefaultProject = "other"
	workflowOnly.OperationWaitTimeout = "20m"
	workflowOnly.HostnameTag = "hostname"
	workflowOnly.EnableKnowledgeGraphSync = true
	workflowOnly.KnowledgeGraphTags = []string{"role"}
	if got, want := clientConfigFingerprint(workflowOnly), clientConfigFingerprint(base); got != want {
		t.Fatalf("workflow-only configuration changed client fingerprint: got %q, want %q", got, want)
	}

	clientConfig := base
	clientConfig.RequestTimeout = "10s"
	if clientConfigFingerprint(clientConfig) == clientConfigFingerprint(base) {
		t.Fatal("request timeout did not change client fingerprint")
	}
}

func TestTokenManagerCoalescesConcurrentRefresh(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	service := &fakeTokenService{responses: []*v1.TokenResponse{
		{AccessToken: "access-1", RefreshToken: "refresh-1", ExpiresIn: 100},
		{AccessToken: "access-2", RefreshToken: "refresh-2", ExpiresIn: 100},
	}}
	manager := newTokenManager(service, "client", "secret", func() time.Time { return now })
	if _, err := manager.accessToken(context.Background()); err != nil {
		t.Fatalf("initial accessToken() error = %v", err)
	}
	now = now.Add(91 * time.Second)

	const callers = 20
	var wg sync.WaitGroup
	wg.Add(callers)
	errs := make(chan error, callers)
	for range callers {
		go func() {
			defer wg.Done()
			token, err := manager.accessToken(context.Background())
			if err == nil && token != "access-2" {
				err = errors.New("unexpected token")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(service.requests) != 2 {
		t.Fatalf("Token requests = %d, want one acquisition and one coalesced refresh", len(service.requests))
	}
	if service.requests[1].GetGrantType() != "refresh_token" {
		t.Fatalf("coalesced request grant_type = %q, want refresh_token", service.requests[1].GetGrantType())
	}
}

func TestTokenManagerCapsAdaptiveRefreshWindowAtFiveMinutes(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	service := &fakeTokenService{responses: []*v1.TokenResponse{{
		AccessToken: "access", RefreshToken: "refresh", ExpiresIn: int32((10 * time.Hour) / time.Second),
	}}}
	manager := newTokenManager(service, "client", "secret", func() time.Time { return now })
	if _, err := manager.accessToken(context.Background()); err != nil {
		t.Fatalf("accessToken() error = %v", err)
	}
	want := now.Add(10*time.Hour - 5*time.Minute)
	if !manager.refreshAt.Equal(want) {
		t.Fatalf("refreshAt = %s, want %s", manager.refreshAt, want)
	}
}

func TestRetryDelayUsesFbcliBounds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		attempt int
		random  float64
		want    time.Duration
	}{
		{attempt: 0, random: 0, want: 375 * time.Millisecond},
		{attempt: 0, random: 1, want: 625 * time.Millisecond},
		{attempt: 4, random: 0, want: 6 * time.Second},
		{attempt: 10, random: 1, want: 10 * time.Second},
	}
	for _, test := range tests {
		if got := retryDelay(test.attempt, test.random); got != test.want {
			t.Fatalf("retryDelay(%d, %v) = %s, want %s", test.attempt, test.random, got, test.want)
		}
	}
}

func TestRetryInterceptorUsesExactCodesAndCount(t *testing.T) {
	t.Parallel()
	var attempts int
	var delays []time.Duration
	interceptor := retryUnaryInterceptor(5, func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}, func() float64 { return 0.5 })
	err := interceptor(context.Background(), v1.BMService_GetBM_FullMethodName, nil, nil, nil, func(context.Context, string, any, any, *grpc.ClientConn, ...grpc.CallOption) error {
		attempts++
		if attempts < 3 {
			return status.Error(codes.Unavailable, "temporary")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("interceptor error = %v", err)
	}
	if attempts != 3 || len(delays) != 2 {
		t.Fatalf("attempts=%d delays=%d, want 3 and 2", attempts, len(delays))
	}

	retryable := map[codes.Code]bool{
		codes.Unavailable:       true,
		codes.ResourceExhausted: true,
		codes.Internal:          true,
		codes.Unknown:           true,
	}
	for code := codes.OK; code <= codes.Unauthenticated; code++ {
		if got := isRetryable(code, false); got != retryable[code] {
			t.Fatalf("isRetryable(%s, false) = %t, want %t", code, got, retryable[code])
		}
	}
	if !isRetryable(codes.DeadlineExceeded, true) {
		t.Fatal("DeadlineExceeded must be retryable while polling")
	}

	attempts = 0
	err = interceptor(context.Background(), v1.BMService_GetBM_FullMethodName, nil, nil, nil, func(context.Context, string, any, any, *grpc.ClientConn, ...grpc.CallOption) error {
		attempts++
		return status.Error(codes.Unavailable, "temporary")
	})
	if status.Code(err) != codes.Unavailable || attempts != 6 {
		t.Fatalf("exhausted retry error=%v attempts=%d, want Unavailable after 6 attempts", err, attempts)
	}
}

func TestRetryInterceptorDoesNotRetryMutations(t *testing.T) {
	t.Parallel()
	methods := []string{
		v1.BMService_PowerOnBM_FullMethodName,
		v1.BMService_PowerOffBM_FullMethodName,
		v1.BMService_RebootBM_FullMethodName,
		v1.MaintenanceEventService_CreateMaintenanceEventForInstance_FullMethodName,
		v1.MaintenanceEventService_AckMaintenanceEvent_FullMethodName,
		v1.MaintenanceEventService_AckMaintenanceEventsForInstance_FullMethodName,
	}
	for _, method := range methods {
		method := method
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			var attempts int
			interceptor := retryUnaryInterceptor(5, func(context.Context, time.Duration) error {
				t.Fatal("mutation retry attempted to sleep")
				return nil
			}, func() float64 { return 0.5 })
			err := interceptor(
				context.Background(),
				method,
				nil,
				nil,
				nil,
				func(context.Context, string, any, any, *grpc.ClientConn, ...grpc.CallOption) error {
					attempts++
					return status.Error(codes.Unavailable, "response may have been lost")
				},
			)
			if status.Code(err) != codes.Unavailable {
				t.Fatalf("interceptor error = %v, want Unavailable", err)
			}
			if attempts != 1 {
				t.Fatalf("mutation attempts = %d, want 1", attempts)
			}
		})
	}
}

func TestAuthInterceptorReauthenticatesOnceAfterUnauthenticated(t *testing.T) {
	t.Parallel()
	service := &fakeTokenService{responses: []*v1.TokenResponse{
		{AccessToken: "access-1", RefreshToken: "refresh-1", ExpiresIn: 3600},
		{AccessToken: "access-2", RefreshToken: "refresh-2", ExpiresIn: 3600},
	}}
	manager := newTokenManager(service, "client", "secret", time.Now)
	interceptor := authUnaryInterceptor(manager)
	var calls int
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer caller-token")
	err := interceptor(ctx, v1.BMService_GetBM_FullMethodName, nil, nil, nil, func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		calls++
		outgoing, _ := metadata.FromOutgoingContext(ctx)
		want := "Bearer access-1"
		if calls == 2 {
			want = "Bearer access-2"
		}
		if got := outgoing.Get("authorization"); len(got) != 1 || got[0] != want {
			t.Fatalf("authorization metadata = %v, want %q", got, want)
		}
		if calls == 1 {
			return status.Error(codes.Unauthenticated, "expired")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("interceptor error = %v", err)
	}
	if calls != 2 || len(service.requests) != 2 {
		t.Fatalf("RPC calls=%d token calls=%d, want 2 and 2", calls, len(service.requests))
	}
}

func TestAuthInterceptorDoesNotRetryMutationsAfterUnauthenticated(t *testing.T) {
	t.Parallel()
	methods := []string{
		v1.BMService_PowerOnBM_FullMethodName,
		v1.BMService_PowerOffBM_FullMethodName,
		v1.BMService_RebootBM_FullMethodName,
		v1.MaintenanceEventService_CreateMaintenanceEventForInstance_FullMethodName,
		v1.MaintenanceEventService_AckMaintenanceEvent_FullMethodName,
		v1.MaintenanceEventService_AckMaintenanceEventsForInstance_FullMethodName,
	}
	for _, method := range methods {
		method := method
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			service := &fakeTokenService{responses: []*v1.TokenResponse{
				{AccessToken: "access-1", RefreshToken: "refresh-1", ExpiresIn: 3600},
				{AccessToken: "access-2", RefreshToken: "refresh-2", ExpiresIn: 3600},
			}}
			manager := newTokenManager(service, "client", "secret", time.Now)
			interceptor := authUnaryInterceptor(manager)

			var mutationCalls int
			err := interceptor(context.Background(), method, nil, nil, nil, func(context.Context, string, any, any, *grpc.ClientConn, ...grpc.CallOption) error {
				mutationCalls++
				return status.Error(codes.Unauthenticated, "expired")
			})
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("mutation error = %v, want Unauthenticated", err)
			}
			if mutationCalls != 1 || len(service.requests) != 1 {
				t.Fatalf("mutation calls=%d token calls=%d, want 1 and 1", mutationCalls, len(service.requests))
			}

			var readCalls int
			err = interceptor(context.Background(), v1.BMService_GetBM_FullMethodName, nil, nil, nil, func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
				readCalls++
				outgoing, _ := metadata.FromOutgoingContext(ctx)
				if got := outgoing.Get("authorization"); len(got) != 1 || got[0] != "Bearer access-2" {
					t.Fatalf("authorization metadata = %v, want refreshed token", got)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("read after rejected mutation error = %v", err)
			}
			if readCalls != 1 || len(service.requests) != 2 {
				t.Fatalf("read calls=%d token calls=%d, want 1 and 2", readCalls, len(service.requests))
			}
			if got := service.requests[1].GetGrantType(); got != "client_credentials" {
				t.Fatalf("token grant after invalidation = %q, want client_credentials", got)
			}
		})
	}
}
