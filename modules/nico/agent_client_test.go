// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay"
	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel/metric/noop"
)

type agentRelayTestTokenSource string

func (s agentRelayTestTokenSource) Token(context.Context) (string, error) { return string(s), nil }

func TestAgentRESTClientDoJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/v1/relay/rest" {
			t.Errorf("path = %q, want /v1/relay/rest", r.URL.Path)
		}
		var request relayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode relay request: %v", err)
		}
		if request.APIVersion != relayAPIVersion || request.TargetService != nicoRESTRelayTarget {
			t.Errorf("unexpected relay target: %#v", request)
		}
		if request.Method != http.MethodPatch || request.Path != "nico/machine/machine-1" {
			t.Errorf("unexpected relayed method/path: %s %s", request.Method, request.Path)
		}
		if got := request.Query["siteId"]; len(got) != 1 || got[0] != "site-1" {
			t.Errorf("query siteId = %v, want [site-1]", got)
		}
		if request.Headers["x-request-id"] != request.RequestID || request.RequestID == "" {
			t.Errorf("request ID headers = %#v, want matching non-empty ID", request.Headers)
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(relayResponse{
			RequestID:  request.RequestID,
			StatusCode: http.StatusOK,
			BodyJSON:   json.RawMessage(`{"id":"machine-1"}`),
		})
	}))
	defer server.Close()

	client := &agentRESTClient{endpoint: server.URL + "/v1/relay/rest", httpClient: server.Client()}
	var response Machine
	err := client.doJSON(
		context.Background(),
		http.MethodPatch,
		"nico/machine/machine-1",
		url.Values{"siteId": {"site-1"}},
		MachineLabelsUpdateRequest{},
		&response,
		http.StatusOK,
	)
	if err != nil {
		t.Fatalf("doJSON() error = %v", err)
	}
	if response.ID != "machine-1" {
		t.Errorf("response ID = %q, want machine-1", response.ID)
	}
}

func TestAgentRESTClientDoJSONNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request relayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode relay request: %v", err)
		}
		json.NewEncoder(w).Encode(relayResponse{
			RequestID:  request.RequestID,
			StatusCode: http.StatusNotFound,
			BodyJSON:   json.RawMessage(`{"message":"not found"}`),
		})
	}))
	defer server.Close()

	client := &agentRESTClient{endpoint: server.URL, httpClient: server.Client()}
	err := client.doJSON(context.Background(), http.MethodGet, "nico/machine/missing", nil, nil, nil, http.StatusOK)
	if _, ok := err.(*notFoundError); !ok {
		t.Fatalf("error type = %T, want *notFoundError: %v", err, err)
	}
}

func TestAgentRESTClientDoJSONAuthErrors(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		wantType   string
	}{
		{name: "unauthorized", statusCode: http.StatusUnauthorized, wantType: "unauthorized"},
		{name: "forbidden", statusCode: http.StatusForbidden, wantType: "forbidden"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request relayRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Fatalf("decode relay request: %v", err)
				}
				json.NewEncoder(w).Encode(relayResponse{
					RequestID:  request.RequestID,
					StatusCode: tt.statusCode,
					BodyJSON:   json.RawMessage(`{"message":"denied"}`),
				})
			}))
			defer server.Close()

			client := &agentRESTClient{endpoint: server.URL, httpClient: server.Client()}
			err := client.doJSON(context.Background(), http.MethodGet, "nico/machine/missing", nil, nil, nil, http.StatusOK)
			switch tt.wantType {
			case "unauthorized":
				if _, ok := err.(*unauthorizedError); !ok {
					t.Fatalf("error type = %T, want *unauthorizedError: %v", err, err)
				}
			case "forbidden":
				if _, ok := err.(*forbiddenError); !ok {
					t.Fatalf("error type = %T, want *forbiddenError: %v", err, err)
				}
			}
		})
	}
}

func TestAgentRESTClientContractWithAgentRelay(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		checkError func(*testing.T, error)
	}{
		{name: "success", statusCode: http.StatusOK, checkError: func(t *testing.T, err error) {
			t.Helper()
			if err != nil {
				t.Fatalf("doJSON() error = %v", err)
			}
		}},
		{name: "unauthorized", statusCode: http.StatusUnauthorized, checkError: wantAgentContractError[*unauthorizedError]},
		{name: "forbidden", statusCode: http.StatusForbidden, checkError: wantAgentContractError[*forbiddenError]},
		{name: "not found", statusCode: http.StatusNotFound, checkError: wantAgentContractError[*notFoundError]},
		{name: "conflict", statusCode: http.StatusConflict, checkError: wantAgentContractError[*conflictError]},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nicoServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("NICo method = %q, want GET", r.Method)
				}
				if r.URL.Path != "/nico/machine/machine-1" {
					t.Errorf("NICo path = %q, want /nico/machine/machine-1", r.URL.Path)
				}
				if got := r.URL.Query()["label"]; len(got) != 2 || got[0] != "first" || got[1] != "second" {
					t.Errorf("NICo query label = %q, want [first second]", got)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer agent-token" {
					t.Errorf("NICo Authorization = %q, want Agent token", got)
				}
				if r.Header.Get("X-Request-ID") == "" {
					t.Error("NICo X-Request-ID is empty")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte(`{"id":"machine-1"}`))
			}))
			t.Cleanup(nicoServer.Close)

			relayMetrics, err := agentrelay.NewMetrics(noop.NewMeterProvider())
			if err != nil {
				t.Fatalf("New Agent relay metrics: %v", err)
			}
			restExecutor, err := agentrelay.NewRESTExecutor(agentrelay.RESTConfig{
				NICoBaseURL: nicoServer.URL,
				Tokens:      agentRelayTestTokenSource("agent-token"),
				Metrics:     relayMetrics,
			})
			if err != nil {
				t.Fatalf("New Agent REST executor: %v", err)
			}
			relayHandler, err := agentrelay.NewRESTHandler(restExecutor, slogt.New(t), relayMetrics)
			if err != nil {
				t.Fatalf("New Agent REST handler: %v", err)
			}
			agentServer := httptest.NewServer(relayHandler)
			t.Cleanup(agentServer.Close)

			client := &agentRESTClient{endpoint: agentServer.URL + "/v1/relay/rest", httpClient: agentServer.Client()}
			var response Machine
			err = client.doJSON(
				context.Background(),
				http.MethodGet,
				"nico/machine/machine-1",
				url.Values{"label": {"first", "second"}},
				nil,
				&response,
				http.StatusOK,
			)
			tt.checkError(t, err)
			if tt.statusCode == http.StatusOK && response.ID != "machine-1" {
				t.Errorf("response ID = %q, want machine-1", response.ID)
			}
		})
	}
}

func wantAgentContractError[T error](t *testing.T, err error) {
	t.Helper()
	if _, ok := err.(T); !ok {
		t.Fatalf("error type = %T, want %T: %v", err, *new(T), err)
	}
}

func TestClientLookupMethodsRouteThroughAgent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request relayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode relay request: %v", err)
		}
		if request.Method != http.MethodGet || request.TargetService != nicoRESTRelayTarget {
			t.Errorf("relay request = %#v, want NICo GET", request)
		}

		response := relayResponse{RequestID: request.RequestID, StatusCode: http.StatusOK}
		switch request.Path {
		case "v2/org/test-org/nico/machine":
			// The caller's site is forwarded, not the connection's configured site-1.
			if got := request.Query["siteId"]; len(got) != 1 || got[0] != "caller-site" {
				t.Errorf("list siteId = %v, want [caller-site]", got)
			}
			if got := request.Query["pageSize"]; len(got) != 1 || got[0] != "100" {
				t.Errorf("list pageSize = %v, want [100]", got)
			}
			response.BodyJSON = json.RawMessage(`[{"id":"machine-1"}]`)
		case "v2/org/test-org/nico/machine/machine-1":
			response.BodyJSON = json.RawMessage(`{"id":"machine-1"}`)
		case "v2/org/test-org/nico/machine/machine-1/status-history":
			if got := request.Query["limit"]; len(got) != 1 || got[0] != "5" {
				t.Errorf("status-history limit = %v, want [5]", got)
			}
			response.BodyJSON = json.RawMessage(`[{"status":"Ready"}]`)
		default:
			t.Errorf("unexpected relayed path %q", request.Path)
			response.StatusCode = http.StatusNotFound
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Errorf("encode relay response: %v", err)
		}
	}))
	defer server.Close()

	client := newClient(&resolvedConfig{
		SiteID: "site-1",
		Org:    "test-org",
		AgentREST: &resolvedAgentRESTConfig{
			URL:           server.URL,
			TLSServerName: "agent.example.com",
		},
	}, nil)
	client.agent.httpClient = server.Client()

	machines, err := client.ListMachines(context.Background(), "caller-site")
	if err != nil || len(machines) != 1 || machines[0].ID != "machine-1" {
		t.Fatalf("ListMachines() = %#v, %v", machines, err)
	}
	machine, err := client.GetMachine(context.Background(), "machine-1")
	if err != nil || machine.ID != "machine-1" {
		t.Fatalf("GetMachine() = %#v, %v", machine, err)
	}
	history, err := client.StatusHistory(context.Background(), "machine-1", 5)
	if err != nil || len(history) != 1 || history[0].Status != "Ready" {
		t.Fatalf("StatusHistory() = %#v, %v", history, err)
	}
}

func TestClientVPCMutationsRouteThroughAgent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request relayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode relay request: %v", err)
		}
		if request.Method != http.MethodPost || request.TargetService != nicoRESTRelayTarget {
			t.Errorf("relay request = %#v, want NICo POST", request)
		}

		response := relayResponse{RequestID: request.RequestID, StatusCode: http.StatusCreated}
		switch request.Path {
		case "v2/org/test-org/nico/vpc":
			var body VPCCreateRequest
			if err := json.Unmarshal(request.BodyJSON, &body); err != nil {
				t.Fatalf("decode VPC request: %v", err)
			}
			if body.ID != testTenantOperationsVPCID || body.SiteID != testTenantOperationsSiteID {
				t.Errorf("VPC request = %#v", body)
			}
			response.BodyJSON = json.RawMessage(`{"id":"` + testTenantOperationsVPCID + `","siteId":"` + testTenantOperationsSiteID + `"}`)
		case "v2/org/test-org/nico/vpc-peering":
			var body VPCPeeringCreateRequest
			if err := json.Unmarshal(request.BodyJSON, &body); err != nil {
				t.Fatalf("decode VPC peering request: %v", err)
			}
			if body.VPC1ID != testMaestroVPCID || body.VPC2ID != testTenantOperationsVPCID || body.SiteID != testTenantOperationsSiteID {
				t.Errorf("VPC peering request = %#v", body)
			}
			response.BodyJSON = json.RawMessage(`{"id":"` + testPeeringID + `"}`)
		default:
			t.Errorf("unexpected relayed path %q", request.Path)
			response.StatusCode = http.StatusNotFound
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Errorf("encode relay response: %v", err)
		}
	}))
	defer server.Close()

	client := newClient(&resolvedConfig{
		SiteID: testTenantOperationsSiteID,
		Org:    "test-org",
		AgentREST: &resolvedAgentRESTConfig{
			URL:           server.URL,
			TLSServerName: "agent.example.com",
		},
	}, nil)
	client.agent.httpClient = server.Client()

	vpc, err := client.CreateVPC(context.Background(), VPCCreateRequest{
		ID: testTenantOperationsVPCID, Name: tenantOperationsVPCName, SiteID: testTenantOperationsSiteID,
	})
	if err != nil || vpc.ID != testTenantOperationsVPCID {
		t.Fatalf("CreateVPC() = %#v, %v", vpc, err)
	}
	peering, err := client.CreateVPCPeering(context.Background(), VPCPeeringCreateRequest{
		VPC1ID: testMaestroVPCID, VPC2ID: testTenantOperationsVPCID, SiteID: testTenantOperationsSiteID,
	})
	if err != nil || peering.ID != testPeeringID {
		t.Fatalf("CreateVPCPeering() = %#v, %v", peering, err)
	}
}

func TestClientRackTaskSubmissionRoutesThroughAgent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request relayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode relay request: %v", err)
		}
		if request.Method != http.MethodPatch || request.Path != "v2/org/test-org/nico/rack/rack-1/power" {
			t.Errorf("relayed request = %s %s, want PATCH v2/org/test-org/nico/rack/rack-1/power", request.Method, request.Path)
		}
		if len(request.BodyJSON) == 0 {
			t.Error("relayed task request has no body")
		}

		json.NewEncoder(w).Encode(relayResponse{
			RequestID:  request.RequestID,
			StatusCode: http.StatusOK,
			BodyJSON:   json.RawMessage(`{"taskIds":["task-1"]}`),
		})
	}))
	defer server.Close()

	client := newClient(&resolvedConfig{
		SiteID: "site-1",
		Org:    "test-org",
		AgentREST: &resolvedAgentRESTConfig{
			URL:           server.URL,
			TLSServerName: "agent.example.com",
		},
	}, nil)
	client.agent.httpClient = server.Client()

	taskID, err := client.PowerControlRack(context.Background(), PowerControlRackArgs{
		RackID: "rack-1",
		State:  PowerStateCycle,
	})
	if err != nil {
		t.Fatalf("PowerControlRack() error = %v", err)
	}
	if taskID != "task-1" {
		t.Errorf("task ID = %q, want task-1", taskID)
	}
}

func TestAgentRESTClientTaskSubmissionPreservesNICoStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request relayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode relay request: %v", err)
		}
		json.NewEncoder(w).Encode(relayResponse{
			RequestID:  request.RequestID,
			StatusCode: http.StatusTooManyRequests,
			BodyJSON:   json.RawMessage(`{"message":"busy"}`),
		})
	}))
	defer server.Close()

	client := &agentRESTClient{endpoint: server.URL, httpClient: server.Client()}
	_, err := client.submitTaskRequest(context.Background(), "power_control_rack", "nico/rack/rack-1/power", powerRequest{})
	responseErr, ok := err.(*httpResponseError)
	if !ok {
		t.Fatalf("error type = %T, want *httpResponseError: %v", err, err)
	}
	if responseErr.statusCode != http.StatusTooManyRequests {
		t.Errorf("status code = %d, want %d", responseErr.statusCode, http.StatusTooManyRequests)
	}
}
