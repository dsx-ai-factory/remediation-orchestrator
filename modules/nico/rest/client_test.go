// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicorest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/rest/bindings"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

type testRESTClient struct {
	do func(context.Context, string, string, url.Values, any) (*http.Response, error)
}

func (c testRESTClient) Do(ctx context.Context, method, path string, query url.Values, body any) (*http.Response, error) {
	return c.do(ctx, method, path, query, body)
}

func TestClientSerializationAndResponseErrors(t *testing.T) {
	c := testRESTClient{do: func(_ context.Context, method, path string, query url.Values, body any) (*http.Response, error) {
		if path != "nico/resource/name%2Fwith%3Fspecial" {
			t.Errorf("path was not escaped: %s", path)
		}
		if query.Encode() != "flag=false&tags=first&tags=second" {
			t.Errorf("query serialization: %s", query.Encode())
		}
		if got := string(body.(json.RawMessage)); got != `{"count":9007199254740993}` {
			t.Errorf("request body lost precision: %s", got)
		}

		switch method {
		case http.MethodPost:
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(`{"id":"created"}`))}, nil
		case http.MethodDelete:
			return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
		default:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`[]`))}, nil
		}
	}}
	op := bindings.Operation{Name: "create", Method: "POST", Path: "/v2/org/{org}/nico/resource/{id}", Parameters: []bindings.Parameter{{Name: "id", In: "path"}, {Name: "tags", In: "query", Explode: true}, {Name: "flag", In: "query"}}, Responses: map[string]*bindings.Schema{"201": {Kind: "object"}}}
	args := activityRequest{DataHall: "selected-hall", Request: json.RawMessage(`{"id":"name/with?special","tags":["first","second"],"flag":false,"body":{"count":9007199254740993}}`)}
	result, err := invoke(t.Context(), c, op, args)
	if err != nil || result.StatusCode != 201 {
		t.Fatalf("create=%v, %v", result, err)
	}

	op.Method = "DELETE"
	op.Responses = map[string]*bindings.Schema{"204": {Kind: "null"}}
	result, err = invoke(t.Context(), c, op, args)
	if err != nil || result.StatusCode != 204 || string(result.Data) != "null" {
		t.Fatalf("delete=%v, %v", result, err)
	}

	op.Method = "GET"
	op.Paginated = true
	op.Responses = map[string]*bindings.Schema{"200": {Kind: "array"}}
	if _, err := invoke(t.Context(), c, op, args); err == nil || !strings.Contains(err.Error(), "X-Pagination") {
		t.Fatalf("missing pagination header error=%v", err)
	}
}

func TestConstructionDefersClientResolution(t *testing.T) {
	calls := 0
	resolveClient := func(string) (RESTClient, error) {
		calls++
		return nil, fmt.Errorf("connection unavailable")
	}
	routeDataHall := func(_ workflow.Context, dataHall string) (string, error) {
		calls++
		return dataHall, nil
	}
	_, err := NewModule(workertest.NewRecordingWorker(), resolveClient, routeDataHall)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("construction made %d routing or client-resolution calls", calls)
	}
	if _, err := NewModule(workertest.NewRecordingWorker(), nil, routeDataHall); err == nil {
		t.Fatal("nil client resolver accepted")
	}
	if _, err := NewModule(workertest.NewRecordingWorker(), resolveClient, nil); err == nil {
		t.Fatal("nil data-hall router accepted")
	}
}

func TestClientUsesNativePaginationParameters(t *testing.T) {
	catalog, err := bindings.NewCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var op bindings.Operation
	for _, candidate := range catalog.Operations {
		if !strings.HasPrefix(candidate.Path, "/v2/org/{org}/") {
			t.Errorf("operation %s is not organization scoped: %s", candidate.Name, candidate.Path)
		}
		if candidate.Name == "get_all_machine" {
			op = candidate
		}
	}
	if op.Name == "" {
		t.Fatal("missing generated get_all_machine operation")
	}

	for _, tc := range []struct {
		name      string
		fields    map[string]any
		wantQuery string
	}{
		{name: "server defaults", fields: map[string]any{"siteId": "site-1"}, wantQuery: "siteId=site-1"},
		{name: "explicit pagination", fields: map[string]any{"siteId": "site-1", "pageNumber": json.Number("3"), "pageSize": json.Number("20"), "orderBy": "ID_DESC"}, wantQuery: "orderBy=ID_DESC&pageNumber=3&pageSize=20&siteId=site-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := json.Marshal(tc.fields)
			if err != nil {
				t.Fatal(err)
			}

			path, query := requestParameters(op, tc.fields)
			if path != "nico/machine" || query.Encode() != tc.wantQuery {
				t.Errorf("path=%s, query=%s; want %s", path, query.Encode(), tc.wantQuery)
			}

			after, err := json.Marshal(tc.fields)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Errorf("request fields changed from %s to %s", before, after)
			}
		})
	}
}
