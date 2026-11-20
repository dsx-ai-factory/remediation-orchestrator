// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package akamai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

const capacityHostJSON = `{"uuid":"host-a","region":"us-east","health_change_dt":"2026-01-01T10:00:00","gpu_count":8,"is_healthy":false,"is_spare":false,"in_use":true,"sku":"test-gpu","linode_id":42,"vpc":[{"vpc_id":5,"label":"test-vpc","subnet_id":6,"type":"vpc"}]}`

// Capacity uses a different envelope from inventory, which requires results metadata.
func capacityPageJSON(hosts string, page, pages int) string {
	return fmt.Sprintf(`{"data":[%s],"page":%d,"pages":%d}`, hosts, page, pages)
}

func TestCapacityDecode(t *testing.T) {
	unassigned := strings.ReplaceAll(strings.ReplaceAll(capacityHostJSON, `"in_use":true`, `"in_use":false`), `"linode_id":42`, `"linode_id":null`)
	unassigned = strings.ReplaceAll(unassigned, `[{"vpc_id":5,"label":"test-vpc","subnet_id":6,"type":"vpc"}]`, `null`)
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"assigned unhealthy", capacityPageJSON(capacityHostJSON, 1, 2), true},
		{"unassigned", capacityPageJSON(unassigned, 1, 1), true},
		{"empty zero pages", capacityPageJSON("", 1, 0), true},
		{"empty one page", capacityPageJSON("", 1, 1), true},
		{"wrong page", capacityPageJSON(capacityHostJSON, 2, 2), false},
		{"past end", capacityPageJSON(capacityHostJSON, 1, 0), false},
		{"empty multi page", capacityPageJSON("", 1, 2), false},
		{"duplicate host", capacityPageJSON(capacityHostJSON+","+capacityHostJSON, 1, 1), false},
		{"wrong region", capacityPageJSON(strings.ReplaceAll(capacityHostJSON, "us-east", "us-west"), 1, 1), false},
		{"missing data", `{"page":1,"pages":1}`, false},
		{"null data", `{"data":null,"page":1,"pages":1}`, false},
		{"string pagination", `{"data":[],"page":"1","pages":"1"}`, false},
		{"null host", capacityPageJSON("null", 1, 1), false},
		{"missing uuid", capacityPageJSON(strings.ReplaceAll(capacityHostJSON, `"uuid":"host-a",`, ""), 1, 1), false},
		{"missing linode id", capacityPageJSON(strings.ReplaceAll(capacityHostJSON, `"linode_id":42,`, ""), 1, 1), false},
		{"in-use without id", capacityPageJSON(strings.ReplaceAll(capacityHostJSON, `"linode_id":42`, `"linode_id":null`), 1, 1), false},
		{"invalid id", capacityPageJSON(strings.ReplaceAll(capacityHostJSON, `"linode_id":42`, `"linode_id":0`), 1, 1), false},
		{"string id", capacityPageJSON(strings.ReplaceAll(capacityHostJSON, `"linode_id":42`, `"linode_id":"42"`), 1, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := decodeCapacityPage(request{Region: "us-east", Page: 1}, []byte(tc.body))
			if !tc.valid {
				errorType(t, err, "ProviderContractError")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "assigned unhealthy" {
				h := p.Items[0]
				if h.IsHealthy || h.IsSpare || !h.InUse || h.LinodeID == nil || *h.LinodeID != 42 || len(h.VPC) != 1 || h.VPC[0].Label != "test-vpc" || h.HealthChangeDT != "2026-01-01T10:00:00" || h.GPUCount != 8 || h.SKU != "test-gpu" {
					t.Fatalf("host fields not preserved: %+v", h)
				}
			}
			if tc.name == "unassigned" && (p.Items[0].LinodeID != nil || p.Items[0].VPC == nil || len(p.Items[0].VPC) != 0) {
				t.Fatal("unassigned fields not preserved")
			}
		})
	}
	// Missing flags must not turn a malformed response into an unhealthy host.
	for _, field := range []string{"is_healthy", "is_spare", "in_use"} {
		for _, value := range []string{"missing", "null", `"false"`, "0"} {
			t.Run(field+"/"+value, func(t *testing.T) {
				var host map[string]any
				if err := json.Unmarshal([]byte(capacityHostJSON), &host); err != nil {
					t.Fatal(err)
				}
				if value == "missing" {
					delete(host, field)
				} else {
					host[field] = json.RawMessage(value)
				}
				b, err := json.Marshal(host)
				if err != nil {
					t.Fatal(err)
				}
				_, err = decodeCapacityPage(request{Region: "us-east", Page: 1}, []byte(capacityPageJSON(string(b), 1, 1)))
				errorType(t, err, "ProviderContractError")
			})
		}
	}
}

func TestCapacityCredentialsAndRequest(t *testing.T) {
	for _, action := range []string{"list_capacity_hosts", "get_instance", "get_capacity_host"} {
		t.Run(action, func(t *testing.T) {
			c := testClient(func(r *http.Request) (*http.Response, error) {
				host, token, path, body := "capacity.example.com", "capacity-only", "/capacity?page=2&region=us-east", capacityPageJSON(capacityHostJSON, 2, 2)
				if action == "get_instance" {
					host, token, path, body = "api.linode.com", "test-token", "/v4/linode/instances/42", instanceJSON
				}
				if action == "get_capacity_host" {
					path, body = "/capacity/host-a", capacityHostJSON
				}
				if r.Method != "GET" || r.URL.Host != host || r.URL.RequestURI() != path || r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("request used wrong origin, path, or credentials")
				}
				return response(200, body), nil
			})
			c.config.CapacityBaseURL = "https://capacity.example.com"
			c.config.CapacityToken = "capacity-only"
			_, err := c.attempt(t.Context(), request{Action: action, Region: "us-east", Page: 2, InstanceID: 42, HostUUID: "host-a"})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, tc := range []struct {
		name, region, token, kind string
		page                      int64
	}{
		{"disabled", "us-east", "", "NotConfigured", 1},
		{"empty region", "", "capacity-only", "InvalidArgument", 1},
		{"query injection", "us-east&region=other", "capacity-only", "InvalidArgument", 1},
		{"invalid page", "us-east", "capacity-only", "InvalidArgument", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(func(*http.Request) (*http.Response, error) {
				t.Error("invalid request reached HTTP")
				return response(500, ""), nil
			})
			c.config.CapacityToken = tc.token
			_, err := c.attempt(t.Context(), request{Action: "list_capacity_hosts", Region: tc.region, Page: tc.page})
			errorType(t, err, tc.kind)
		})
	}
}

func TestCapacityHTTPFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		kind   string
	}{{401, "PermissionDenied"}, {403, "PermissionDenied"}, {429, "RateLimited"}, {503, "ProviderUnavailable"}} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			c := testClient(func(*http.Request) (*http.Response, error) {
				return response(tc.status, "private provider response"), nil
			})
			c.config.CapacityToken = "capacity-only"
			_, err := c.attempt(t.Context(), request{Action: "list_capacity_hosts", Region: "us-east", Page: 1})
			errorType(t, err, tc.kind)
			if strings.Contains(err.Error(), "private provider response") {
				t.Fatal("provider body exposed")
			}
		})
	}
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed capacity redirect") }))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, http.StatusFound) }))
	defer source.Close()
	c := newAPIClient((ModuleConfig{Token: "linode-only", CapacityToken: "capacity-only", CapacityBaseURL: source.URL}).WithDefaults())
	_, err := c.attempt(t.Context(), request{Action: "list_capacity_hosts", Region: "us-east", Page: 1})
	errorType(t, err, "ProviderRejected")
}

func TestCapacityOnboarding(t *testing.T) {
	cfg, err := modules.ParseModuleInput(ModuleName, json.RawMessage(`{"token":"linode-only","capacity_token":"capacity-only","capacity_base_url":"https://capacity.example.com/"}`))
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.(*ModuleConfig)
	if c.CapacityToken != "capacity-only" || c.CapacityBaseURL != "https://capacity.example.com" {
		t.Fatal("capacity form payload not preserved")
	}
	desc, _ := modules.GetModuleConfigDescriptor(ModuleName)
	for _, g := range desc.FieldGroups {
		for _, r := range g.Rows {
			for _, f := range r.Fields {
				if f.JSONPath == "capacity_base_url" && (f.Placeholder != defaultCapacityBaseURL || f.Required) {
					t.Error("incorrect capacity endpoint form default")
				}
				if f.JSONPath == "capacity_token" && (f.Placeholder != "{env:AKAMAI_CAPACITY_TOKEN}" || f.Required) {
					t.Error("incorrect capacity token form")
				}
			}
		}
	}
	for _, endpoint := range []string{"http://example.com", "https://user:pass@example.com", "https://example.com?q=1", "https://example.com#fragment", "/relative"} {
		if (ModuleConfig{Token: "test", CapacityBaseURL: endpoint}).Validate() == nil {
			t.Errorf("invalid endpoint accepted: %s", endpoint)
		}
	}
	for _, token := range []string{" ", "test\r\nvalue"} {
		if (ModuleConfig{Token: "test", CapacityToken: token}).Validate() == nil {
			t.Error("invalid capacity token accepted")
		}
	}
	if got := (ModuleConfig{Token: "test"}).WithDefaults(); got.CapacityBaseURL != defaultCapacityBaseURL || got.CapacityToken != "" {
		t.Fatal("incorrect capacity defaults")
	}
}

func TestCapacityWorkflowBinding(t *testing.T) {
	m, err := NewModule(&ModuleConfig{Token: "test"}, worker.NewMockWorker())
	if err != nil {
		t.Fatal(err)
	}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule(ModuleName, scriptrt.ModuleFunc(m.Doc(), m.ToStarDict, m.StarTypes()...))))
	session, err := rt.LoadScript(&scriptrt.Script{Name: "capacity.star", Contents: `
def main():
    first = akamai.list_capacity_hosts(region="us-east")
    second = akamai.list_capacity_hosts(region="us-east", page=first.pages, params={"sku": "test-gpu"})
    host = second.items[0]
    if first.page != 1 or second.page != 2 or host.is_healthy or host.is_spare or not host.in_use:
        fail("capacity health or pagination lost")
    same = akamai.get_capacity_host(host.uuid, params={"future_filter": "value &/+"})
    if same.uuid != host.uuid:
        fail("host lookup changed identity")
    return "%s:%s:%s" % (host.uuid, host.linode_id, host.vpc[0].label)
`})
	if err != nil {
		t.Fatal(err)
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	calls := 0
	active := workflowModule(env, func(_ context.Context, r request) (*result, error) {
		calls++
		if r.Action == "get_capacity_host" {
			if r.HostUUID != "host-a" || r.Params["future_filter"] != "value &/+" {
				return nil, fmt.Errorf("host lookup arguments lost")
			}
			return decodeResponse(r, []byte(capacityHostJSON))
		}
		if r.Page == 2 && r.Params["sku"] != "test-gpu" {
			return nil, fmt.Errorf("capacity params lost")
		}
		if r.Action != "list_capacity_hosts" || r.Region != "us-east" || r.Page != int64(max(1, calls-1)) {
			return nil, fmt.Errorf("unexpected capacity request")
		}
		if calls == 1 {
			return nil, temporal.NewApplicationError("provider temporarily unavailable", "ProviderUnavailable")
		}
		return decodeResponse(r, []byte(capacityPageJSON(capacityHostJSON, calls-1, 2)))
	})
	*m = *active
	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		f, e := session.GetGlobal("main")
		if e != nil {
			return "", e
		}
		v, e := scriptrt.ExecuteFn(ctx, rt, f.(*starlark.Function), nil)
		if e != nil {
			return "", e
		}
		var out string
		e = v.Get(&out)
		return out, e
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatal(err)
	}
	if got != "host-a:42:test-vpc" || calls != 4 {
		t.Fatalf("result=%s calls=%d", got, calls)
	}
}

func TestCapacityHostLookup(t *testing.T) {
	for _, tc := range []struct{ name, body, kind string }{
		{"direct host", capacityHostJSON, ""},
		{"missing object", `{}`, "ProviderContractError"},
		{"null object", `null`, "ProviderContractError"},
		{"array instead of object", `[` + capacityHostJSON + `]`, "ProviderContractError"},
		{"unsupported hosts envelope", `{"hosts":[` + capacityHostJSON + `]}`, "ProviderContractError"},
		{"unsupported data envelope", `{"data":[` + capacityHostJSON + `]}`, "ProviderContractError"},
		{"mismatched identity", strings.ReplaceAll(capacityHostJSON, "host-a", "host-b"), "ProviderContractError"},
		{"missing health flag", strings.ReplaceAll(capacityHostJSON, `"is_healthy":false,`, ""), "ProviderContractError"},
		{"string health flag", strings.ReplaceAll(capacityHostJSON, `"is_healthy":false`, `"is_healthy":"false"`), "ProviderContractError"},
		{"unassigned host", strings.ReplaceAll(strings.ReplaceAll(capacityHostJSON, `"in_use":true`, `"in_use":false`), `"linode_id":42`, `"linode_id":null`), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := decodeResponse(request{Action: "get_capacity_host", HostUUID: "host-a"}, []byte(tc.body))
			if tc.kind != "" {
				errorType(t, err, tc.kind)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if v.CapacityHost.UUID != "host-a" || v.CapacityHost.IsHealthy {
				t.Fatal("lookup fields lost")
			}
			if tc.name == "unassigned host" && v.CapacityHost.LinodeID != nil {
				t.Fatal("unassigned lookup acquired a Linode ID")
			}
		})
	}
}

func TestCapacityParameters(t *testing.T) {
	for _, action := range []string{"list_capacity_hosts", "get_capacity_host"} {
		t.Run(action, func(t *testing.T) {
			c := testClient(func(r *http.Request) (*http.Response, error) {
				query := r.URL.Query()
				if query.Get("future_filter") != "value &/+?=é" || len(query["future_filter"]) != 1 {
					t.Fatal("query value did not round trip")
				}
				if action == "list_capacity_hosts" {
					if query.Get("region") != "us-east" || query.Get("page") != "1" || len(query) != 3 {
						t.Fatal("explicit pagination or scope changed")
					}
					return response(200, capacityPageJSON(capacityHostJSON, 1, 1)), nil
				}
				if r.URL.EscapedPath() != "/capacity/host-a" || len(query) != 1 {
					t.Fatal("lookup path or query changed")
				}
				return response(200, capacityHostJSON), nil
			})
			c.config.CapacityToken = "capacity-only"
			_, err := c.attempt(t.Context(), request{Action: action, Region: "us-east", Page: 1, HostUUID: "host-a", Params: map[string]string{"future_filter": "value &/+?=é"}})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, key := range []string{"region", "page", "Region", ""} {
		_, err := (request{Action: "list_capacity_hosts", Region: "us-east", Page: 1, Params: map[string]string{key: "other"}}).spec()
		errorType(t, err, "InvalidArgument")
	}
	for _, uuid := range []string{"", "..", "a/b", "a\\b", " leading", "trailing ", "a\n"} {
		_, err := (request{Action: "get_capacity_host", HostUUID: uuid}).spec()
		errorType(t, err, "InvalidArgument")
	}
	c := testClient(func(*http.Request) (*http.Response, error) {
		t.Error("unconfigured lookup reached HTTP")
		return response(500, ""), nil
	})
	_, err := c.attempt(t.Context(), request{Action: "get_capacity_host", HostUUID: "host-a"})
	errorType(t, err, "NotConfigured")
}

func TestCapacityLookupNotFound(t *testing.T) {
	c := testClient(func(*http.Request) (*http.Response, error) {
		return response(http.StatusNotFound, `{"error":"not found"}`), nil
	})
	c.config.CapacityToken = "capacity-only"
	_, err := c.attempt(t.Context(), request{Action: "get_capacity_host", HostUUID: "host-a"})
	errorType(t, err, "NotFound")
}
