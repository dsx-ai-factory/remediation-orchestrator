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
	"math"
	"strings"
)

func parseInferredOutcome(node *CallTreeNode) string {
	if node == nil {
		return InferredOutcomeNotInferred
	}
	if node.ReturnType == EventFunctionError {
		return InferredOutcomeFail
	}
	if node.ReturnType == "" || node.ReturnType == EventFunctionRunning {
		return InferredOutcomeNotInferred
	}

	raw := extractRawResult(node.ReturnEventData)
	if raw == nil {
		return InferredOutcomeNotInferred
	}
	return parseRawInferredOutcome(raw)
}

func parseRawInferredOutcome(raw json.RawMessage) string {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return InferredOutcomeNotInferred
	}
	return inferredOutcomeFromValue(parsed)
}

func extractRawResult(data json.RawMessage) json.RawMessage {
	if len(data) == 0 {
		return nil
	}
	var envelope struct {
		Details struct {
			Result json.RawMessage `json:"result"`
		} `json:"details"`
	}
	if json.Unmarshal(data, &envelope) != nil || len(envelope.Details.Result) == 0 {
		return nil
	}
	return envelope.Details.Result
}

func inferredOutcomeFromValue(value any) string {
	switch v := value.(type) {
	case nil:
		return InferredOutcomeNotInferred
	case bool:
		return InferredOutcomeNotInferred
	case map[string]any:
		return inferredOutcomeFromMap(v)
	case []any:
		return inferredOutcomeFromArray(v)
	}
	return InferredOutcomeNotInferred
}

func inferredOutcomeFromMap(m map[string]any) string {
	if inferred := inferredOutcomeFromResultEnvelope(m); inferred != InferredOutcomeNotInferred {
		return inferred
	}
	return strongestInferredOutcome(
		strongestFieldInferredOutcome(m, inferredOutcomeFromExitCode, "exit_code", "exit_status", "exitCode"),
		strongestFieldInferredOutcome(m, inferredOutcomeFromStatus, "status", "result"),
		strongestFieldInferredOutcome(m, inferredOutcomeFromBool, "Success", "success", "passed", "healthy", "ok", "result"),
		strongestFieldInferredOutcome(m, inferredOutcomeFromInverseBool, "is_err"),
		strongestFieldInferredOutcome(m, inferredOutcomeFromError, "error", "error_msg"),
	)
}

func inferredOutcomeFromResultEnvelope(m map[string]any) string {
	typ, ok := m["type"].(string)
	if !ok {
		return InferredOutcomeNotInferred
	}
	switch typ {
	case "Err":
		if _, ok := m["error"]; ok {
			return InferredOutcomeFail
		}
	case "Ok":
		value, ok := m["value"]
		if !ok {
			return InferredOutcomeNotInferred
		}
		if inferred := inferredOutcomeFromValue(value); inferred != InferredOutcomeNotInferred {
			return inferred
		}
		return InferredOutcomeSuccess
	}
	return InferredOutcomeNotInferred
}

func inferredOutcomeFromArray(values []any) string {
	if len(values) == 0 {
		return InferredOutcomeNotInferred
	}
	if len(values) == 1 {
		return inferredOutcomeFromValue(values[0])
	}
	return explicitInferredOutcomeFromArray(values)
}

func explicitInferredOutcomeFromArray(values []any) string {
	var sawSuccess bool
	for _, value := range values {
		m, ok := value.(map[string]any)
		if !ok {
			return InferredOutcomeNotInferred
		}
		switch inferredOutcomeFromMap(m) {
		case InferredOutcomeFail:
			return InferredOutcomeFail
		case InferredOutcomeSuccess:
			sawSuccess = true
		default:
			return InferredOutcomeNotInferred
		}
	}
	if sawSuccess {
		return InferredOutcomeSuccess
	}
	return InferredOutcomeNotInferred
}

type mapFieldInferredOutcome func(map[string]any, string) string

func strongestFieldInferredOutcome(m map[string]any, parse mapFieldInferredOutcome, keys ...string) string {
	sawSuccess := false
	for _, key := range keys {
		switch parse(m, key) {
		case InferredOutcomeFail:
			return InferredOutcomeFail
		case InferredOutcomeSuccess:
			sawSuccess = true
		}
	}
	if sawSuccess {
		return InferredOutcomeSuccess
	}
	return InferredOutcomeNotInferred
}

func strongestInferredOutcome(values ...string) string {
	sawSuccess := false
	for _, inferred := range values {
		switch inferred {
		case InferredOutcomeFail:
			return InferredOutcomeFail
		case InferredOutcomeSuccess:
			sawSuccess = true
		}
	}
	if sawSuccess {
		return InferredOutcomeSuccess
	}
	return InferredOutcomeNotInferred
}

func inferredOutcomeFromExitCode(m map[string]any, key string) string {
	if code, ok := intFromMap(m, key); ok {
		if code == 0 {
			return InferredOutcomeSuccess
		}
		return InferredOutcomeFail
	}
	return InferredOutcomeNotInferred
}

func inferredOutcomeFromStatus(m map[string]any, key string) string {
	if status, ok := m[key].(string); ok {
		switch strings.ToUpper(status) {
		case "PASS", "PASSED", "OK", "SUCCESS", "SUCCEEDED", "COMPLETED":
			return InferredOutcomeSuccess
		case "FAIL", "FAILED", "ERROR", "ERRORED":
			return InferredOutcomeFail
		}
	}
	return InferredOutcomeNotInferred
}

func inferredOutcomeFromBool(m map[string]any, key string) string {
	if s, ok := m[key].(bool); ok {
		if s {
			return InferredOutcomeSuccess
		}
		return InferredOutcomeFail
	}
	return InferredOutcomeNotInferred
}

func inferredOutcomeFromInverseBool(m map[string]any, key string) string {
	if s, ok := m[key].(bool); ok {
		if s {
			return InferredOutcomeFail
		}
		return InferredOutcomeSuccess
	}
	return InferredOutcomeNotInferred
}

func inferredOutcomeFromError(m map[string]any, key string) string {
	switch errVal := m[key].(type) {
	case string:
		if errVal != "" {
			return InferredOutcomeFail
		}
	case bool:
		if errVal {
			return InferredOutcomeFail
		}
	case map[string]any:
		if len(errVal) > 0 {
			return InferredOutcomeFail
		}
	case []any:
		if len(errVal) > 0 {
			return InferredOutcomeFail
		}
	}
	return InferredOutcomeNotInferred
}

func intFromMap(m map[string]any, key string) (int, bool) {
	v, ok := m[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	}
	return 0, false
}
