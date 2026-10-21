// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
)

type fakeBundleReleaseService struct {
	deployment    scriptbundlerelease.Deployment
	err           error
	gotTenantUUID uuid.UUID
	gotGeneration int64
	gotActor      scriptbundlerelease.Actor
	deployCalls   int
	gotPayload    scriptbundle.ScriptBundlePayload
	editCalls     int
}

func (f *fakeBundleReleaseService) DeployEdit(ctx context.Context, tenantUUID uuid.UUID, payload scriptbundle.ScriptBundlePayload, generation int64, actor scriptbundlerelease.Actor) (scriptbundlerelease.Deployment, error) {
	f.editCalls++
	f.gotPayload = payload
	return f.Deploy(ctx, tenantUUID, payload, generation, actor)
}

func (f *fakeBundleReleaseService) Deploy(
	_ context.Context,
	tenantUUID uuid.UUID,
	_ scriptbundle.ScriptBundlePayload,
	baseGeneration int64,
	actor scriptbundlerelease.Actor,
) (scriptbundlerelease.Deployment, error) {
	f.deployCalls++
	f.gotTenantUUID = tenantUUID
	f.gotGeneration = baseGeneration
	f.gotActor = actor
	return f.deployment, f.err
}

func TestBundleServerDeploysWithPlannedGeneration(t *testing.T) {
	tenantUUID := uuid.New()
	service := &fakeBundleReleaseService{deployment: scriptbundlerelease.Deployment{
		Outcome:    scriptbundlerelease.OutcomeActivated,
		Generation: 8,
	}}
	handler := newReleaseTestHandler(t, tenantUUID, service)
	request := httptest.NewRequest(
		http.MethodPut,
		"/api/v1/tenant/edge/bundle",
		bytes.NewBufferString(`{"schema_version":1,"manifest":{"schema_version":1,"scripts":{"root":"scripts"}},"files":[]}`),
	)
	request.Header.Set("Content-Type", MediaType)
	request.Header.Set("If-Match", GenerationETag(7))
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if response.Header().Get("ETag") != GenerationETag(8) {
		t.Fatalf("ETag = %q", response.Header().Get("ETag"))
	}
	if service.gotTenantUUID != tenantUUID || service.gotGeneration != 7 {
		t.Fatalf("deploy target = %s at %d", service.gotTenantUUID, service.gotGeneration)
	}
	if service.gotActor.Issuer != previewActorIssuer || service.gotActor.Subject == "" {
		t.Fatalf("actor = %+v", service.gotActor)
	}
	var got DeploymentResponse
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.TenantID != "edge" || got.Outcome != scriptbundlerelease.OutcomeActivated || got.Generation != 8 {
		t.Fatalf("response = %+v", got)
	}
}

func TestBundleServerReportsDeploymentErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		ifMatch    string
		wantStatus int
		wantCode   ErrorCode
	}{
		{
			name:       "missing generation",
			wantStatus: http.StatusPreconditionRequired,
			wantCode:   ErrorCodePreconditionRequired,
		},
		{
			name:       "stale generation",
			err:        scriptbundlerelease.ErrStaleGeneration,
			ifMatch:    GenerationETag(1),
			wantStatus: http.StatusPreconditionFailed,
			wantCode:   ErrorCodeStaleGeneration,
		},
		{
			name:       "traffic policy conflict",
			err:        store.ErrTrafficPolicyConflict,
			ifMatch:    GenerationETag(1),
			wantStatus: http.StatusConflict,
			wantCode:   ErrorCodeTrafficPolicyConflict,
		},
		{
			name:       "deadline exceeded",
			err:        context.DeadlineExceeded,
			ifMatch:    GenerationETag(1),
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   ErrorCodeRequestTimeout,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeBundleReleaseService{err: tt.err}
			handler := newReleaseTestHandler(t, uuid.New(), service)
			request := httptest.NewRequest(
				http.MethodPut,
				"/api/v1/tenant/edge/bundle",
				strings.NewReader(`{"schema_version":1,"manifest":{"schema_version":1,"scripts":{"root":"scripts"}},"files":[]}`),
			)
			request.Header.Set("Content-Type", MediaType)
			if tt.ifMatch != "" {
				request.Header.Set("If-Match", tt.ifMatch)
			}
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			var envelope struct {
				Error APIError `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Error.Code != tt.wantCode {
				t.Fatalf("code = %q, want %q", envelope.Error.Code, tt.wantCode)
			}
		})
	}
}

func TestBundleServerUsesPathTenantRole(t *testing.T) {
	pathTenantUUID := uuid.New()
	payload := `{"schema_version":1,"manifest":{"schema_version":1,"scripts":{"root":"scripts"}},"files":[]}`

	t.Run("viewer cannot deploy despite ambient admin role", func(t *testing.T) {
		service := &fakeBundleReleaseService{}
		handler := newReleaseTestHandlerWithAuthorizer(t, &tenant.TenantInfo{
			Tenant: &tenantstore.Tenant{UUID: pathTenantUUID},
			ParsedConfig: &tenant.ParsedConfig{RBAC: &tenant.RBACConfig{
				DefaultRole: rbac.RoleViewer.Name,
			}},
		}, service, authz.NewRBACAuthorizer())

		deployRequest := authorizedBundleRequest(
			t,
			http.MethodPut,
			"/api/v1/tenant/edge/bundle",
			strings.NewReader(payload),
		)
		deployRequest.Header.Set("Content-Type", MediaType)
		deployRequest.Header.Set("If-Match", GenerationETag(3))
		deployResponse := httptest.NewRecorder()
		handler.ServeHTTP(deployResponse, deployRequest)
		if deployResponse.Code != http.StatusForbidden {
			t.Fatalf("deploy response = %d, body = %s", deployResponse.Code, deployResponse.Body.String())
		}
		if service.deployCalls != 0 {
			t.Fatalf("deploy calls = %d, want 0", service.deployCalls)
		}
	})

	t.Run("mapped script uploader can deploy", func(t *testing.T) {
		service := &fakeBundleReleaseService{deployment: scriptbundlerelease.Deployment{
			Outcome:    scriptbundlerelease.OutcomeActivated,
			Generation: 4,
		}}
		handler := newReleaseTestHandlerWithAuthorizer(t, &tenant.TenantInfo{
			Tenant: &tenantstore.Tenant{UUID: pathTenantUUID},
			ParsedConfig: &tenant.ParsedConfig{RBAC: &tenant.RBACConfig{
				DefaultRole: rbac.RoleNoAccess.Name,
				ClientMappings: []tenant.ClientMapping{
					{ClientID: "script-manager", Role: rbac.RoleScriptUploader.Name},
				},
			}},
		}, service, authz.NewRBACAuthorizer())
		request := httptest.NewRequest(
			http.MethodPut,
			"/api/v1/tenant/edge/bundle",
			strings.NewReader(payload),
		)
		ctx := token.ContextWithClaims(request.Context(), &token.Claims{AuthorizedParty: "script-manager"})
		ctx = rbac.ContextWithRole(ctx, rbac.RoleViewer)
		request = request.WithContext(ctx)
		request.Header.Set("Content-Type", MediaType)
		request.Header.Set("If-Match", GenerationETag(3))
		response := httptest.NewRecorder()

		handler.ServeHTTP(response, request)

		if response.Code != http.StatusOK {
			t.Fatalf("response = %d, body = %s", response.Code, response.Body.String())
		}
		if service.deployCalls != 1 {
			t.Fatalf("deploy calls = %d, want 1", service.deployCalls)
		}
	})
}

func TestBundleDeployRequiresScriptDeleteWhenUploadsRemoveScripts(t *testing.T) {
	payload := `{"schema_version":1,"manifest":{"schema_version":1,"scripts":{"root":"scripts"}},"files":[]}`
	for _, tc := range []struct {
		name          string
		removeOmitted bool
		deniedScope   string
		wantStatus    int
		wantDeploys   int
	}{
		{name: "tenant keeps omitted scripts", deniedScope: rbac.ScopeScriptDelete, wantStatus: http.StatusOK, wantDeploys: 1},
		{name: "caller lacks script:delete", removeOmitted: true, deniedScope: rbac.ScopeScriptDelete, wantStatus: http.StatusForbidden},
		{name: "caller has script:delete", removeOmitted: true, wantStatus: http.StatusOK, wantDeploys: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &fakeBundleReleaseService{}
			handler := newReleaseTestHandlerWithAuthorizer(t, &tenant.TenantInfo{
				Tenant:       &tenantstore.Tenant{UUID: uuid.New()},
				ParsedConfig: &tenant.ParsedConfig{UploadsRemoveOmittedScripts: tc.removeOmitted},
			}, service, denyScopeAuthorizer{scope: tc.deniedScope})
			request := authorizedBundleRequest(t, http.MethodPut, "/api/v1/tenant/edge/bundle", strings.NewReader(payload))
			request.Header.Set("Content-Type", MediaType)
			request.Header.Set("If-Match", GenerationETag(3))
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			if response.Code != tc.wantStatus || service.deployCalls != tc.wantDeploys {
				t.Fatalf("status = %d, deploy calls = %d, body = %s", response.Code, service.deployCalls, response.Body.String())
			}
		})
	}
}

type denyScopeAuthorizer struct {
	scope string
}

func (a denyScopeAuthorizer) Authorize(_ context.Context, scope string) error {
	if scope == a.scope {
		return &authz.ForbiddenError{Scope: scope}
	}
	return nil
}

func (denyScopeAuthorizer) IsEnforced() bool {
	return true
}

func authorizedBundleRequest(t *testing.T, method, target string, body io.Reader) *http.Request {
	t.Helper()
	request := httptest.NewRequest(method, target, body)
	ctx := token.ContextWithClaims(request.Context(), &token.Claims{Email: "reader@example.com"})
	ctx = rbac.ContextWithRole(ctx, rbac.RoleAdmin)
	return request.WithContext(ctx)
}

func newReleaseTestHandler(
	t *testing.T,
	tenantUUID uuid.UUID,
	service BundleReleaseService,
) http.Handler {
	return newReleaseTestHandlerWithAuthorizer(t, &tenant.TenantInfo{
		Tenant: &tenantstore.Tenant{UUID: tenantUUID},
	}, service, nil)
}

func newReleaseTestHandlerWithAuthorizer(
	t *testing.T,
	tenantInfo *tenant.TenantInfo,
	service BundleReleaseService,
	authorizer authz.Authorizer,
) http.Handler {
	t.Helper()
	server := NewServer(
		slogt.New(t),
		&fakeTenantResolver{info: tenantInfo},
		nil,
		service,
		nil,
		authorizer,
	)
	mux := http.NewServeMux()
	server.RegisterRoutes(router.WithRouteTags(mux))
	return mux
}
