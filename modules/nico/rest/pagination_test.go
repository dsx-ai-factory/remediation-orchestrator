// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicorest_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/sdk/converter"

	nicorest "github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/rest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestNewPaginationMetadataFromHeader(t *testing.T) {
	orderBy := "ID_ASC"
	emptyOrderBy := ""

	for _, tc := range []struct {
		name   string
		header string
		want   nicorest.PaginationMetadata
	}{
		{
			name:   "first page with ordering",
			header: `{"pageNumber":1,"pageSize":20,"total":30,"orderBy":"ID_ASC"}`,
			want: nicorest.PaginationMetadata{
				PageNumber: 1, PageSize: 20, Total: 30, OrderBy: &orderBy, HasNext: true,
			},
		},
		{
			name:   "partial last page with absent ordering",
			header: `{"pageNumber":2,"pageSize":20,"total":30}`,
			want:   nicorest.PaginationMetadata{PageNumber: 2, PageSize: 20, Total: 30},
		},
		{
			name:   "full last page with null ordering",
			header: `{"pageNumber":2,"pageSize":20,"total":40,"orderBy":null}`,
			want:   nicorest.PaginationMetadata{PageNumber: 2, PageSize: 20, Total: 40},
		},
		{
			name:   "explicit empty ordering",
			header: `{"pageNumber":1,"pageSize":20,"total":1,"orderBy":""}`,
			want:   nicorest.PaginationMetadata{PageNumber: 1, PageSize: 20, Total: 1, OrderBy: &emptyOrderBy},
		},
		{
			name:   "one item after current page",
			header: `{"pageNumber":2,"pageSize":20,"total":41}`,
			want:   nicorest.PaginationMetadata{PageNumber: 2, PageSize: 20, Total: 41, HasNext: true},
		},
		{
			name:   "empty inventory",
			header: `{"pageNumber":1,"pageSize":20,"total":0}`,
			want:   nicorest.PaginationMetadata{PageNumber: 1, PageSize: 20},
		},
		{
			name:   "page beyond inventory",
			header: `{"pageNumber":3,"pageSize":20,"total":30}`,
			want:   nicorest.PaginationMetadata{PageNumber: 3, PageSize: 20, Total: 30},
		},
		{
			name:   "total retains integer precision",
			header: `{"pageNumber":2,"pageSize":100,"total":9007199254740993}`,
			want:   nicorest.PaginationMetadata{PageNumber: 2, PageSize: 100, Total: 9007199254740993, HasNext: true},
		},
		{
			name:   "maximum total avoids arithmetic overflow",
			header: `{"pageNumber":1,"pageSize":100,"total":9223372036854775807}`,
			want:   nicorest.PaginationMetadata{PageNumber: 1, PageSize: 100, Total: 9223372036854775807, HasNext: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := nicorest.NewPaginationMetadataFromHeader(tc.header)
			if err != nil {
				t.Fatal(err)
			}

			if got == nil || !reflect.DeepEqual(*got, tc.want) {
				t.Fatalf("NewPaginationMetadataFromHeader()=%+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestNewPaginationMetadataFromHeaderRejectsInvalidValues(t *testing.T) {
	for _, tc := range []struct {
		name, header, wantError string
	}{
		{"missing header", "", "missing or invalid X-Pagination"},
		{"malformed JSON", `{`, "missing or invalid X-Pagination"},
		{"wrong JSON shape", `[]`, "missing or invalid X-Pagination"},
		{"null header", `null`, "invalid X-Pagination values"},
		{"empty object", `{}`, "invalid X-Pagination values"},
		{"missing page", `{"pageSize":20,"total":30}`, "invalid X-Pagination values"},
		{"missing size", `{"pageNumber":1,"total":30}`, "invalid X-Pagination values"},
		{"zero page", `{"pageNumber":0,"pageSize":20,"total":30}`, "invalid X-Pagination values"},
		{"negative page", `{"pageNumber":-1,"pageSize":20,"total":30}`, "invalid X-Pagination values"},
		{"zero size", `{"pageNumber":1,"pageSize":0,"total":30}`, "invalid X-Pagination values"},
		{"negative size", `{"pageNumber":1,"pageSize":-1,"total":30}`, "invalid X-Pagination values"},
		{"negative total", `{"pageNumber":1,"pageSize":20,"total":-1}`, "invalid X-Pagination values"},
		{"string page", `{"pageNumber":"1","pageSize":20,"total":30}`, "missing or invalid X-Pagination"},
		{"fractional size", `{"pageNumber":1,"pageSize":1.5,"total":30}`, "missing or invalid X-Pagination"},
		{"overflowing total", `{"pageNumber":1,"pageSize":20,"total":9223372036854775808}`, "missing or invalid X-Pagination"},
		{"non-string ordering", `{"pageNumber":1,"pageSize":20,"total":30,"orderBy":1}`, "missing or invalid X-Pagination"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := nicorest.NewPaginationMetadataFromHeader(tc.header)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error=%v, want %s", err, tc.wantError)
			}
			if got != nil {
				t.Fatalf("invalid header returned metadata: %+v", got)
			}
		})
	}
}

func TestPaginationMetadataAsRecordFields(t *testing.T) {
	orderBy := "ID_ASC"
	emptyOrderBy := ""
	for _, tc := range []struct {
		name     string
		metadata *nicorest.PaginationMetadata
		want     map[string]any
	}{
		{
			name: "absent metadata",
		},
		{
			name: "ordered page with large total",
			metadata: &nicorest.PaginationMetadata{
				PageNumber: 2, PageSize: 100, Total: 9007199254740993, OrderBy: &orderBy, HasNext: true,
			},
			want: map[string]any{
				"page_number": int64(2), "page_size": int64(100), "total": int64(9007199254740993), "order_by": "ID_ASC", "has_next": true,
			},
		},
		{
			name:     "absent ordering on final page",
			metadata: &nicorest.PaginationMetadata{PageNumber: 3, PageSize: 20, Total: 45},
			want: map[string]any{
				"page_number": int64(3), "page_size": int64(20), "total": int64(45), "order_by": nil, "has_next": false,
			},
		},
		{
			name:     "explicit empty ordering",
			metadata: &nicorest.PaginationMetadata{PageNumber: 1, PageSize: 100, OrderBy: &emptyOrderBy},
			want: map[string]any{
				"page_number": int64(1), "page_size": int64(100), "total": int64(0), "order_by": "", "has_next": false,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.metadata.AsRecordFields(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("AsRecordFields()=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestPaginationMetadataTemporalSerialization(t *testing.T) {
	orderBy := "ID_ASC"
	want := nicorest.PaginationMetadata{
		PageNumber: 2, PageSize: 100, Total: 9007199254740993, OrderBy: &orderBy, HasNext: true,
	}
	dataConverter := converter.GetDefaultDataConverter()
	payload, err := dataConverter.ToPayload(want)
	if err != nil {
		t.Fatal(err)
	}
	var got nicorest.PaginationMetadata
	if err := dataConverter.FromPayload(payload, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Temporal round trip=%+v, want %+v", got, want)
	}
}

func TestPaginationRequestFieldsAndOmission(t *testing.T) {
	runtime, _ := runtimeWithREST(t, testConfig("https://nico.example.test"))
	repl := scriptrt.NewREPLSession(runtime, nil)

	for _, tc := range []struct {
		name, constructor, wantJSON string
	}{
		{
			name:        "omitted fields",
			constructor: `nico.rest.GetAllMachineRequest()`,
			wantJSON:    `{}`,
		},
		{
			name:        "native names and values",
			constructor: `nico.rest.GetAllMachineRequest(pageNumber=3, pageSize=20, orderBy="ID_DESC")`,
			wantJSON:    `{"orderBy":"ID_DESC","pageNumber":3,"pageSize":20}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, _, err := repl.Execute(tc.constructor)
			if err != nil {
				t.Fatal(err)
			}
			request, err := scriptrt.FromStarValue(value)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tc.wantJSON {
				t.Errorf("request=%s, want %s", encoded, tc.wantJSON)
			}
		})
	}
}
