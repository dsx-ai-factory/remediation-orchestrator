// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package launchlayer

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	activitysdk "go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestEnsureVPCReadsBackAndValidatesCreation(t *testing.T) {
	for _, name := range []string{"repair-network", "unexpected-network"} {
		t.Run(name, func(t *testing.T) {
			reads := 0
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost:
					fmt.Fprint(w, `{"id":"vpc-1","org_id":"org-a","name":"repair-network","type":"BARE_METAL","status":"PENDING"}`)
				case r.URL.Path == "/vpc/v1/vpcs":
					fmt.Fprint(w, `{"vpcs":[]}`)
				case r.URL.Path == "/vpc/v1/vpcs/vpc-1":
					reads++
					fmt.Fprintf(w, `{"id":"vpc-1","org_id":"org-a","name":%q,"type":"BARE_METAL","status":"READY"}`, name)
				default:
					t.Errorf("unexpected request: %s", r.URL)
				}
			})
			vpc, err := c.ensureVPC(t.Context(), "repair-network")
			if reads != 1 || (err == nil) != (name == "repair-network") {
				t.Fatalf("reads=%d vpc=%+v error=%v", reads, vpc, err)
			}
			if err == nil && vpc.Status != "READY" {
				t.Fatalf("returned create response instead of readback: %+v", vpc)
			}
		})
	}
}

func TestEnsureVPCRejectsLookupFailureAndAmbiguity(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusServiceUnavailable, http.StatusOK} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("lookup failure or ambiguity caused a mutation")
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{"vpcs":[{"id":"vpc-1","org_id":"org-a","name":"repair-network","type":"BARE_METAL"},{"id":"vpc-2","org_id":"org-a","name":"repair-network","type":"BARE_METAL"}]}`)
			})
			if _, err := c.ensureVPC(t.Context(), "repair-network"); err == nil {
				t.Fatal("expected lookup rejection")
			}
		})
	}
}

func TestTenantOperationsVPCUsesStableSiteName(t *testing.T) {
	first, err := tenantOperationsVPCName("site-1")
	if err != nil {
		t.Fatal(err)
	}
	if first != "nro-operations-f505dccd1d9094dbc62328daa123f757" {
		t.Fatalf("stable site name changed: %q", first)
	}
	again, _ := tenantOperationsVPCName("site-1")
	other, _ := tenantOperationsVPCName("site-2")
	if first != again || first == other || !vpcName.MatchString(first) {
		t.Fatalf("invalid stable names: %q %q %q", first, again, other)
	}
	if _, err := tenantOperationsVPCName(""); err == nil {
		t.Fatal("accepted empty site")
	}
	posts := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			posts++
		}
		fmt.Fprintf(w, `{"vpcs":[{"id":"vpc-1","org_id":"org-a","name":%q,"type":"BARE_METAL","status":"READY"}]}`, first)
	})
	for i := 0; i < 2; i++ {
		value, err := c.execute(t.Context(), operationArgs{Operation: "ensure_tenant_operations_vpc", ID: "site-1"})
		if err != nil || value == nil || value.ID != "vpc-1" || posts != 0 {
			t.Fatalf("reuse: value=%+v error=%v posts=%d", value, err, posts)
		}
	}
}

func TestVPCReadinessProgressAndInactivity(t *testing.T) {
	for _, mode := range []string{"status-progress", "timestamp-progress", "stalled", "outage", "terminal", "wrong-id", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			calls := 0
			start := time.Time{}
			cfg := ModuleConfig{VPCURL: "https://api.example.test/vpc", ComputeURL: "https://api.example.test/compute", OrgID: "org-a", SSATokenURL: "https://auth.example.test/token", ClientID: "client", ClientSecretPath: "/not-read", Scope: "compute"}
			cfg.RequestTimeout = "5m"
			m, err := NewModule(&cfg, worker.NewMockWorker())
			if err != nil {
				t.Fatal(err)
			}
			env.RegisterActivityWithOptions(func(context.Context, operationArgs) (*Response, error) {
				calls++
				if mode == "outage" && calls >= 59 {
					return nil, &apiError{status: http.StatusServiceUnavailable}
				}
				value := &Response{ID: "vpc-1", Status: "PENDING"}
				if mode == "status-progress" && calls > 40 {
					value.Status = "PROVISIONING"
				}
				if mode == "timestamp-progress" && calls > 40 {
					value.UpdatedAt = "2026-01-01T00:20:00Z"
				}
				if strings.HasSuffix(mode, "progress") && calls == 82 {
					value.Status = "READY"
				}
				if mode == "terminal" {
					value.Status = "ERROR"
				}
				if mode == "wrong-id" {
					value.ID = "other-vpc"
				}
				return value, nil
			}, activitysdk.RegisterOptions{Name: "launchlayer/resource"})
			if mode == "canceled" {
				env.RegisterDelayedCallback(env.CancelWorkflow, time.Minute)
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				start = workflow.Now(ctx)
				_, err := m.waitForVPC(ctx, "vpc-1")
				elapsed := workflow.Now(ctx).Sub(start)
				if mode == "stalled" && elapsed != vpcReadyInactivityTimeout {
					return fmt.Errorf("incorrect inactivity duration: %s", workflow.Now(ctx).Sub(start))
				}
				// Temporal may exhaust the retry budget just before the deadline.
				if mode == "outage" && (elapsed < 29*time.Minute || elapsed > vpcReadyInactivityTimeout) {
					return fmt.Errorf("outage exceeded inactivity budget: %s", elapsed)
				}
				return err
			})
			if strings.HasSuffix(mode, "progress") {
				if env.GetWorkflowError() != nil || calls != 82 {
					t.Fatalf("progress did not extend wait: calls=%d error=%v", calls, env.GetWorkflowError())
				}
			} else if env.GetWorkflowError() == nil {
				t.Fatal("expected readiness failure")
			} else if mode == "stalled" && (!strings.Contains(env.GetWorkflowError().Error(), "no observable progress") || calls != 60) {
				t.Fatalf("incorrect inactivity handling: calls=%d error=%v", calls, env.GetWorkflowError())
			} else if mode == "outage" && (!strings.Contains(env.GetWorkflowError().Error(), "HTTP 503") || calls <= 59) {
				t.Fatalf("incorrect outage handling: calls=%d error=%v", calls, env.GetWorkflowError())
			}
		})
	}
}
