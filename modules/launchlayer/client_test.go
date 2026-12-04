// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package launchlayer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	activitysdk "go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type fixedToken struct{}

func (fixedToken) Token(context.Context) (string, error) { return "test-token", nil }

func testClient(t *testing.T, handler http.HandlerFunc) *apiClient {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing bearer authentication")
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	c := newAPIClient(ModuleConfig{VPCURL: server.URL + "/vpc", ComputeURL: server.URL + "/compute", OrgID: "org-a", UserID: "user-a", Username: "operator"}, fixedToken{}, time.Second)
	c.http.Transport = server.Client().Transport
	return c
}

func TestEnsureVPCReconcilesLostCreateResponse(t *testing.T) {
	created := false
	posts := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if r.URL.Path != "/vpc/v1/vpcs" || r.URL.Query().Get("org_id") != "org-a" {
				t.Errorf("wrong lookup: %s", r.URL)
			}
			if created {
				fmt.Fprint(w, `{"vpcs":[{"id":"vpc-1","org_id":"org-a","name":"repair-network","type":"BARE_METAL","status":"PENDING"}]}`)
			} else {
				fmt.Fprint(w, `{"vpcs":[]}`)
			}
		case http.MethodPost:
			posts++
			var input struct {
				Name  string `json:"vpc_name"`
				Type  string `json:"vpc_type"`
				Owner owner  `json:"owner"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
			if input.Name != "repair-network" || input.Type != "BARE_METAL" || input.Owner.OrgID != "org-a" {
				t.Errorf("wrong create: %+v", input)
			}
			created = true
			// The backend accepted creation, but its response is unavailable.
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	if _, err := c.ensureVPC(t.Context(), "repair-network"); err == nil {
		t.Fatal("expected unavailable response")
	}
	value, err := c.ensureVPC(t.Context(), "repair-network")
	if err != nil || value.ID != "vpc-1" || posts != 1 {
		t.Fatalf("reconciliation: value=%+v error=%v posts=%d", value, err, posts)
	}
}

func TestEnsureVPCRaceAndConflictingOwner(t *testing.T) {
	for _, org := range []string{"org-a", "org-b"} {
		t.Run(org, func(t *testing.T) {
			lookups := 0
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusConflict)
					return
				}
				lookups++
				if lookups == 1 {
					fmt.Fprint(w, `{"vpcs":[]}`)
					return
				}
				fmt.Fprintf(w, `{"vpcs":[{"id":"vpc-1","org_id":%q,"name":"repair-network","type":"BARE_METAL","status":"READY"}]}`, org)
			})
			_, err := c.ensureVPC(t.Context(), "repair-network")
			if (err == nil) != (org == "org-a") {
				t.Fatalf("org %s: %v", org, err)
			}
		})
	}
}

func TestPeeringRejectsDifferentTenantBeforeMutation(t *testing.T) {
	posts := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
			t.Error("unexpected mutation")
			return
		}
		id := "vpc-a"
		org := "org-a"
		if strings.HasSuffix(r.URL.Path, "vpc-b") {
			id = "vpc-b"
			org = "org-b"
		}
		fmt.Fprintf(w, `{"id":%q,"org_id":%q,"status":"READY"}`, id, org)
	})
	_, err := c.execute(t.Context(), operationArgs{Operation: "ensure_vpc_peering", ID: "vpc-a", PeerVPCID: "vpc-b"})
	if err == nil || posts != 0 {
		t.Fatalf("error=%v posts=%d", err, posts)
	}
}

func TestConcurrentPeeringCreationReconcilesConflict(t *testing.T) {
	var mu sync.Mutex
	posts := 0
	bothSubmitted := make(chan struct{})
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mu.Lock()
			posts++
			winner := posts == 1
			if posts == 2 {
				close(bothSubmitted)
			}
			mu.Unlock()
			select {
			case <-bothSubmitted:
			case <-r.Context().Done():
				return
			}
			if !winner {
				w.WriteHeader(http.StatusConflict)
				return
			}
			fmt.Fprint(w, `{"peering_id":"peer-1","vpc1_id":"vpc-a","vpc2_id":"vpc-b","status":"PENDING"}`)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/vpc/v1/vpcs/")
		mu.Lock()
		created := posts == 2
		mu.Unlock()
		peers := "[]"
		if created && id == "vpc-a" {
			peers = `[{"peering_id":"peer-1","vpc_id":"vpc-b","status":"PENDING"}]`
		}
		fmt.Fprintf(w, `{"id":%q,"org_id":"org-a","status":"READY","peered_with":%s}`, id, peers)
	})
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			result, err := c.execute(t.Context(), operationArgs{Operation: "ensure_vpc_peering", ID: "vpc-a", PeerVPCID: "vpc-b"})
			if err != nil {
				t.Error(err)
			} else if result.ID != "peer-1" {
				t.Errorf("peering ID = %q, want peer-1", result.ID)
			}
		})
	}
	wg.Wait()
	if posts != 2 {
		t.Fatalf("POST count = %d, want 2 without resubmission", posts)
	}
}

func TestPeeringWireContract(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			id := strings.TrimPrefix(r.URL.Path, "/vpc/v1/vpcs/")
			fmt.Fprintf(w, `{"id":%q,"org_id":"org-a","status":"READY"}`, id)
			return
		}
		if r.URL.Path != "/vpc/v1/vpc-peerings" {
			t.Errorf("wrong peering path: %s", r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["vpc1_id"] != "vpc-a" || body["vpc2_id"] != "vpc-b" {
			t.Errorf("wrong pair: %v", body)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"peering_id":"peer-1","vpc1_id":"vpc-a","vpc2_id":"vpc-b","status":"PENDING"}`)
	})
	result, err := c.execute(t.Context(), operationArgs{Operation: "ensure_vpc_peering", ID: "vpc-a", PeerVPCID: "vpc-b"})
	if err != nil || result.ID != "peer-1" || result.Status != "PENDING" {
		t.Fatalf("result=%+v error=%v", result, err)
	}
}

const instanceJSON = `{"instance_type":"bare-metal-small","vpc_id":"vpc-1","fulfillment_strategy":"ALL_OR_NOTHING","security_groups":{"primary_network_interface":[],"gpu_network_interface":[]},"provisioning":{"profile_ref":"repair-profile"}}`

func TestInstanceSubmissionUsesConfiguredOwnerAndReturnsRequestID(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"id":"vpc-1","org_id":"org-a","status":"READY"}`)
			return
		}
		if r.URL.Path != "/compute/v1/requests" {
			t.Errorf("wrong compute path: %s", r.URL.Path)
		}
		var body struct {
			Owner        owner        `json:"owner"`
			Count        int          `json:"num_instances"`
			Type         string       `json:"instance_type"`
			Provisioning provisioning `json:"provisioning"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Owner.OrgID != "org-a" || body.Owner.UserID != "user-a" || body.Count != 1 || body.Provisioning.ProfileRef != "repair-profile" {
			t.Errorf("wrong request: %+v", body)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"request_id":"request-1","status":"PENDING"}`)
	})
	r, err := c.createInstance(t.Context(), instanceJSON)
	if err != nil || r.ID != "request-1" {
		t.Fatalf("result=%+v error=%v", r, err)
	}
	for _, payload := range []string{strings.TrimSuffix(instanceJSON, "}") + `,"owner":{"org_id":"other"}}`, instanceJSON + ` {}`, strings.TrimSuffix(instanceJSON, "}") + `,"num_instances":2}`} {
		if _, err := c.createInstance(t.Context(), payload); err == nil {
			t.Fatalf("accepted invalid payload: %s", payload)
		}
	}
}

func TestClientRejectsRedirectsAndDoesNotEchoErrorBodies(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Location", "/redirect")
				w.WriteHeader(status)
				fmt.Fprint(w, "sensitive-response")
			})
			_, err := c.execute(t.Context(), operationArgs{Operation: "get_vpc", ID: "vpc-1"})
			if err == nil || strings.Contains(err.Error(), "sensitive-response") || calls != 1 {
				t.Fatalf("error=%v calls=%d", err, calls)
			}
		})
	}
}

func TestReadRejectsCrossTenantComputeResources(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"instance_id":"instance-1","owner":{"org_id":"other"},"status":"RUNNING"}`)
	})
	if _, err := c.getComputeResource(t.Context(), "get_instance", "instance-1"); err == nil {
		t.Fatal("accepted foreign instance")
	}
}

func TestConfigurationAndBindings(t *testing.T) {
	cfg := ModuleConfig{VPCURL: "https://api.example.test/vpc", ComputeURL: "https://api.example.test/compute", OrgID: "org-a", SSATokenURL: "https://auth.example.test/token", ClientID: "client", ClientSecretPath: "/not-read-at-construction", Scope: "compute"}
	m, err := NewModule(&cfg, worker.NewMockWorker())
	if err != nil {
		t.Fatal(err)
	}
	bindings := m.ToStarDict(nil, nil)
	for _, name := range []string{"ensure_vpc", "ensure_tenant_operations_vpc", "wait_for_vpc", "ensure_vpc_peering", "create_instance", "wait_for_request", "get_instance"} {
		if _, ok := bindings[name]; !ok {
			t.Errorf("missing binding %s", name)
		}
	}
	bad := cfg
	bad.VPCURL = "http://api.example.test"
	if err := bad.Validate(); err == nil {
		t.Fatal("accepted plaintext credential destination")
	}
	bad = cfg
	bad.RequestTimeout = "-1s"
	if err := bad.Validate(); err == nil {
		t.Fatal("accepted negative timeout")
	}
}

func TestActivityTimeoutsCoverTokenAndAPISequence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request time.Duration
		attempt time.Duration
		total   time.Duration
	}{
		{"short", time.Second, 13 * time.Second, 5 * time.Minute},
		{"default", 30 * time.Second, 245 * time.Second, 735 * time.Second},
		{"maximum", 5 * time.Minute, 40*time.Minute + 5*time.Second, 120*time.Minute + 15*time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := activityTimeouts(tc.request)
			if got.StartToClose != tc.attempt || got.ScheduleToClose != tc.total {
				t.Fatalf("timeouts = %+v, want attempt=%v total=%v", got, tc.attempt, tc.total)
			}
		})
	}
}

func TestComputeSubmissionDoesNotRetryAndReadinessUsesWorkflowTimers(t *testing.T) {
	for _, submit := range []bool{true, false} {
		t.Run(fmt.Sprint(submit), func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			calls := 0
			activity := func(context.Context, operationArgs) (*Response, error) {
				calls++
				if submit {
					return nil, fmt.Errorf("response lost")
				}
				if calls == 1 {
					return &Response{ID: "vpc-1", Status: "PENDING"}, nil
				}
				return &Response{ID: "vpc-1", Status: "READY"}, nil
			}
			cfg := ModuleConfig{VPCURL: "https://api.example.test/vpc", ComputeURL: "https://api.example.test/compute", OrgID: "org-a", SSATokenURL: "https://auth.example.test/token", ClientID: "client", ClientSecretPath: "/not-read-at-construction", Scope: "compute"}
			m, err := NewModule(&cfg, worker.NewMockWorker())
			if err != nil {
				t.Fatal(err)
			}
			name := "launchlayer/resource"
			if submit {
				name = "launchlayer/submit_instance"
			}
			env.RegisterActivityWithOptions(activity, activitysdk.RegisterOptions{Name: name})
			env.ExecuteWorkflow(func(ctx workflow.Context) (*Response, error) {
				if submit {
					return m.submit(ctx, operationArgs{Operation: "create_instance"}).Get(ctx)
				}
				return m.wait(ctx, "get_vpc", "vpc-1", "", "READY", 3)
			})
			if submit {
				if calls != 1 || env.GetWorkflowError() == nil {
					t.Fatalf("calls=%d error=%v", calls, env.GetWorkflowError())
				}
			} else if calls != 2 || env.GetWorkflowError() != nil {
				t.Fatalf("calls=%d error=%v", calls, env.GetWorkflowError())
			}
		})
	}
}
