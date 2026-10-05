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
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

type fakeTenantResolver struct {
	info *tenant.TenantInfo
	err  error
	got  string
}

func (f *fakeTenantResolver) ResolveTenant(_ context.Context, tenantID string) (*tenant.TenantInfo, error) {
	f.got = tenantID
	return f.info, f.err
}

type fakeBundlePlanner struct {
	plan       *scriptbundleplan.Plan
	err        error
	gotTarget  scriptbundleplan.Target
	gotPayload scriptbundle.ScriptBundlePayload
	exactCalls int
}

func (f *fakeBundlePlanner) Plan(_ context.Context, target scriptbundleplan.Target, payload scriptbundle.ScriptBundlePayload) (*scriptbundleplan.Plan, error) {
	f.gotTarget, f.gotPayload = target, payload
	f.exactCalls++
	return f.plan, f.err
}

func (f *fakeBundlePlanner) PlanUpload(
	_ context.Context,
	target scriptbundleplan.Target,
	_ scriptbundle.ScriptBundlePayload,
) (*scriptbundleplan.Plan, error) {
	f.gotTarget = target
	return f.plan, f.err
}

func TestPlanServerReturnsPlanForPathTenantID(t *testing.T) {
	tenantUUID := uuid.New()
	tenantID := uuid.NewString()
	resolver := &fakeTenantResolver{info: &tenant.TenantInfo{
		Tenant: &tenantstore.Tenant{UUID: tenantUUID},
	}}
	planner := &fakeBundlePlanner{plan: &scriptbundleplan.Plan{
		Valid:          true,
		TenantID:       tenantID,
		BaseGeneration: 7,
		Create:         []string{"new.star"},
		Update:         []string{},
		Unchanged:      []string{},
		Remove:         []string{},
		Diagnostics:    []scriptbundleplan.Diagnostic{},
	}}
	handler := newPlanTestHandler(t, resolver, planner)
	payload := scriptbundle.ScriptBundlePayload{
		SchemaVersion: scriptbundle.PayloadSchemaVersion,
		Manifest: scriptbundle.ScriptBundleManifest{
			SchemaVersion: scriptbundle.ManifestSchemaVersion,
			Scripts:       scriptbundle.ScriptSelection{Root: "scripts"},
		},
		Files: []scriptbundle.ScriptBundleFile{{Path: "scripts/new.star", Content: "x = 1\n"}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/tenant/"+tenantID+"/bundle/plan",
		bytes.NewReader(body),
	)
	request.Header.Set("Content-Type", MediaType)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if response.Header().Get("ETag") != GenerationETag(7) {
		t.Fatalf("ETag = %q", response.Header().Get("ETag"))
	}
	if planner.gotTarget.TenantUUID != tenantUUID || planner.gotTarget.TenantID != tenantID {
		t.Fatalf("planner target = %+v", planner.gotTarget)
	}
	if resolver.got != tenantID {
		t.Fatalf("tenant lookup = %q, want %q", resolver.got, tenantID)
	}
}

func TestPlanServerBindsPathTenant(t *testing.T) {
	pathTenantUUID := uuid.New()
	ambientTenantUUID := uuid.New()
	resolver := &fakeTenantResolver{info: &tenant.TenantInfo{
		Tenant: &tenantstore.Tenant{UUID: pathTenantUUID},
	}}
	planner := &fakeBundlePlanner{plan: &scriptbundleplan.Plan{
		Valid:       true,
		TenantID:    "path-tenant",
		Create:      []string{},
		Update:      []string{},
		Unchanged:   []string{},
		Remove:      []string{},
		Diagnostics: []scriptbundleplan.Diagnostic{},
	}}
	handler := newPlanTestHandler(t, resolver, planner)
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/tenant/path-tenant/bundle/plan",
		bytes.NewBufferString(`{"schema_version":1,"manifest":{"schema_version":1,"scripts":{"root":"scripts"}},"files":[]}`),
	)
	request.Header.Set("Content-Type", MediaType)
	ctx := tenant.NewContext(request.Context(), &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{ambientTenantUUID},
		TenantInfos: map[uuid.UUID]*tenant.TenantInfo{
			ambientTenantUUID: {Tenant: &tenantstore.Tenant{UUID: ambientTenantUUID}},
		},
	})
	request = request.WithContext(ctx)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if planner.gotTarget.TenantUUID != pathTenantUUID || planner.gotTarget.TenantID != "path-tenant" {
		t.Fatalf("planner target = %+v", planner.gotTarget)
	}
}

func TestPlanServerErrors(t *testing.T) {
	tests := []struct {
		name       string
		resolver   *fakeTenantResolver
		planner    *fakeBundlePlanner
		wantStatus int
		wantCode   ErrorCode
	}{
		{
			name:       "tenant not found",
			resolver:   &fakeTenantResolver{err: tenantstore.ErrTenantNotFound},
			planner:    &fakeBundlePlanner{},
			wantStatus: http.StatusNotFound,
			wantCode:   ErrorCodeTenantNotFound,
		},
		{
			name: "tenant deleted during planning",
			resolver: &fakeTenantResolver{info: &tenant.TenantInfo{
				Tenant: &tenantstore.Tenant{UUID: uuid.New()},
			}},
			planner: &fakeBundlePlanner{
				err: fmt.Errorf("read tenant script state: %w", tenantstore.ErrTenantNotFound),
			},
			wantStatus: http.StatusNotFound,
			wantCode:   ErrorCodeTenantNotFound,
		},
		{
			name: "invalid bundle",
			resolver: &fakeTenantResolver{info: &tenant.TenantInfo{
				Tenant: &tenantstore.Tenant{UUID: uuid.New()},
			}},
			planner: &fakeBundlePlanner{
				err: fmt.Errorf("%w: bad manifest", scriptbundleplan.ErrInvalidBundle),
			},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   ErrorCodeInvalidBundle,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := newPlanTestHandler(t, tt.resolver, tt.planner)
			request := httptest.NewRequest(
				http.MethodPost,
				"/api/v1/tenant/example/bundle/plan",
				bytes.NewBufferString(`{"schema_version":1,"manifest":{"schema_version":1,"scripts":{"root":"scripts"}},"files":[]}`),
			)
			request.Header.Set("Content-Type", MediaType)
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

func TestPlanServerStopsOnRequestContextError(t *testing.T) {
	for name, test := range map[string]struct {
		plannerErr error
		wantStatus int
		wantBody   bool
	}{
		"canceled": {plannerErr: context.Canceled, wantStatus: http.StatusOK},
		"deadline": {
			plannerErr: context.DeadlineExceeded,
			wantStatus: http.StatusGatewayTimeout,
			wantBody:   true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			handler := newPlanTestHandler(t, &fakeTenantResolver{info: &tenant.TenantInfo{
				Tenant: &tenantstore.Tenant{UUID: uuid.New()},
			}}, &fakeBundlePlanner{err: test.plannerErr})
			request := httptest.NewRequest(
				http.MethodPost,
				"/api/v1/tenant/example/bundle/plan",
				bytes.NewBufferString(`{"schema_version":1,"manifest":{"schema_version":1,"scripts":{"root":"scripts"}},"files":[]}`),
			)
			request.Header.Set("Content-Type", MediaType)
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, test.wantStatus)
			}
			if (response.Body.Len() > 0) != test.wantBody {
				t.Fatalf("body = %q, want body = %t", response.Body.String(), test.wantBody)
			}
		})
	}
}

func TestPlanServerAuthenticatesBeforeTenantLookup(t *testing.T) {
	resolver := &fakeTenantResolver{info: &tenant.TenantInfo{
		Tenant: &tenantstore.Tenant{UUID: uuid.New()},
	}}
	handler := newPlanTestHandlerWithAuthorizer(
		t,
		resolver,
		&fakeBundlePlanner{},
		authz.NewRBACAuthorizer(),
	)
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/tenant/secret/bundle/plan",
		bytes.NewBufferString(`{"schema_version":1}`),
	)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
	if resolver.got != "" {
		t.Fatalf("tenant lookup = %q, want none", resolver.got)
	}
}

func TestPlanServerAllowsMappedScriptUploader(t *testing.T) {
	resolver := &fakeTenantResolver{info: &tenant.TenantInfo{
		Tenant: &tenantstore.Tenant{UUID: uuid.New()},
		ParsedConfig: &tenant.ParsedConfig{RBAC: &tenant.RBACConfig{
			DefaultRole: rbac.RoleNoAccess.Name,
			ClientMappings: []tenant.ClientMapping{
				{ClientID: "script-manager", Role: rbac.RoleScriptUploader.Name},
			},
		}},
	}}
	handler := newPlanTestHandlerWithAuthorizer(
		t,
		resolver,
		&fakeBundlePlanner{plan: &scriptbundleplan.Plan{
			Valid:       true,
			Create:      []string{},
			Update:      []string{},
			Unchanged:   []string{},
			Remove:      []string{},
			Diagnostics: []scriptbundleplan.Diagnostic{},
		}},
		authz.NewRBACAuthorizer(),
	)
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/tenant/edge/bundle/plan",
		bytes.NewBufferString(`{"schema_version":1,"manifest":{"schema_version":1,"scripts":{"root":"scripts"}},"files":[]}`),
	)
	request = request.WithContext(token.ContextWithClaims(
		request.Context(),
		&token.Claims{AuthorizedParty: "script-manager"},
	))
	request.Header.Set("Content-Type", MediaType)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func newPlanTestHandler(
	t *testing.T,
	resolver TenantResolver,
	planner BundlePlanner,
) http.Handler {
	return newPlanTestHandlerWithAuthorizer(t, resolver, planner, nil)
}

func newPlanTestHandlerWithAuthorizer(
	t *testing.T,
	resolver TenantResolver,
	planner BundlePlanner,
	authorizer authz.Authorizer,
) http.Handler {
	t.Helper()
	server := NewServer(
		slogt.New(t),
		resolver,
		planner,
		nil,
		nil,
		authorizer,
	)
	mux := http.NewServeMux()
	server.RegisterRoutes(router.WithRouteTags(mux))
	return mux
}
