// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicorest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/common"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/rest/bindings"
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
	op := bindings.Operation{Name: "create", Method: "POST", Path: "/v2/org/{org}/nico/resource/{id}", Parameters: []bindings.Parameter{{Name: "id", In: "path"}, {Name: "tags", In: "query", Explode: true}, {Name: "flag", In: "query"}}, ResponseSchemas: map[string]*bindings.Schema{"201": {Kind: "object"}}}
	args := activityRequest{DataHall: "selected-hall", Request: json.RawMessage(`{"id":"name/with?special","tags":["first","second"],"flag":false,"body":{"count":9007199254740993}}`)}
	m := Module{catalog: &bindings.Catalog{}}
	result, err := m.invoke(t.Context(), c, op, args)
	if err != nil || result.StatusCode != 201 {
		t.Fatalf("create=%v, %v", result, err)
	}

	op.Method = "DELETE"
	op.ResponseSchemas = map[string]*bindings.Schema{"204": {Kind: "null"}}
	result, err = m.invoke(t.Context(), c, op, args)
	if err != nil || result.StatusCode != 204 || string(result.Data) != "null" {
		t.Fatalf("delete=%v, %v", result, err)
	}

	op.Method = "GET"
	op.Paginated = true
	op.ResponseSchemas = map[string]*bindings.Schema{"200": {Kind: "array"}}
	if _, err := m.invoke(t.Context(), c, op, args); err == nil || !strings.Contains(err.Error(), "X-Pagination") {
		t.Fatalf("missing pagination header error=%v", err)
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

func TestRESTActivityRedaction(t *testing.T) {
	catalog, err := bindings.NewCatalog()
	if err != nil {
		t.Fatal(err)
	}
	r, err := common.NewRedactor([]string{"ExpectedMachine.chassis_serial_number", "*_credential"})
	if err != nil {
		t.Fatal(err)
	}
	m := Module{catalog: catalog, redactor: r}
	for _, op := range catalog.Operations {
		if op.Name != "get_all_expected_machine" {
			continue
		}
		const body = `[{"chassisSerialNumber":"synthetic-serial","bmcPassword":"synthetic-password","name":"node-01","extra":[{"customCredential":"synthetic-key","id":9007199254740993}]}]`
		response := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
		response.Header.Set("X-Pagination", `{"pageNumber":1,"pageSize":10,"total":1}`)
		result, decodeErr := m.decodeActivityResponse(op, response)
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		data := string(result.Data)
		if strings.Contains(data, "synthetic-serial") || strings.Contains(data, "synthetic-key") || !strings.Contains(data, "synthetic-password") || !strings.Contains(data, "node-01") || !strings.Contains(data, "9007199254740993") {
			t.Errorf("unexpected activity result: %s", data)
		}
		disabled, disableErr := common.NewRedactor([]string{})
		if disableErr != nil {
			t.Fatal(disableErr)
		}
		m.redactor = disabled
		response.Body = io.NopCloser(strings.NewReader(body))
		unfiltered, decodeErr := m.decodeActivityResponse(op, response)
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		for _, value := range []string{"synthetic-password", "synthetic-serial", "synthetic-key"} {
			if !strings.Contains(string(unfiltered.Data), value) {
				t.Errorf("missing %s with redaction disabled", value)
			}
		}
		response.StatusCode = 503
		response.Body = io.NopCloser(strings.NewReader("synthetic-secret"))
		if _, statusErr := m.decodeActivityResponse(op, response); statusErr == nil || strings.Contains(statusErr.Error(), "synthetic-secret") || !strings.Contains(statusErr.Error(), "HTTP 503") {
			t.Errorf("unexpected error: %v", statusErr)
		}
		return
	}
	t.Fatal("missing generated operation")
}

func TestRESTTokenRedaction(t *testing.T) {
	r, ruleErr := common.NewRedactor([]string{"registration_token", "image_auth_token"})
	if ruleErr != nil {
		t.Fatal(ruleErr)
	}
	m := Module{catalog: &bindings.Catalog{}, redactor: r}
	for _, tt := range []struct{ schema, field string }{{"Site", "registrationToken"}, {"OperatingSystem", "imageAuthToken"}} {
		op := bindings.Operation{ResponseSchemas: map[string]*bindings.Schema{"200": {Ref: tt.schema}}}
		body := `{"` + tt.field + `":"synthetic-token","nextPageToken":"continue"}`
		result, err := m.decodeActivityResponse(op, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
		if err != nil {
			t.Fatal(err)
		}
		if string(result.Data) != `{"nextPageToken":"continue"}` {
			t.Errorf("%s: unexpected response %s", tt.schema, result.Data)
		}
	}
}
