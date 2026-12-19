// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

func TestValidationNodeHealthHistory(t *testing.T) {
	record := &results.NodeHealthHistory{
		ID:               42,
		DatacenterNodeID: "SN-1",
		Health:           results.NodeHealthFailed,
		OccurredAt:       time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC),
	}
	const recordJSON = `{"id":42,"datacenter_node_id":"SN-1","health":"failed","occurred_at":"2026-12-18T00:00:00Z"}`

	tests := []struct {
		name      string
		params    ValidationNodeHealthHistoryParams
		page      screentest.NodeHealthHistoryPage
		wantQuery url.Values
		wantText  string
	}{
		{
			name:      "check defaults",
			page:      screentest.NodeHealthHistoryPage{Data: []*results.NodeHealthHistory{record}, NextOffsetID: 42, HasMore: true},
			wantQuery: url.Values{},
			wantText:  `{"data":[` + recordJSON + `],"has_more":true,"next_offset_id":42}`,
		},
		{
			name:      "last page has a null next_offset_id",
			params:    ValidationNodeHealthHistoryParams{OffsetID: 41, Limit: intPtr(1000)},
			page:      screentest.NodeHealthHistoryPage{Data: []*results.NodeHealthHistory{record}, NextOffsetID: 42},
			wantQuery: url.Values{"offsetId": {"41"}, "limit": {"1000"}},
			wantText:  `{"data":[` + recordJSON + `],"has_more":false,"next_offset_id":null}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &mockValidationReader{health: tt.page}
			res, _, err := handleValidationNodeHealthHistory(reader)(context.Background(), nil, &tt.params)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			wantCall := validationCall{method: "NodeHealthHistory", query: tt.wantQuery}
			if !reflect.DeepEqual(reader.call, wantCall) {
				t.Errorf("reader call = %+v, want %+v", reader.call, wantCall)
			}
			if text := toolResultText(t, res); text != tt.wantText {
				t.Errorf("result = %s, want %s", text, tt.wantText)
			}
		})
	}

	t.Run("null arguments use the defaults", func(t *testing.T) {
		reader := &mockValidationReader{health: screentest.NodeHealthHistoryPage{Data: []*results.NodeHealthHistory{}}}
		if _, _, err := handleValidationNodeHealthHistory(reader)(context.Background(), nil, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantCall := validationCall{method: "NodeHealthHistory", query: url.Values{}}
		if !reflect.DeepEqual(reader.call, wantCall) {
			t.Errorf("reader call = %+v, want %+v", reader.call, wantCall)
		}
	})

	t.Run("limit 0 goes to the module, which rejects it", func(t *testing.T) {
		wantErr := errors.New("invalid limit: must be at least 1")
		reader := &mockValidationReader{err: wantErr}
		_, _, err := handleValidationNodeHealthHistory(reader)(context.Background(), nil, &ValidationNodeHealthHistoryParams{Limit: intPtr(0)})
		if !errors.Is(err, wantErr) {
			t.Fatalf("error = %v, want %v", err, wantErr)
		}
		wantCall := validationCall{method: "NodeHealthHistory", query: url.Values{"limit": {"0"}}}
		if !reflect.DeepEqual(reader.call, wantCall) {
			t.Errorf("reader call = %+v, want %+v", reader.call, wantCall)
		}
	})

	t.Run("negative offset_id", func(t *testing.T) {
		reader := &mockValidationReader{}
		_, _, err := handleValidationNodeHealthHistory(reader)(context.Background(), nil, &ValidationNodeHealthHistoryParams{OffsetID: -1})
		if err == nil || err.Error() != "offset_id must be 0 or more" {
			t.Fatalf("error = %v, want offset_id must be 0 or more", err)
		}
		if reader.call.method != "" {
			t.Errorf("reader called with %+v, want no call", reader.call)
		}
	})
}

func TestValidationNodeHealthHistoryParams_SchemaLimits(t *testing.T) {
	field, ok := reflect.TypeFor[ValidationNodeHealthHistoryParams]().FieldByName("Limit")
	if !ok {
		t.Fatal("ValidationNodeHealthHistoryParams has no field Limit")
	}
	description := field.Tag.Get("jsonschema")
	for _, want := range []string{
		fmt.Sprintf("from 1 to %d.", screentest.MaxNodeHealthHistoryLimit),
		fmt.Sprintf("Default %d.", screentest.DefaultNodeHealthHistoryLimit),
	} {
		if !strings.Contains(description, want) {
			t.Errorf("Limit description = %q, want it to contain %q", description, want)
		}
	}
}
