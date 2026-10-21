// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package identity

import (
	"context"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

type testHeaderWriter struct {
	headers map[string][]byte
}

func (w *testHeaderWriter) Set(key string, payload *commonpb.Payload) {
	data, _ := payload.Marshal()
	w.headers[key] = data
}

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

func TestPropagatorInterface(t *testing.T) {
	var _ workflow.ContextPropagator = (*Propagator)(nil)
	var _ workflow.ContextPropagator = NewPropagator()
}

func TestInjectAndExtract(t *testing.T) {
	p := NewPropagator()
	want := ForUser("user@nvidia.com", "repl_abc").WithTenant(TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	})

	t.Run("injects from context to header", func(t *testing.T) {
		ctx := WithIdentity(context.Background(), want)
		writer := &testHeaderWriter{headers: make(map[string][]byte)}
		if err := p.Inject(ctx, writer); err != nil {
			t.Fatalf("Inject() error = %v", err)
		}
		if _, ok := writer.headers[headerKey]; !ok {
			t.Error("Inject() did not write identity header")
		}
	})

	t.Run("skips injection for empty context", func(t *testing.T) {
		writer := &testHeaderWriter{headers: make(map[string][]byte)}
		if err := p.Inject(context.Background(), writer); err != nil {
			t.Fatalf("Inject() error = %v", err)
		}
		if _, ok := writer.headers[headerKey]; ok {
			t.Error("Inject() wrote header for empty context")
		}
	})

	t.Run("skips injection for invalid identity", func(t *testing.T) {
		ctx := WithIdentity(context.Background(), Identity{})
		writer := &testHeaderWriter{headers: make(map[string][]byte)}
		if err := p.Inject(ctx, writer); err != nil {
			t.Fatalf("Inject() error = %v", err)
		}
		if _, ok := writer.headers[headerKey]; ok {
			t.Error("Inject() wrote header for invalid Identity")
		}
	})

	t.Run("round-trip inject then extract to activity", func(t *testing.T) {
		ctx := WithIdentity(context.Background(), want)
		rw := &testHeaderReadWriter{headers: make(map[string][]byte)}

		if err := p.Inject(ctx, rw); err != nil {
			t.Fatalf("Inject() error = %v", err)
		}
		extracted, err := p.Extract(context.Background(), rw)
		if err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
		if got := FromContext(extracted); got != want {
			t.Errorf("round-trip got %+v, want %+v", got, want)
		}
	})
}

func TestPropagatorWithWorkflow(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	testActivity := func(ctx context.Context) (Identity, error) {
		return FromContext(ctx), nil
	}

	want := ForUser("repl-user@nvidia.com", "repl_abc").WithTenant(TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	})

	env := testSuite.NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{NewPropagator()})
	env.RegisterActivity(testActivity)

	testWorkflow := func(ctx workflow.Context) (Identity, error) {
		ctx = WithIdentityInWorkflow(ctx, want)
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			ScheduleToCloseTimeout: 1 * time.Second,
		})
		var result Identity
		if err := workflow.ExecuteActivity(ctx, testActivity).Get(ctx, &result); err != nil {
			return Identity{}, err
		}
		return result, nil
	}

	env.ExecuteWorkflow(testWorkflow)
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	var got Identity
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("GetWorkflowResult: %v", err)
	}
	if got != want {
		t.Errorf("activity received %+v, want %+v", got, want)
	}
}

func TestExtractToWorkflow(t *testing.T) {
	p := NewPropagator()
	want := ForUser("wf-user@nvidia.com", "").WithTenant(TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	})

	t.Run("extracts identity from header into workflow context", func(t *testing.T) {
		rw := &testHeaderReadWriter{headers: make(map[string][]byte)}
		payload, err := converter.GetDefaultDataConverter().ToPayload(want)
		if err != nil {
			t.Fatalf("failed to create payload: %v", err)
		}
		rw.Set(headerKey, payload)

		testSuite := &testsuite.WorkflowTestSuite{}
		env := testSuite.NewTestWorkflowEnvironment()

		testWorkflow := func(ctx workflow.Context) (Identity, error) {
			ctx, err := p.ExtractToWorkflow(ctx, rw)
			if err != nil {
				return Identity{}, err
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

		var got Identity
		if err := env.GetWorkflowResult(&got); err != nil {
			t.Fatalf("GetWorkflowResult: %v", err)
		}
		if got != want {
			t.Errorf("ExtractToWorkflow got %+v, want %+v", got, want)
		}
	})

	t.Run("missing header is a no-op (replay safety)", func(t *testing.T) {
		rw := &testHeaderReadWriter{headers: make(map[string][]byte)}

		testSuite := &testsuite.WorkflowTestSuite{}
		env := testSuite.NewTestWorkflowEnvironment()

		testWorkflow := func(ctx workflow.Context) (Identity, error) {
			ctx, err := p.ExtractToWorkflow(ctx, rw)
			if err != nil {
				return Identity{}, err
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
		var got Identity
		if err := env.GetWorkflowResult(&got); err != nil {
			t.Fatalf("GetWorkflowResult: %v", err)
		}
		if got.Valid() {
			t.Errorf("missing header produced identity %+v, want zero", got)
		}
	})
}

// TestSDKDrivenPropagation simulates the full client→workflow→activity chain
// that the SDK performs when a caller sets Identity via WithIdentity before
// ExecuteWorkflow.
func TestSDKDrivenPropagation(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	testActivity := func(ctx context.Context) (Identity, error) {
		return FromContext(ctx), nil
	}

	tenant := TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	}
	cases := []struct {
		name string
		want Identity
	}{
		{name: "user", want: ForUser("sdk-driven@nvidia.com", "req-1").WithTenant(tenant)},
		{name: "workflow", want: ForWorkflow("scheduled-repair").WithTenant(tenant)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()
			env.SetContextPropagators([]workflow.ContextPropagator{NewPropagator()})
			env.RegisterActivity(testActivity)

			header := &commonpb.Header{Fields: make(map[string]*commonpb.Payload)}
			payload, err := converter.GetDefaultDataConverter().ToPayload(c.want)
			if err != nil {
				t.Fatalf("failed to create payload: %v", err)
			}
			header.Fields[headerKey] = payload
			env.SetHeader(header)

			testWorkflow := func(ctx workflow.Context) (Identity, error) {
				if got := FromWorkflowContext(ctx); got != c.want {
					t.Errorf("workflow context got %+v, want %+v", got, c.want)
				}
				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
					ScheduleToCloseTimeout: 1 * time.Second,
				})
				var result Identity
				if err := workflow.ExecuteActivity(ctx, testActivity).Get(ctx, &result); err != nil {
					return Identity{}, err
				}
				return result, nil
			}

			env.ExecuteWorkflow(testWorkflow)
			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			var got Identity
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("GetWorkflowResult: %v", err)
			}
			if got != c.want {
				t.Errorf("activity received %+v, want %+v", got, c.want)
			}
		})
	}
}
