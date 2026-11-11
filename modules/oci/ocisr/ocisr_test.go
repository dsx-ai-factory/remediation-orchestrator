// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ocisr

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/oracle/oci-go-sdk/v65/cims"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci"
	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type fakeIncidentClient struct {
	createRequest cims.CreateIncidentRequest
	createResult  cims.CreateIncidentResponse
	createErr     error
	createCalls   int
	listFn        func(cims.ListIncidentsRequest) (cims.ListIncidentsResponse, error)
}

func (c *fakeIncidentClient) CreateIncident(ctx context.Context, request cims.CreateIncidentRequest) (cims.CreateIncidentResponse, error) {
	c.createCalls++
	c.createRequest = request
	return c.createResult, c.createErr
}

func (c *fakeIncidentClient) UpdateIncident(ctx context.Context, request cims.UpdateIncidentRequest) (cims.UpdateIncidentResponse, error) {
	return cims.UpdateIncidentResponse{}, nil
}

func (c *fakeIncidentClient) ListIncidents(ctx context.Context, request cims.ListIncidentsRequest) (cims.ListIncidentsResponse, error) {
	if c.listFn != nil {
		return c.listFn(request)
	}
	return cims.ListIncidentsResponse{}, nil
}

type fakeStore struct {
	createCalls int
}

func (s *fakeStore) Create(ctx context.Context, srKey, title string, problemType cims.ProblemTypeEnum, lifecycleState cims.LifecycleStateEnum, lifecycleDetails cims.LifecycleDetailsEnum, timeCreated time.Time, timeUpdated time.Time) error {
	s.createCalls++
	return nil
}

func (s *fakeStore) Get(ctx context.Context, srKey string) (*OciServiceRequest, error) {
	return nil, nil
}

func (s *fakeStore) Update(ctx context.Context, srKey string, lifecycleState cims.LifecycleStateEnum, lifecycleDetails cims.LifecycleDetailsEnum, timeUpdated time.Time) error {
	return nil
}

func TestNewModuleDoesNotInitializeIncidentClient(t *testing.T) {
	w := worker.NewMockWorker()
	module, err := NewModule(&ModuleConfig{
		BaseModuleConfig: oci.BaseModuleConfig{
			UserOCID:    "user",
			TenancyOCID: "tenancy",
			Region:      "us-ashburn-1",
			Fingerprint: "fingerprint",
		},
		CustomerSupportID: "support-id",
	}, w, newTestSignalstore(w), nil)
	if err != nil {
		t.Fatalf("NewModule returned error: %v", err)
	}
	if module == nil {
		t.Fatal("expected module")
	}
}

func TestSignalstorePollerSchedule(t *testing.T) {
	w := worker.NewMockWorker()
	module, err := NewModule(&ModuleConfig{
		BaseModuleConfig: oci.BaseModuleConfig{
			UserOCID:    "user",
			TenancyOCID: "tenancy",
			Region:      "us-ashburn-1",
			Fingerprint: "fingerprint",
		},
		CustomerSupportID: "support-id",
	}, w, newTestSignalstore(w), nil)
	if err != nil {
		t.Fatalf("NewModule returned error: %v", err)
	}

	schedules := module.ScheduleSpecs("task-queue")
	if len(schedules) != 1 {
		t.Fatalf("got %d schedule specs, want 1", len(schedules))
	}
	if schedules[0].ID != "schedule_ocisr/ocisr.incident_poller" {
		t.Fatalf("schedule ID = %q", schedules[0].ID)
	}
	action, ok := schedules[0].Action.(*client.ScheduleWorkflowAction)
	if !ok {
		t.Fatalf("schedule action has type %T", schedules[0].Action)
	}
	if action.Workflow != "ocisr/ocisr.incident_poller" {
		t.Fatalf("schedule workflow = %q", action.Workflow)
	}
}

func newTestSignalstore(w worker.Worker) *signalstoremod.Module {
	return signalstoremod.New(&signalstoremod.ModuleConfig{}, w, nil, nil, "")
}

func TestStoreTenantScopedServiceRequests(t *testing.T) {
	store, err := NewStore(dbtest.NewMaestroTestDB(t))
	if err != nil {
		t.Fatalf("NewStore returned error: %v", err)
	}

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())
	ctxDefault := t.Context()
	srKey := "INC-tenant-scoped"
	createdAt := time.Unix(100, 0).UTC()
	updatedAt := time.Unix(200, 0).UTC()

	create := func(ctx context.Context, title string) {
		t.Helper()
		err := store.Create(ctx, srKey, title, cims.ProblemTypeTech, cims.LifecycleStateActive, cims.LifecycleDetailsPendingWithOracle, createdAt, updatedAt)
		if err != nil {
			t.Fatalf("Create(%q) returned error: %v", title, err)
		}
	}
	create(ctxA, "tenant A incident")
	create(ctxB, "tenant B incident")
	create(ctxDefault, "default tenant incident")

	assertSR := func(ctx context.Context, wantTenant uuid.UUID, wantTitle string, wantDetails cims.LifecycleDetailsEnum) {
		t.Helper()
		got, err := store.Get(ctx, srKey)
		if err != nil {
			t.Fatalf("Get(%q) returned error: %v", wantTitle, err)
		}
		if got.TenantUUID != wantTenant {
			t.Fatalf("TenantUUID = %s, want %s", got.TenantUUID, wantTenant)
		}
		if got.Title != wantTitle {
			t.Fatalf("Title = %q, want %q", got.Title, wantTitle)
		}
		if got.LifecycleDetails != wantDetails {
			t.Fatalf("LifecycleDetails = %q, want %q", got.LifecycleDetails, wantDetails)
		}
	}

	assertSR(ctxA, tenantA, "tenant A incident", cims.LifecycleDetailsPendingWithOracle)
	assertSR(ctxB, tenantB, "tenant B incident", cims.LifecycleDetailsPendingWithOracle)
	assertSR(ctxDefault, tenant.DefaultTenantUUID, "default tenant incident", cims.LifecycleDetailsPendingWithOracle)

	if err := store.Update(ctxA, srKey, cims.LifecycleStateActive, cims.LifecycleDetailsCloseRequested, time.Unix(300, 0).UTC()); err != nil {
		t.Fatalf("Update returned error: %v", err)
	}

	assertSR(ctxA, tenantA, "tenant A incident", cims.LifecycleDetailsCloseRequested)
	assertSR(ctxB, tenantB, "tenant B incident", cims.LifecycleDetailsPendingWithOracle)
	assertSR(ctxDefault, tenant.DefaultTenantUUID, "default tenant incident", cims.LifecycleDetailsPendingWithOracle)
}

func TestCreateIncidentUsesRuntimeClient(t *testing.T) {
	key := "INC-1"
	title := "test incident"
	now := 123
	client := &fakeIncidentClient{
		createResult: cims.CreateIncidentResponse{
			Incident: cims.Incident{
				Key: &key,
				Ticket: &cims.Ticket{
					Title:          &title,
					TimeCreated:    &now,
					TimeUpdated:    &now,
					LifecycleState: cims.LifecycleStateActive,
				},
				ProblemType: cims.ProblemTypeTech,
			},
		},
	}
	store := &fakeStore{}
	activity := &ocisrActivities{
		getIncidentClient: func() (ociIncidentClient, error) {
			return client, nil
		},
		store:             store,
		tenancyID:         "tenancy",
		userID:            "user",
		region:            "us-ashburn-1",
		customerSupportID: "support-id",
	}

	result, err := executeCreateIncidentActivity(t, activity, createIncidentArgs{
		Title:       title,
		Description: "description",
		Severity:    cims.CreateTicketDetailsSeverityHigh,
	})
	if err != nil {
		t.Fatalf("createIncident returned error: %v", err)
	}
	if result.Incident.Key == nil || *result.Incident.Key != key {
		t.Fatalf("incident key = %v, want %q", result.Incident.Key, key)
	}
	if client.createCalls != 1 {
		t.Fatalf("client create calls = %d, want 1", client.createCalls)
	}
	if client.createRequest.CreateIncidentDetails.Csi == nil || *client.createRequest.CreateIncidentDetails.Csi != "support-id" {
		t.Fatalf("customer support ID = %v, want support-id", client.createRequest.CreateIncidentDetails.Csi)
	}
	if store.createCalls != 1 {
		t.Fatalf("store create calls = %d, want 1", store.createCalls)
	}
}

func TestCreateIncidentReturnsRuntimeInitError(t *testing.T) {
	activity := &ocisrActivities{
		getIncidentClient: newOCIIncidentClientGetter(oci.BaseModuleConfig{}, ""),
		store:             &fakeStore{},
	}

	_, err := executeCreateIncidentActivity(t, activity, createIncidentArgs{
		Title:       "title",
		Description: "description",
		Severity:    cims.CreateTicketDetailsSeverityHigh,
	})

	if err == nil {
		t.Fatal("expected runtime init error")
	}
	if !strings.Contains(err.Error(), "initialize OCI incident client") {
		t.Fatalf("error %q does not contain runtime client context", err.Error())
	}
	if !strings.Contains(err.Error(), "private_key_file_path is required") {
		t.Fatalf("error %q does not contain missing key context", err.Error())
	}
}

func TestOCIIncidentClientGetterCachesSuccessfulClient(t *testing.T) {
	config := validOCIBaseModuleConfig(t)
	getIncidentClient := newOCIIncidentClientGetter(config, "")

	first, err := getIncidentClient()
	if err != nil {
		t.Fatalf("first getIncidentClient returned error: %v", err)
	}
	if removeErr := os.Remove(config.PrivateKeyFilePath); removeErr != nil {
		t.Fatalf("failed to remove OCI private key: %v", removeErr)
	}
	second, err := getIncidentClient()
	if err != nil {
		t.Fatalf("second getIncidentClient returned error: %v", err)
	}

	if first == nil || second == nil {
		t.Fatal("cached activity returned nil client")
	}
}

func TestOCIIncidentClientGetterAppliesEndpointOverride(t *testing.T) {
	endpoint := "https://cims.override.example" // oss-allow: private-surface (grandfathered)
	getIncidentClient := newOCIIncidentClientGetter(validOCIBaseModuleConfig(t), endpoint)

	got, err := getIncidentClient()
	if err != nil {
		t.Fatalf("getIncidentClient returned error: %v", err)
	}
	client, ok := got.(cims.IncidentClient)
	if !ok {
		t.Fatalf("getIncidentClient returned %T, want cims.IncidentClient", got)
	}
	if client.Host != endpoint {
		t.Fatalf("client host = %q, want %q", client.Host, endpoint)
	}
}

func TestOCIIncidentClientGetterDoesNotCacheFailedInitialization(t *testing.T) {
	privateKeyPath := filepath.Join(t.TempDir(), "oci_private_key.pem")
	config := oci.BaseModuleConfig{
		UserOCID:           "user",
		TenancyOCID:        "tenancy",
		Region:             "us-ashburn-1",
		Fingerprint:        "fingerprint",
		PrivateKeyFilePath: privateKeyPath,
	}
	getIncidentClient := newOCIIncidentClientGetter(config, "")

	_, err := getIncidentClient()
	if err == nil || !strings.Contains(err.Error(), "read OCI private key file") {
		t.Fatalf("first getIncidentClient error = %v, want missing private key file", err)
	}
	writeOCIPrivateKey(t, privateKeyPath)
	got, err := getIncidentClient()
	if err != nil {
		t.Fatalf("second getIncidentClient returned error: %v", err)
	}

	if got == nil {
		t.Fatal("activity returned nil client")
	}
}

func validOCIBaseModuleConfig(t *testing.T) oci.BaseModuleConfig {
	t.Helper()

	privateKeyPath := filepath.Join(t.TempDir(), "oci_private_key.pem")
	writeOCIPrivateKey(t, privateKeyPath)

	return oci.BaseModuleConfig{
		UserOCID:           "user",
		TenancyOCID:        "tenancy",
		Region:             "us-ashburn-1",
		Fingerprint:        "fingerprint",
		PrivateKeyFilePath: privateKeyPath,
	}
}

func writeOCIPrivateKey(t *testing.T, privateKeyPath string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("failed to generate RSA key: %v", err)
	}
	privateKey := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
	if err := os.WriteFile(privateKeyPath, privateKey, 0o600); err != nil {
		t.Fatalf("failed to write OCI private key: %v", err)
	}
}

func executeCreateIncidentActivity(t *testing.T, activity *ocisrActivities, args createIncidentArgs) (*createIncidentResult, error) {
	t.Helper()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.createIncident)

	value, err := env.ExecuteActivity(activity.createIncident, args)
	if err != nil {
		return nil, err
	}

	var result createIncidentResult
	if err := value.Get(&result); err != nil {
		t.Fatalf("failed to decode result: %v", err)
	}
	return &result, nil
}

func TestFetchIncidentsPagesEachLifecycleState(t *testing.T) {
	key := "closed-ticket"
	updated := 123
	calls := []string{}
	fake := &fakeIncidentClient{listFn: func(req cims.ListIncidentsRequest) (cims.ListIncidentsResponse, error) {
		page := ""
		if req.Page != nil {
			page = *req.Page
		}
		calls = append(calls, string(req.LifecycleState)+":"+page)
		switch string(req.LifecycleState) + ":" + page {
		case "ACTIVE:":
			next := "active-page-2"
			return cims.ListIncidentsResponse{OpcNextPage: &next}, nil
		case "ACTIVE:active-page-2":
			return cims.ListIncidentsResponse{}, nil
		case "CLOSED:":
			return cims.ListIncidentsResponse{Items: []cims.IncidentSummary{{Key: &key, Ticket: &cims.Ticket{LifecycleState: cims.LifecycleStateClosed, TimeUpdated: &updated}}}}, nil
		default:
			t.Fatalf("unexpected page %s:%s", req.LifecycleState, page)
			return cims.ListIncidentsResponse{}, nil
		}
	}}
	a := &ocisrActivities{getIncidentClient: func() (ociIncidentClient, error) { return fake, nil }}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.fetchIncidentsFromOci)
	value, err := env.ExecuteActivity(a.fetchIncidentsFromOci, fetchIncidentsFromOciArgs{IncidentKeys: []string{key}})
	if err != nil {
		t.Fatal(err)
	}
	var result fetchIncidentsFromOciResult
	if err = value.Get(&result); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "ACTIVE:,ACTIVE:active-page-2,CLOSED:" || len(result.Incidents) != 1 || result.Incidents[0].LifecycleState != cims.LifecycleStateClosed {
		t.Fatalf("calls=%v result=%+v", calls, result)
	}
}
