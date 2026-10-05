// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"encoding/json"
	"testing"
)

func returnNode(t *testing.T, returnType string, result any) *CallTreeNode {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"details": map[string]any{
			"result": result,
		},
	})
	if err != nil {
		t.Fatalf("marshal return event data: %v", err)
	}
	return &CallTreeNode{ReturnType: returnType, ReturnEventData: raw}
}

func TestParseInferredOutcome(t *testing.T) {
	tests := []struct {
		name   string
		result any
		want   string
	}{
		{name: "success exit code", result: []any{map[string]any{"exit_code": 0}}, want: InferredOutcomeSuccess},
		{name: "failure status", result: map[string]any{"status": "failed"}, want: InferredOutcomeFail},
		{name: "fractional exit code unknown", result: map[string]any{"exit_code": 1.5}, want: InferredOutcomeNotInferred},
		{name: "explicit error object", result: map[string]any{"error": map[string]any{"message": "boom"}}, want: InferredOutcomeFail},
		{name: "bare bool unknown", result: true, want: InferredOutcomeNotInferred},
		{name: "explicit tuple failure wins", result: []any{
			map[string]any{"status": "success"},
			map[string]any{"status": "failed"},
		}, want: InferredOutcomeFail},
		{name: "failure beats success", result: map[string]any{"success": true, "error": "validation failed"}, want: InferredOutcomeFail},
		{name: "err envelope", result: map[string]any{"type": "Err", "error": "api failed"}, want: InferredOutcomeFail},
		{name: "ok envelope nested failure", result: map[string]any{"type": "Ok", "value": map[string]any{"success": false}}, want: InferredOutcomeFail},
		{name: "ok envelope opaque value", result: map[string]any{"type": "Ok", "value": map[string]any{"hostname": "node-1"}}, want: InferredOutcomeSuccess},
		{name: "nil return unknown", result: []any{nil}, want: InferredOutcomeNotInferred},
		{name: "domain bool unknown", result: map[string]any{"IsRecidivist": true}, want: InferredOutcomeNotInferred},
		{name: "opaque err envelope unknown", result: map[string]any{"type": "Err"}, want: InferredOutcomeNotInferred},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseInferredOutcome(returnNode(t, EventFunctionReturn, tc.result))
			if got != tc.want {
				t.Fatalf("outcome = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestParseInferredOutcomeWorkflowContracts(t *testing.T) {
	tests := []struct {
		name   string
		result map[string]any
		want   string
	}{
		{name: "passed", result: map[string]any{"passed": false}, want: InferredOutcomeFail},
		{name: "healthy", result: map[string]any{"healthy": true}, want: InferredOutcomeSuccess},
		{name: "result bool", result: map[string]any{"result": false}, want: InferredOutcomeFail},
		{name: "ok", result: map[string]any{"ok": false}, want: InferredOutcomeFail},
		{name: "is_err", result: map[string]any{"is_err": true}, want: InferredOutcomeFail},
		{name: "result pass", result: map[string]any{"result": "PASS"}, want: InferredOutcomeSuccess},
		{name: "result fail", result: map[string]any{"result": "FAIL"}, want: InferredOutcomeFail},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseInferredOutcome(returnNode(t, EventFunctionReturn, tc.result))
			if got != tc.want {
				t.Fatalf("outcome = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestParseInferredOutcomeFunctionError(t *testing.T) {
	got := parseInferredOutcome(&CallTreeNode{
		ReturnType:      EventFunctionError,
		ReturnEventData: json.RawMessage(`{"details":{"error":"boom"}}`),
	})
	if got != InferredOutcomeFail {
		t.Fatalf("outcome = %s, want %s", got, InferredOutcomeFail)
	}
}
