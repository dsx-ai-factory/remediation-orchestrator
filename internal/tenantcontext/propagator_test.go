// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantcontext

import (
	"context"
	"fmt"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

// testHeaderWriter implements workflow.HeaderWriter for testing.
type testHeaderWriter struct {
	headers map[string][]byte
}

func (w *testHeaderWriter) Set(key string, payload *commonpb.Payload) {
	data, _ := payload.Marshal()
	w.headers[key] = data
}

// testHeaderReadWriter implements both workflow.HeaderWriter and workflow.HeaderReader.
type testHeaderReadWriter struct {
	headers map[string][]byte
}

func (rw *testHeaderReadWriter) Set(key string, payload *commonpb.Payload) {
	data, _ := payload.Marshal()
	rw.headers[key] = data
}

func (rw *testHeaderReadWriter) Get(key string) (*commonpb.Payload, bool) {
	data, ok := rw.headers[key]
	if !ok {
		return nil, false
	}
	var payload commonpb.Payload
	if err := payload.Unmarshal(data); err != nil {
		return nil, false
	}
	return &payload, true
}

func (rw *testHeaderReadWriter) ForEachKey(handler func(string, *commonpb.Payload) error) error {
	for key, data := range rw.headers {
		var payload commonpb.Payload
		if err := payload.Unmarshal(data); err != nil {
			return err
		}
		if err := handler(key, &payload); err != nil {
			return err
		}
	}
	return nil
}

// toHeader converts to a commonpb.Header for use with Temporal APIs.
func (rw *testHeaderReadWriter) toHeader() *commonpb.Header {
	fields := make(map[string]*commonpb.Payload)
	for key, data := range rw.headers {
		var payload commonpb.Payload
		if err := payload.Unmarshal(data); err != nil {
			continue
		}
		fields[key] = &payload
	}
	return &commonpb.Header{Fields: fields}
}

func TestFromActivityContext(t *testing.T) {
	testCases := []struct {
		name      string
		ctx       context.Context
		setupFunc func() context.Context
		want      string
	}{
		{
			name: "context without tenant UUID",
			setupFunc: func() context.Context {
				return context.Background()
			},
			want: "",
		},
		{
			name: "context with tenant UUID",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantUUIDContextKey, "test-tenant-uuid")
			},
			want: "test-tenant-uuid",
		},
		{
			name: "context with wrong type value",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantUUIDContextKey, 12345)
			},
			want: "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.setupFunc()
			got := FromActivityContext(ctx)
			if got != tc.want {
				t.Errorf("FromActivityContext() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTenantIDFromActivityContext(t *testing.T) {
	testCases := []struct {
		name      string
		setupFunc func() context.Context
		want      string
	}{
		{
			name: "context without tenant ID",
			setupFunc: func() context.Context {
				return context.Background()
			},
			want: "",
		},
		{
			name: "context with tenant ID",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantIDContextKey, "pdx-prod")
			},
			want: "pdx-prod",
		},
		{
			name: "context with wrong type value",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantIDContextKey, 12345)
			},
			want: "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.setupFunc()
			got := TenantIDFromActivityContext(ctx)
			if got != tc.want {
				t.Errorf("TenantIDFromActivityContext() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPropagatorInterface(t *testing.T) {
	// Verify that Propagator satisfies the workflow.ContextPropagator interface
	var _ workflow.ContextPropagator = (*Propagator)(nil)
	var _ workflow.ContextPropagator = NewPropagator()
}

// TestPropagatorWithWorkflow tests the propagator in a Temporal workflow test environment.
// It verifies that tenant UUID flows from workflow context to activity context.
func TestPropagatorWithWorkflow(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	// Activity that reads tenant UUID from context and returns it
	testActivity := func(ctx context.Context) (string, error) {
		return FromActivityContext(ctx), nil
	}

	testCases := []struct {
		name       string
		tenantUUID string
		wantUUID   string
	}{
		{
			name:       "propagates tenant UUID to activity",
			tenantUUID: "550e8400-e29b-41d4-a716-446655440000",
			wantUUID:   "550e8400-e29b-41d4-a716-446655440000",
		},
		{
			name:       "empty tenant UUID propagates as empty",
			tenantUUID: "",
			wantUUID:   "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()
			env.SetContextPropagators([]workflow.ContextPropagator{NewPropagator()})

			env.RegisterActivity(testActivity)

			testWorkflow := func(ctx workflow.Context) (string, error) {
				if tc.tenantUUID != "" {
					ctx = WithTenantUUID(ctx, tc.tenantUUID)
				}

				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
					ScheduleToCloseTimeout: 1 * time.Second,
				})

				var result string
				err := workflow.ExecuteActivity(ctx, testActivity).Get(ctx, &result)
				return result, err
			}

			env.ExecuteWorkflow(testWorkflow)

			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}

			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}

			var result string
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatalf("failed to get workflow result: %v", err)
			}

			if result != tc.wantUUID {
				t.Errorf("activity received tenant UUID %q, want %q", result, tc.wantUUID)
			}
		})
	}
}

func TestPropagatorWithWorkflowTenantID(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	testActivity := func(ctx context.Context) (string, error) {
		return TenantIDFromActivityContext(ctx), nil
	}

	env := testSuite.NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{NewPropagator()})
	env.RegisterActivity(testActivity)

	testWorkflow := func(ctx workflow.Context) (string, error) {
		ctx = WithTenantID(ctx, "pdx-prod")
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			ScheduleToCloseTimeout: 1 * time.Second,
		})

		var result string
		err := workflow.ExecuteActivity(ctx, testActivity).Get(ctx, &result)
		return result, err
	}

	env.ExecuteWorkflow(testWorkflow)
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	var result string
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatalf("failed to get workflow result: %v", err)
	}
	if result != "pdx-prod" {
		t.Errorf("activity received tenant ID %q, want %q", result, "pdx-prod")
	}
}

func TestWithTenantUUIDInContext(t *testing.T) {
	testCases := []struct {
		name       string
		tenantUUID string
		want       string
	}{
		{
			name:       "sets and retrieves tenant UUID",
			tenantUUID: "test-tenant-uuid",
			want:       "test-tenant-uuid",
		},
		{
			name:       "empty UUID",
			tenantUUID: "",
			want:       "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithTenantUUIDInContext(context.Background(), tc.tenantUUID)
			got := FromActivityContext(ctx)
			if got != tc.want {
				t.Errorf("FromActivityContext() after WithTenantUUIDInContext() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWithTenantIDInContext(t *testing.T) {
	testCases := []struct {
		name     string
		tenantID string
		want     string
	}{
		{
			name:     "sets and retrieves tenant ID",
			tenantID: "pdx-prod",
			want:     "pdx-prod",
		},
		{
			name:     "empty ID",
			tenantID: "",
			want:     "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithTenantIDInContext(context.Background(), tc.tenantID)
			got := TenantIDFromActivityContext(ctx)
			if got != tc.want {
				t.Errorf("TenantIDFromActivityContext() after WithTenantIDInContext() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInjectAndExtract(t *testing.T) {
	p := NewPropagator()

	t.Run("injects from context to header", func(t *testing.T) {
		ctx := WithTenantUUIDInContext(context.Background(), "inject-test-uuid")
		writer := &testHeaderWriter{headers: make(map[string][]byte)}
		if err := p.Inject(ctx, writer); err != nil {
			t.Fatalf("Inject() error = %v", err)
		}
		if _, ok := writer.headers[tenantUUIDHeaderKey]; !ok {
			t.Error("Inject() did not write tenant-uuid header")
		}
	})

	t.Run("skips injection for empty context", func(t *testing.T) {
		writer := &testHeaderWriter{headers: make(map[string][]byte)}
		if err := p.Inject(context.Background(), writer); err != nil {
			t.Fatalf("Inject() error = %v", err)
		}
		if _, ok := writer.headers[tenantUUIDHeaderKey]; ok {
			t.Error("Inject() wrote header for empty context")
		}
	})

	t.Run("round-trip inject then extract to activity", func(t *testing.T) {
		ctx := WithTenantUUIDInContext(context.Background(), "round-trip-uuid")
		ctx = WithTenantIDInContext(ctx, "pdx-prod")
		rw := &testHeaderReadWriter{headers: make(map[string][]byte)}

		if err := p.Inject(ctx, rw); err != nil {
			t.Fatalf("Inject() error = %v", err)
		}

		extractedCtx, err := p.Extract(context.Background(), rw)
		if err != nil {
			t.Fatalf("Extract() error = %v", err)
		}

		got := FromActivityContext(extractedCtx)
		if got != "round-trip-uuid" {
			t.Errorf("round-trip got %q, want %q", got, "round-trip-uuid")
		}
		gotTenantID := TenantIDFromActivityContext(extractedCtx)
		if gotTenantID != "pdx-prod" {
			t.Errorf("round-trip tenant ID got %q, want %q", gotTenantID, "pdx-prod")
		}
	})
}

func TestConfigRefPropagation(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	// Activity reads the pinned ConfigRef propagated from the workflow context.
	readConfigRefActivity := func(ctx context.Context) (tenant.ConfigRef, error) {
		return ConfigRefFromActivityContext(ctx), nil
	}

	testCases := []struct {
		name string
		ref  tenant.ConfigRef
		want tenant.ConfigRef
	}{
		{
			name: "propagates a pinned config ref to the activity",
			ref:  tenant.ConfigRef{ConfigID: 55, ConfigSHA: "abc123"},
			want: tenant.ConfigRef{ConfigID: 55, ConfigSHA: "abc123"},
		},
		{
			name: "no pinned ref yields a zero ref in the activity",
			ref:  tenant.ConfigRef{},
			want: tenant.ConfigRef{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()
			env.SetContextPropagators([]workflow.ContextPropagator{NewPropagator()})
			env.RegisterActivity(readConfigRefActivity)

			testWorkflow := func(ctx workflow.Context) (tenant.ConfigRef, error) {
				ctx = WithConfigRef(ctx, tc.ref)
				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
					ScheduleToCloseTimeout: 1 * time.Second,
				})
				var result tenant.ConfigRef
				err := workflow.ExecuteActivity(ctx, readConfigRefActivity).Get(ctx, &result)
				return result, err
			}

			env.ExecuteWorkflow(testWorkflow)
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			var result tenant.ConfigRef
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatalf("failed to get workflow result: %v", err)
			}
			if result != tc.want {
				t.Errorf("activity ConfigRef = %+v, want %+v", result, tc.want)
			}
		})
	}
}

func TestExtractToWorkflow(t *testing.T) {
	p := NewPropagator()

	t.Run("extracts tenant UUID from header into workflow context", func(t *testing.T) {
		// Create a header with tenant UUID
		rw := &testHeaderReadWriter{headers: make(map[string][]byte)}
		payload, err := converter.GetDefaultDataConverter().ToPayload("extract-test-uuid")
		if err != nil {
			t.Fatalf("failed to create payload: %v", err)
		}
		rw.Set(tenantUUIDHeaderKey, payload)

		// Test within a workflow to get a real workflow.Context
		testSuite := &testsuite.WorkflowTestSuite{}
		env := testSuite.NewTestWorkflowEnvironment()

		testWorkflow := func(ctx workflow.Context) (string, error) {
			// Manually call ExtractToWorkflow with our prepared header
			ctx, err := p.ExtractToWorkflow(ctx, rw)
			if err != nil {
				return "", err
			}
			return FromWorkflowContext(ctx), nil
		}

		env.ExecuteWorkflow(testWorkflow)

		if !env.IsWorkflowCompleted() {
			t.Fatal("workflow did not complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("workflow failed: %v", err)
		}

		var result string
		if err := env.GetWorkflowResult(&result); err != nil {
			t.Fatalf("failed to get workflow result: %v", err)
		}
		if result != "extract-test-uuid" {
			t.Errorf("ExtractToWorkflow got %q, want %q", result, "extract-test-uuid")
		}
	})

	t.Run("extracts tenant UUID from workflow memo when header is missing", func(t *testing.T) {
		rw := &testHeaderReadWriter{headers: make(map[string][]byte)}
		testSuite := &testsuite.WorkflowTestSuite{}
		env := testSuite.NewTestWorkflowEnvironment()
		if err := env.SetMemoOnStart(map[string]interface{}{
			WorkflowMemoKeyTenantUUID: "memo-test-uuid",
			WorkflowMemoKeyTenantID:   "pdx-prod",
		}); err != nil {
			t.Fatalf("failed to set workflow memo: %v", err)
		}

		testWorkflow := func(ctx workflow.Context) ([2]string, error) {
			ctx, err := p.ExtractToWorkflow(ctx, rw)
			if err != nil {
				return [2]string{}, err
			}
			return [2]string{FromWorkflowContext(ctx), TenantIDFromWorkflowContext(ctx)}, nil
		}

		env.ExecuteWorkflow(testWorkflow)

		if !env.IsWorkflowCompleted() {
			t.Fatal("workflow did not complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("workflow failed: %v", err)
		}

		var result [2]string
		if err := env.GetWorkflowResult(&result); err != nil {
			t.Fatalf("failed to get workflow result: %v", err)
		}
		if result[0] != "memo-test-uuid" {
			t.Errorf("ExtractToWorkflow tenant UUID got %q, want %q", result[0], "memo-test-uuid")
		}
		if result[1] != "pdx-prod" {
			t.Errorf("ExtractToWorkflow tenant ID got %q, want %q", result[1], "pdx-prod")
		}
	})

	t.Run("header takes precedence over memo when both are present", func(t *testing.T) {
		// The header carries the live request's tenant; the memo is a fallback for
		// SDK-scheduled runs that lose the header. When both are present (e.g. a
		// child dispatched with a stale memo under a fresh header), the header must
		// win, or a run could silently execute under the wrong tenant.
		rw := &testHeaderReadWriter{headers: make(map[string][]byte)}
		uuidPayload, err := converter.GetDefaultDataConverter().ToPayload("header-uuid")
		if err != nil {
			t.Fatalf("failed to create UUID payload: %v", err)
		}
		rw.Set(tenantUUIDHeaderKey, uuidPayload)
		idPayload, err := converter.GetDefaultDataConverter().ToPayload("header-tenant")
		if err != nil {
			t.Fatalf("failed to create ID payload: %v", err)
		}
		rw.Set(tenantIDHeaderKey, idPayload)

		testSuite := &testsuite.WorkflowTestSuite{}
		env := testSuite.NewTestWorkflowEnvironment()
		if err := env.SetMemoOnStart(map[string]interface{}{
			WorkflowMemoKeyTenantUUID: "memo-uuid",
			WorkflowMemoKeyTenantID:   "memo-tenant",
		}); err != nil {
			t.Fatalf("failed to set workflow memo: %v", err)
		}

		testWorkflow := func(ctx workflow.Context) ([2]string, error) {
			ctx, err := p.ExtractToWorkflow(ctx, rw)
			if err != nil {
				return [2]string{}, err
			}
			return [2]string{FromWorkflowContext(ctx), TenantIDFromWorkflowContext(ctx)}, nil
		}

		env.ExecuteWorkflow(testWorkflow)

		if !env.IsWorkflowCompleted() {
			t.Fatal("workflow did not complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("workflow failed: %v", err)
		}

		var result [2]string
		if err := env.GetWorkflowResult(&result); err != nil {
			t.Fatalf("failed to get workflow result: %v", err)
		}
		if result[0] != "header-uuid" {
			t.Errorf("ExtractToWorkflow tenant UUID got %q, want header value %q (memo must not override)", result[0], "header-uuid")
		}
		if result[1] != "header-tenant" {
			t.Errorf("ExtractToWorkflow tenant ID got %q, want header value %q (memo must not override)", result[1], "header-tenant")
		}
	})

	t.Run("no-op for missing header", func(t *testing.T) {
		rw := &testHeaderReadWriter{headers: make(map[string][]byte)}

		testSuite := &testsuite.WorkflowTestSuite{}
		env := testSuite.NewTestWorkflowEnvironment()

		testWorkflow := func(ctx workflow.Context) (string, error) {
			ctx, err := p.ExtractToWorkflow(ctx, rw)
			if err != nil {
				return "", err
			}
			return FromWorkflowContext(ctx), nil
		}

		env.ExecuteWorkflow(testWorkflow)

		if !env.IsWorkflowCompleted() {
			t.Fatal("workflow did not complete")
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("workflow failed: %v", err)
		}

		var result string
		if err := env.GetWorkflowResult(&result); err != nil {
			t.Fatalf("failed to get workflow result: %v", err)
		}
		if result != "" {
			t.Errorf("ExtractToWorkflow got %q, want empty", result)
		}
	})
}

// TestSDKDrivenPropagation tests the full propagation chain driven by the Temporal SDK:
// client context (Inject) → workflow (ExtractToWorkflow) → activity (InjectFromWorkflow → Extract).
// Unlike TestPropagatorWithWorkflow which sets tenant UUID inside the workflow via WithTenantUUID,
// this test sets it on the client context via WithTenantUUIDInContext and relies on the SDK
// to propagate it through the entire chain.
func TestSDKDrivenPropagation(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	testActivity := func(ctx context.Context) ([2]string, error) {
		return [2]string{FromActivityContext(ctx), TenantIDFromActivityContext(ctx)}, nil
	}

	env := testSuite.NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{NewPropagator()})
	env.RegisterActivity(testActivity)

	// Set tenant UUID on the client-side header, simulating what happens when
	// a caller sets WithTenantUUIDInContext before ExecuteWorkflow.
	header := &commonpb.Header{Fields: make(map[string]*commonpb.Payload)}
	payload, err := converter.GetDefaultDataConverter().ToPayload("sdk-driven-uuid")
	if err != nil {
		t.Fatalf("failed to create payload: %v", err)
	}
	header.Fields[tenantUUIDHeaderKey] = payload
	tenantIDPayload, err := converter.GetDefaultDataConverter().ToPayload("pdx-prod")
	if err != nil {
		t.Fatalf("failed to create tenant ID payload: %v", err)
	}
	header.Fields[tenantIDHeaderKey] = tenantIDPayload
	env.SetHeader(header)

	// The workflow does NOT call WithTenantUUID — the SDK propagator should
	// have already extracted it into the workflow context.
	testWorkflow := func(ctx workflow.Context) ([2]string, error) {
		// Verify tenant UUID is available in workflow context
		wfUUID := FromWorkflowContext(ctx)
		if wfUUID != "sdk-driven-uuid" {
			return [2]string{}, fmt.Errorf("workflow context has %q, want %q", wfUUID, "sdk-driven-uuid")
		}
		wfTenantID := TenantIDFromWorkflowContext(ctx)
		if wfTenantID != "pdx-prod" {
			return [2]string{}, fmt.Errorf("workflow context has tenant ID %q, want %q", wfTenantID, "pdx-prod")
		}

		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			ScheduleToCloseTimeout: 1 * time.Second,
		})
		var result [2]string
		err := workflow.ExecuteActivity(ctx, testActivity).Get(ctx, &result)
		return result, err
	}

	env.ExecuteWorkflow(testWorkflow)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	var result [2]string
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatalf("failed to get workflow result: %v", err)
	}
	if result[0] != "sdk-driven-uuid" {
		t.Errorf("activity received tenant UUID %q, want %q", result[0], "sdk-driven-uuid")
	}
	if result[1] != "pdx-prod" {
		t.Errorf("activity received tenant ID %q, want %q", result[1], "pdx-prod")
	}
}

func TestFromWorkflowContext(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	testCases := []struct {
		name       string
		tenantUUID string
		wantUUID   string
	}{
		{
			name:       "returns tenant UUID from workflow context",
			tenantUUID: "test-uuid-1234",
			wantUUID:   "test-uuid-1234",
		},
		{
			name:       "returns empty for workflow context without tenant UUID",
			tenantUUID: "",
			wantUUID:   "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()

			testWorkflow := func(ctx workflow.Context) (string, error) {
				if tc.tenantUUID != "" {
					ctx = WithTenantUUID(ctx, tc.tenantUUID)
				}
				return FromWorkflowContext(ctx), nil
			}

			env.ExecuteWorkflow(testWorkflow)

			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}

			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}

			var result string
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatalf("failed to get workflow result: %v", err)
			}

			if result != tc.wantUUID {
				t.Errorf("FromWorkflowContext() = %q, want %q", result, tc.wantUUID)
			}
		})
	}
}

func TestTenantIDFromWorkflowContext(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	testCases := []struct {
		name     string
		tenantID string
		wantID   string
	}{
		{
			name:     "returns tenant ID from workflow context",
			tenantID: "pdx-prod",
			wantID:   "pdx-prod",
		},
		{
			name:     "returns empty for workflow context without tenant ID",
			tenantID: "",
			wantID:   "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()

			testWorkflow := func(ctx workflow.Context) (string, error) {
				if tc.tenantID != "" {
					ctx = WithTenantID(ctx, tc.tenantID)
				}
				return TenantIDFromWorkflowContext(ctx), nil
			}

			env.ExecuteWorkflow(testWorkflow)
			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}

			var result string
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatalf("failed to get workflow result: %v", err)
			}
			if result != tc.wantID {
				t.Errorf("TenantIDFromWorkflowContext() = %q, want %q", result, tc.wantID)
			}
		})
	}
}
