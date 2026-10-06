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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

type fakeBundleReader struct {
	payload    scriptbundle.ScriptBundlePayload
	err        error
	calls      int
	tenantUUID uuid.UUID
}

func (f *fakeBundleReader) ReadBundlePayload(_ context.Context, id uuid.UUID) (scriptbundle.ScriptBundlePayload, int64, error) {
	f.calls++
	f.tenantUUID = id
	return f.payload, 7, f.err
}

func editHandler(t *testing.T, reader *fakeBundleReader, planner *fakeBundlePlanner, releaser *fakeBundleReleaseService, role string) (http.Handler, uuid.UUID) {
	t.Helper()
	id := uuid.New()
	resolver := &fakeTenantResolver{info: &tenant.TenantInfo{Tenant: &tenantstore.Tenant{UUID: id}, ParsedConfig: &tenant.ParsedConfig{RBAC: &tenant.RBACConfig{DefaultRole: role}}}}
	server := NewServer(slogt.New(t), resolver, planner, releaser, reader, authz.NewRBACAuthorizer())
	mux := http.NewServeMux()
	server.RegisterRoutes(router.WithRouteTags(mux))
	return mux, id
}

func editRequest(method, body string) *http.Request {
	r := httptest.NewRequest(method, "/api/v1/tenant/path-tenant/edit/bundle?tenant=other-tenant", strings.NewReader(body))
	r.Header.Set("Content-Type", MediaType)
	r.Header.Set("If-Match", GenerationETag(7))
	ctx := token.ContextWithClaims(r.Context(), &token.Claims{Subject: "editor"})
	// The ambient role must not override the role of the path-selected tenant.
	return r.WithContext(rbac.ContextWithRole(ctx, rbac.RoleAdmin))
}

func TestBundleEditorRoutesRegistered(t *testing.T) {
	payload := scriptbundle.ScriptBundlePayload{
		SchemaVersion: 1,
		Manifest: scriptbundle.ScriptBundleManifest{
			SchemaVersion: 1,
			Scripts:       scriptbundle.ScriptSelection{Root: "custom"},
			Compatibility: scriptbundle.ScriptBundleCompatibility{RequiredModules: []string{"workflows"}},
		},
		Files: []scriptbundle.ScriptBundleFile{{Path: "custom/example.star", Content: "value = 1\n"}},
	}
	reader := &fakeBundleReader{payload: payload}
	planner := &fakeBundlePlanner{plan: &scriptbundleplan.Plan{Valid: true, BaseGeneration: 7}}
	releaser := &fakeBundleReleaseService{deployment: scriptbundlerelease.Deployment{Outcome: scriptbundlerelease.OutcomeActivated, Generation: 8}}
	handler, id := editHandler(t, reader, planner, releaser, rbac.RoleMaintainer.Name)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, editRequest(http.MethodGet, ""))
	if response.Code != http.StatusOK || reader.tenantUUID != id || response.Header().Get("ETag") != GenerationETag(7) {
		t.Fatalf("GET status=%d reader=%+v body=%s", response.Code, reader, response.Body.String())
	}
	var got scriptbundle.ScriptBundlePayload
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || !reflect.DeepEqual(got, payload) {
		t.Fatalf("GET payload=%+v error=%v", got, err)
	}
	request := editRequest(http.MethodPut, response.Body.String())
	request.Header.Set("If-Match", response.Header().Get("ETag"))
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("ETag") != GenerationETag(8) {
		t.Fatalf("PUT status=%d body=%s", response.Code, response.Body.String())
	}
	if planner.exactCalls != 1 || planner.gotTarget.TenantUUID != id || planner.gotTarget.TenantID != "path-tenant" || !reflect.DeepEqual(planner.gotPayload, payload) {
		t.Fatalf("wrong planned bundle or tenant: %+v", planner)
	}
	if releaser.editCalls != 1 || releaser.gotTenantUUID != id || releaser.gotGeneration != 7 || !reflect.DeepEqual(releaser.gotPayload, payload) || releaser.gotActor.Subject == "" {
		t.Fatalf("wrong deployment: %+v", releaser)
	}
}

func TestBundleEditorHTTPScopes(t *testing.T) {
	for _, tc := range []struct {
		role, method     string
		removal, allowed bool
	}{
		{rbac.RoleViewer.Name, http.MethodGet, false, true},
		{rbac.RoleViewer.Name, http.MethodPut, false, false},
		{rbac.RoleScriptUploader.Name, http.MethodPut, false, true},
		{rbac.RoleScriptUploader.Name, http.MethodPut, true, false},
		{rbac.RoleMaintainer.Name, http.MethodPut, true, true},
	} {
		t.Run(tc.role+tc.method+map[bool]string{true: "-remove", false: "-keep"}[tc.removal], func(t *testing.T) {
			reader := &fakeBundleReader{}
			planner := &fakeBundlePlanner{plan: &scriptbundleplan.Plan{Valid: true, BaseGeneration: 7}}
			if tc.removal {
				planner.plan.Remove = []string{"removed.star"}
			}
			releaser := &fakeBundleReleaseService{}
			handler, _ := editHandler(t, reader, planner, releaser, tc.role)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, editRequest(tc.method, `{}`))
			want := http.StatusForbidden
			if tc.allowed {
				want = http.StatusOK
			}
			if response.Code != want || (!tc.allowed && releaser.deployCalls != 0) {
				t.Fatalf("status=%d deploys=%d body=%s", response.Code, releaser.deployCalls, response.Body.String())
			}
		})
	}
	reader := &fakeBundleReader{}
	handler, _ := editHandler(t, reader, nil, nil, rbac.RoleMaintainer.Name)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/tenant/path-tenant/edit/bundle", nil))
	if response.Code != http.StatusUnauthorized || reader.calls != 0 {
		t.Fatalf("anonymous status=%d reads=%d", response.Code, reader.calls)
	}
}

func TestBundleEditorRejectsInvalidRequests(t *testing.T) {
	for _, tc := range []struct {
		name, body, etag       string
		planErr, deployErr     error
		stalePlan, invalidPlan bool
		status                 int
		code                   ErrorCode
	}{
		{name: "missing generation", body: `{}`, status: 428, code: ErrorCodePreconditionRequired},
		{name: "bad generation", body: `{}`, etag: "7", status: 400, code: ErrorCodeInvalidIfMatch},
		{name: "source cannot be supplied", body: `{"source":1}`, etag: GenerationETag(7), status: 400, code: ErrorCodeInvalidJSON},
		{name: "trailing JSON", body: `{} {}`, etag: GenerationETag(7), status: 400, code: ErrorCodeInvalidJSON},
		{name: "malformed JSON", body: `{`, etag: GenerationETag(7), status: 400, code: ErrorCodeInvalidJSON},
		{name: "invalid bundle", body: `{}`, etag: GenerationETag(7), planErr: scriptbundleplan.ErrInvalidBundle, status: 422, code: ErrorCodeInvalidBundle},
		{name: "invalid metadata", body: `{}`, etag: GenerationETag(7), invalidPlan: true, status: 422, code: ErrorCodeInvalidBundle},
		{name: "stale plan", body: `{}`, etag: GenerationETag(7), stalePlan: true, status: 412, code: ErrorCodeStaleGeneration},
		{name: "activation race", body: `{}`, etag: GenerationETag(7), deployErr: scriptbundlerelease.ErrStaleGeneration, status: 412, code: ErrorCodeStaleGeneration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			planner := &fakeBundlePlanner{plan: &scriptbundleplan.Plan{Valid: !tc.invalidPlan, BaseGeneration: 7, Diagnostics: []scriptbundleplan.Diagnostic{{Code: "script_validation_failed", Message: "invalid dependency"}}}, err: tc.planErr}
			if tc.stalePlan {
				planner.plan.BaseGeneration++
			}
			releaser := &fakeBundleReleaseService{err: tc.deployErr}
			handler, _ := editHandler(t, nil, planner, releaser, rbac.RoleMaintainer.Name)
			request := editRequest(http.MethodPut, tc.body)
			request.Header.Del("If-Match")
			if tc.etag != "" {
				request.Header.Set("If-Match", tc.etag)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			var envelope errorEnvelope
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if response.Code != tc.status || envelope.Error.Code != tc.code {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if tc.deployErr == nil && releaser.deployCalls != 0 {
				t.Fatal("rejected request reached activation")
			}
			if tc.invalidPlan && !strings.Contains(envelope.Error.Message, "invalid dependency") {
				t.Fatal("lost plan diagnostic")
			}
		})
	}
}
