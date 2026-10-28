// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package common_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/common"
)

func TestSecretNamesFromRequest(t *testing.T) {
	request := map[string]any{
		"password": "{secret:BMC_PASSWORD}",
		"nested": map[string]any{
			"authorization": "Bearer {secret:API_TOKEN}",
		},
		"items": []any{"{secret:BMC_PASSWORD}", "plain"},
	}
	names, err := common.SecretNamesFromRequest(request)
	if err != nil {
		t.Fatalf("common.SecretNamesFromRequest() error = %v", err)
	}
	if expected := []string{"API_TOKEN", "BMC_PASSWORD"}; !slices.Equal(names, expected) {
		t.Errorf("common.SecretNamesFromRequest() = %v, expected %v", names, expected)
	}
}

func TestSecretNamesFromRequestRejectsMalformedPlaceholder(t *testing.T) {
	_, err := common.SecretNamesFromRequest(map[string]any{"password": "{secret:NOT CLOSED"})
	if err == nil || !strings.Contains(err.Error(), "malformed secret placeholder") {
		t.Fatalf("common.SecretNamesFromRequest() error = %v, expected malformed placeholder error", err)
	}
}

func TestExpandSecretPlaceholdersPreservesRequest(t *testing.T) {
	request := map[string]any{
		"nested": map[string]any{"value": "original"},
		"items":  []any{map[string]any{"count": json.Number("9007199254740993")}, true, nil},
	}
	expanded, err := common.ExpandSecretPlaceholders(context.Background(), request)
	if err != nil {
		t.Fatalf("ExpandSecretPlaceholders() error = %v", err)
	}
	if !reflect.DeepEqual(expanded, request) {
		t.Fatalf("ExpandSecretPlaceholders() = %v, expected %v", expanded, request)
	}

	expanded["nested"].(map[string]any)["value"] = "changed"
	expanded["items"].([]any)[0].(map[string]any)["count"] = json.Number("0")
	expanded["items"].([]any)[1] = false
	if request["nested"].(map[string]any)["value"] != "original" ||
		request["items"].([]any)[0].(map[string]any)["count"] != json.Number("9007199254740993") ||
		request["items"].([]any)[1] != true {
		t.Fatalf("expansion shares mutable values with request: %v", request)
	}
}

func TestExpandSecretPlaceholdersNilRequest(t *testing.T) {
	expanded, err := common.ExpandSecretPlaceholders(context.Background(), nil)
	if err != nil || expanded != nil {
		t.Fatalf("ExpandSecretPlaceholders(nil) = %v, %v; expected nil, nil", expanded, err)
	}
}

func TestExpandSecretPlaceholdersErrors(t *testing.T) {
	for _, tt := range []struct {
		name  string
		value string
		want  string
	}{
		{name: "malformed", value: "{secret:NOT CLOSED", want: "malformed secret placeholder; expected {secret:NAME}"},
		{name: "outside activity", value: "{secret:API_TOKEN}", want: `secret "API_TOKEN": secrets may only be retrieved from activity context`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request := map[string]any{"items": []any{tt.value}}
			_, err := common.ExpandSecretPlaceholders(context.Background(), request)
			want := `field "items": item 0: ` + tt.want
			if err == nil || err.Error() != want {
				t.Fatalf("ExpandSecretPlaceholders() error = %v, expected %q", err, want)
			}
		})
	}
}
