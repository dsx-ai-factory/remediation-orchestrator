// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicorest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/common"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/rest/bindings"
)

// RESTClient executes requests relative to the configured NICo organization.
// The selected connection owns authentication and transport.
type RESTClient interface {
	Do(context.Context, string, string, url.Values, any) (*http.Response, error)
}

func invoke(ctx context.Context, client RESTClient, op bindings.Operation, args activityRequest) (*activityResponse, error) {
	var requestFields map[string]any
	decoder := json.NewDecoder(bytes.NewReader(args.Request))
	decoder.UseNumber()
	if err := decoder.Decode(&requestFields); err != nil {
		return nil, fmt.Errorf("nico.rest: decode activity request: %w", err)
	}

	fields, err := common.ExpandSecretPlaceholders(ctx, requestFields)
	if err != nil {
		return nil, err
	}

	path, query := requestParameters(op, fields)
	var body any
	if value, ok := fields["body"]; ok {
		encoded, encodeErr := json.Marshal(value)
		if encodeErr != nil {
			return nil, fmt.Errorf("nico.rest: encode request body: %w", encodeErr)
		}
		body = json.RawMessage(encoded)
	}

	response, err := client.Do(ctx, op.Method, path, query, body)
	if err != nil {
		return nil, fmt.Errorf("nico.rest.%s: %w", op.Name, err)
	}
	defer response.Body.Close()

	return decodeActivityResponse(op, response)
}

func requestParameters(op bindings.Operation, fields map[string]any) (string, url.Values) {
	path := strings.TrimPrefix(op.Path, "/v2/org/{org}/")
	query := url.Values{}

	for _, parameter := range op.Parameters {
		value, ok := fields[parameter.Name]
		if !ok {
			continue
		}
		if parameter.In == "path" {
			path = strings.ReplaceAll(path, "{"+parameter.Name+"}", url.PathEscape(fmt.Sprint(value)))
			continue
		}

		setQueryParameter(query, parameter, value)
	}

	return path, query
}

func decodeActivityResponse(op bindings.Operation, response *http.Response) (*activityResponse, error) {
	responseSchema, ok := op.ResponseSchemas[strconv.Itoa(response.StatusCode)]
	if !ok {
		details, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return nil, fmt.Errorf("nico.rest.%s: HTTP %d: %s", op.Name, response.StatusCode, strings.TrimSpace(string(details)))
	}

	result := &activityResponse{StatusCode: response.StatusCode, Data: json.RawMessage("null")}
	if responseSchema.Kind != "null" {
		decoder := json.NewDecoder(response.Body)
		if err := decoder.Decode(&result.Data); err != nil {
			return nil, fmt.Errorf("nico.rest.%s: decode response: %w", op.Name, err)
		}
	}

	if op.Paginated {
		pagination, err := NewPaginationMetadataFromHeader(response.Header.Get("X-Pagination"))
		if err != nil {
			return nil, fmt.Errorf("nico.rest.%s: %w", op.Name, err)
		}
		result.Pagination = pagination
	}

	return result, nil
}

func setQueryParameter(query url.Values, p bindings.Parameter, value any) {
	if list, ok := value.([]any); ok {
		values := make([]string, len(list))
		for i, v := range list {
			values[i] = fmt.Sprint(v)
		}
		if p.Explode {
			query[p.Name] = values
		} else {
			query.Set(p.Name, strings.Join(values, ","))
		}
	} else {
		query.Set(p.Name, fmt.Sprint(value))
	}
}
