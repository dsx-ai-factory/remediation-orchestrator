// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package pgxstore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleapi"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

func TestBundleHTTPInitializesExistingTenant(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	tenantID := "bundle-initialization-test"
	insertTestTenant(t, db, tenantUUID)
	setActiveTestConfig(t, db, tenantUUID, "")
	tenantCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())

	stable, err := db.AddNewScript(tenantCtx, "desired.star", "value = 1\n", "legacy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.AddNewScript(tenantCtx, "desired.star", "value = 2\n", "legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.AddNewScript(tenantCtx, "server-only.star", "value = 3\n", "legacy"); err != nil {
		t.Fatal(err)
	}
	archived, err := db.AddNewScript(tenantCtx, "archived.star", "value = 9\n", "legacy")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.UpdateVersionTrafficPercentage(tenantCtx, archived.ID, store.ScriptVersionDesignationLatest, 100, "operator"); err != nil {
		t.Fatal(err)
	}
	if err = db.ArchiveScriptsByName(tenantCtx, "archived.star", "operator"); err != nil {
		t.Fatal(err)
	}
	otherTenant := uuid.New()
	insertTestTenant(t, db, otherTenant)
	otherCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), otherTenant.String())
	if _, err = db.AddNewScript(otherCtx, "other-tenant.star", "value = 10\n", "legacy"); err != nil {
		t.Fatal(err)
	}
	if err = db.UpdateVersionTrafficPercentage(
		tenantCtx,
		stable.ID,
		store.ScriptVersionDesignationStable,
		80,
		"operator",
	); err != nil {
		t.Fatal(err)
	}

	runtimeBuilder := func(context.Context, uuid.UUID, string) (*scriptrt.Runtime, error) {
		return scriptrt.NewRuntime(slogt.New(t)), nil
	}
	server := scriptbundleapi.NewServer(
		slogt.New(t),
		bundleIntegrationTenantResolver{tenantID: tenantID, tenantUUID: tenantUUID},
		scriptbundleplan.New(db, runtimeBuilder),
		scriptbundlerelease.New(db, runtimeBuilder),
		db,
		authz.NewAllowAllAuthorizer(),
	)
	mux := http.NewServeMux()
	server.RegisterRoutes(router.WithRouteTags(mux))

	payload := scriptbundle.ScriptBundlePayload{
		SchemaVersion: scriptbundle.PayloadSchemaVersion,
		Manifest: scriptbundle.ScriptBundleManifest{
			SchemaVersion: scriptbundle.ManifestSchemaVersion,
			Scripts:       scriptbundle.ScriptSelection{Root: "scripts"},
		},
		Files: []scriptbundle.ScriptBundleFile{{
			Path:    "scripts/desired.star",
			Content: "value = 4\n",
		}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	planRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/tenant/"+tenantID+"/bundle/plan",
		bytes.NewReader(body),
	)
	planRequest.Header.Set("Content-Type", scriptbundleapi.MediaType)
	planResponse := httptest.NewRecorder()
	mux.ServeHTTP(planResponse, planRequest)
	if planResponse.Code != http.StatusOK {
		t.Fatalf("plan status = %d, body = %s", planResponse.Code, planResponse.Body.String())
	}
	var plan scriptbundleplan.Plan
	if err = json.Unmarshal(planResponse.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if !plan.Valid || len(plan.Remove) != 0 {
		t.Fatalf("plan = %+v", plan)
	}

	deployRequest := httptest.NewRequest(
		http.MethodPut,
		"/api/v1/tenant/"+tenantID+"/bundle",
		bytes.NewReader(body),
	)
	deployRequest.Header.Set("Content-Type", scriptbundleapi.MediaType)
	deployRequest.Header.Set("If-Match", scriptbundleapi.GenerationETag(plan.BaseGeneration))
	deployResponse := httptest.NewRecorder()
	mux.ServeHTTP(deployResponse, deployRequest)
	if deployResponse.Code != http.StatusOK {
		t.Fatalf("deploy status = %d, body = %s", deployResponse.Code, deployResponse.Body.String())
	}
	var deployment scriptbundleapi.DeploymentResponse
	if err = json.Unmarshal(deployResponse.Body.Bytes(), &deployment); err != nil {
		t.Fatal(err)
	}
	if deployment.Outcome != scriptbundlerelease.OutcomeActivated ||
		deployment.Generation != plan.BaseGeneration+1 {
		t.Fatalf("deployment = %+v", deployment)
	}

	snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Generation != deployment.Generation {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	names, err := db.GetAllScriptNames(tenantCtx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"desired.star", "server-only.star"}) {
		t.Fatalf("visible scripts = %v", names)
	}
	latest, err := db.GetLatestVersionOfScript(tenantCtx, "desired.star")
	if err != nil {
		t.Fatal(err)
	}
	assertTrafficPolicy(t, db, tenantUUID, "desired.star", stable.ID, 80, latest.ID, 20)
	retained, err := db.GetLatestVersionOfScript(tenantCtx, "server-only.star")
	if err != nil || retained.Contents != "value = 3\n" {
		t.Fatalf("retained script = %+v, error = %v", retained, err)
	}
	var storedDigest string
	if err = db.Pool().QueryRow(t.Context(), `
		SELECT encode(release.bundle_digest, 'hex') FROM tenants tenant
		JOIN script_releases release ON release.id = tenant.active_script_release_id
		WHERE tenant.uuid = @tenant_uuid`, pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&storedDigest); err != nil || storedDigest != plan.ReleaseIdentity.BundleDigest.String() {
		t.Fatalf("stored digest = %s, plan = %s, error = %v", storedDigest, plan.ReleaseIdentity.BundleDigest, err)
	}

	// A later upload is still additive after the first release.
	payload.Files = []scriptbundle.ScriptBundleFile{{Path: "scripts/new.star", Content: "value = 5\n"}}
	body, err = json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	planRequest = httptest.NewRequest(http.MethodPost, "/api/v1/tenant/"+tenantID+"/bundle/plan", bytes.NewReader(body))
	planRequest.Header.Set("Content-Type", scriptbundleapi.MediaType)
	planResponse = httptest.NewRecorder()
	mux.ServeHTTP(planResponse, planRequest)
	plan = scriptbundleplan.Plan{}
	if err = json.Unmarshal(planResponse.Body.Bytes(), &plan); err != nil || planResponse.Code != http.StatusOK ||
		!plan.Valid || len(plan.Remove) != 0 {
		t.Fatalf("managed plan = %+v, status = %d, error = %v", plan, planResponse.Code, err)
	}
	for _, wantOutcome := range []scriptbundlerelease.Outcome{scriptbundlerelease.OutcomeActivated, scriptbundlerelease.OutcomeAlreadyActive} {
		deployRequest = httptest.NewRequest(http.MethodPut, "/api/v1/tenant/"+tenantID+"/bundle", bytes.NewReader(body))
		deployRequest.Header.Set("Content-Type", scriptbundleapi.MediaType)
		deployRequest.Header.Set("If-Match", scriptbundleapi.GenerationETag(plan.BaseGeneration))
		deployResponse = httptest.NewRecorder()
		mux.ServeHTTP(deployResponse, deployRequest)
		if err = json.Unmarshal(deployResponse.Body.Bytes(), &deployment); err != nil || deployResponse.Code != http.StatusOK || deployment.Outcome != wantOutcome {
			t.Fatalf("managed deploy = %+v, status = %d, error = %v", deployment, deployResponse.Code, err)
		}
	}
	names, err = db.GetAllScriptNames(tenantCtx)
	if err != nil || !slices.Equal(names, []string{"desired.star", "new.star", "server-only.star"}) {
		t.Fatalf("managed visible scripts = %v, error = %v", names, err)
	}
}

func TestBundleHTTPInitializesEmptyTenant(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	setActiveTestConfig(t, db, tenantUUID, "")
	handler, _ := newEditHandler(t, db, tenantUUID)
	payload := scriptbundle.ScriptBundlePayload{
		SchemaVersion: scriptbundle.PayloadSchemaVersion,
		Manifest: scriptbundle.ScriptBundleManifest{
			SchemaVersion: scriptbundle.ManifestSchemaVersion,
			Scripts:       scriptbundle.ScriptSelection{Root: "scripts"},
		},
		Files: []scriptbundle.ScriptBundleFile{
			{Path: "scripts/library.star", Content: "value = 1\n"},
			{Path: "scripts/main.star", Content: "load(\"library.star\", \"value\")\nresult = value\n"},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tenant/edit-test/bundle/plan", bytes.NewReader(body))
	request.Header.Set("Content-Type", scriptbundleapi.MediaType)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var plan scriptbundleplan.Plan
	if err = json.Unmarshal(response.Body.Bytes(), &plan); err != nil || response.Code != http.StatusOK || !plan.Valid || len(plan.Create) != 2 {
		t.Fatalf("first plan = %+v, status = %d, error = %v", plan, response.Code, err)
	}
	request = httptest.NewRequest(http.MethodPut, "/api/v1/tenant/edit-test/bundle", bytes.NewReader(body))
	request.Header.Set("Content-Type", scriptbundleapi.MediaType)
	request.Header.Set("If-Match", scriptbundleapi.GenerationETag(plan.BaseGeneration))
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var deployment scriptbundleapi.DeploymentResponse
	if err = json.Unmarshal(response.Body.Bytes(), &deployment); err != nil || response.Code != http.StatusOK || deployment.Outcome != scriptbundlerelease.OutcomeActivated || deployment.Generation != plan.BaseGeneration+1 {
		t.Fatalf("first deployment = %+v, status = %d, error = %v, body = %s", deployment, response.Code, err, response.Body.String())
	}
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	main, err := db.GetLatestVersionOfScript(ctx, "main.star")
	if err != nil {
		t.Fatal(err)
	}
	library, err := db.GetLatestVersionOfScript(ctx, "library.star")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := db.GetScriptDependencies(ctx, main.ID)
	if err != nil || len(edges) != 1 || edges[0].DependencyScriptID != library.ID {
		t.Fatalf("first release dependency pins = %+v, error = %v", edges, err)
	}
	assertRowCount(t, db, `SELECT count(*) FROM scripts script JOIN tenants tenant
		ON script.script_release_id = tenant.active_script_release_id
		WHERE tenant.uuid = @tenant_uuid`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 2)
}

type bundleIntegrationTenantResolver struct {
	tenantID   string
	tenantUUID uuid.UUID
}

func (r bundleIntegrationTenantResolver) ResolveTenant(
	_ context.Context,
	tenantID string,
) (*tenant.TenantInfo, error) {
	if tenantID != r.tenantID {
		return nil, tenantstore.ErrTenantNotFound
	}
	return &tenant.TenantInfo{Tenant: &tenantstore.Tenant{
		UUID: r.tenantUUID,
		ID:   &r.tenantID,
	}}, nil
}
