// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt/docstring"
)

func ParseReturnType(fn *starlark.Function) string {
	fnDocstring := fn.Doc()
	parsed := docstring.Parse(fnDocstring)
	returnType := parsed.ReturnsType()
	return returnType
}

func ValidateType(result any, returnType string) error {
	switch v := result.(type) {
	case int:
		if returnType != "int64" && returnType != "int" {
			return fmt.Errorf("expected %s, got int", returnType)
		}
	case int64:
		if returnType != "int64" && returnType != "int" {
			return fmt.Errorf("expected %s, got int64", returnType)
		}
	case float64:
		if returnType != "float64" && returnType != "float" {
			return fmt.Errorf("expected %s, got float64", returnType)
		}
	case string:
		if returnType != "string" {
			return fmt.Errorf("expected %s, got string", returnType)
		}
	case bool:
		if returnType != "bool" {
			return fmt.Errorf("expected %s, got bool", returnType)
		}
	case map[any]any, map[string]any:
		if returnType != "dict" {
			return fmt.Errorf("expected %s, got dict", returnType)
		}
	case []any:
		if returnType != "list" && returnType != "tuple" {
			return fmt.Errorf("expected %s, got list", returnType)
		}
	default:
		return fmt.Errorf("expected %s, got unsupported return type %s", returnType, v)
	}
	return nil
}
