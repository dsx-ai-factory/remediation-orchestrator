// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package atlassian

import (
	"context"
	"fmt"
	"net/http"

	v3 "github.com/ctreminiom/go-atlassian/v2/jira/v3"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"github.com/ctreminiom/go-atlassian/v2/service"
)

func ExpressionEvaluateTyped[T any](ctx context.Context, client service.Connector, expressionContext map[string]any, expression string) (T, *models.ResponseScheme, error) {
	version := 3
	if _, ok := client.(*v3.Client); !ok {
		version = 2
	}
	req, err := client.NewRequest(ctx, http.MethodPost, fmt.Sprintf("/rest/api/%d/expression/evaluate", version), "application/json",
		map[string]any{
			"context":    expressionContext,
			"expression": expression,
		})
	if err != nil {
		return *new(T), nil, err
	}

	type retval struct {
		Value T `json:"value,omitempty"  yaml:"value,omitempty"  toml:"value,omitempty"`
	}
	var out retval
	// Forward resp on error so callers can read the Jira body via
	// ErrorFromResponse; without it 4xx collapses to ErrBadRequest with no
	// detail.
	resp, err := client.Call(req, &out)
	if err != nil {
		return *new(T), resp, err
	}
	return out.Value, resp, nil
}

func ExpressionEvaluate(ctx context.Context, client service.Connector, expressionContext map[string]any, expression string, out any) (resp *models.ResponseScheme, err error) {
	version := 3
	if _, ok := client.(*v3.Client); !ok {
		version = 2
	}
	req, err := client.NewRequest(ctx, http.MethodPost, fmt.Sprintf("/rest/api/%d/expression/evaluate", version), "application/json",
		map[string]any{
			"context":    expressionContext,
			"expression": expression,
		})
	if err != nil {
		return nil, err
	}

	type retval struct {
		Value any `json:"value,omitempty"  yaml:"value,omitempty"  toml:"value,omitempty"`
	}
	wrapper := retval{
		Value: out,
	}
	// Same resp-on-error rationale as ExpressionEvaluateTyped above.
	resp, err = client.Call(req, &wrapper)
	return resp, err
}
