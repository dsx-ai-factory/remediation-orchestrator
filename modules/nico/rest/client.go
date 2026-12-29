// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicorest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

func (m *Module) invoke(ctx context.Context, client RESTClient, op bindings.Operation, args activityRequest) (*activityResponse, error) {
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
		return nil, fmt.Errorf("nico.rest.%s: request failed", op.Name)
	}
	defer response.Body.Close()

	return m.decodeActivityResponse(op, response)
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

func (m *Module) decodeActivityResponse(op bindings.Operation, response *http.Response) (*activityResponse, error) {
	responseSchema, ok := op.ResponseSchemas[strconv.Itoa(response.StatusCode)]
	if !ok {
		return nil, fmt.Errorf("nico.rest.%s: HTTP %d", op.Name, response.StatusCode)
	}

	result := &activityResponse{StatusCode: response.StatusCode, Data: json.RawMessage("null")}
	if responseSchema.Kind != "null" {
		decoder := json.NewDecoder(response.Body)
		if !m.redactor.Enabled() {
			if err := decoder.Decode(&result.Data); err != nil {
				return nil, fmt.Errorf("nico.rest.%s: invalid JSON response", op.Name)
			}
		} else {
			decoder.UseNumber()
			var data any
			if err := decoder.Decode(&data); err != nil {
				return nil, fmt.Errorf("nico.rest.%s: invalid JSON response", op.Name)
			}
			m.redactResponse(data, responseSchema)
			encoded, err := json.Marshal(data)
			if err != nil {
				return nil, fmt.Errorf("nico.rest.%s: cannot encode response", op.Name)
			}
			result.Data = encoded
		}
	}

	if op.Paginated {
		pagination, err := NewPaginationMetadataFromHeader(response.Header.Get("X-Pagination"))
		if err != nil {
			return nil, fmt.Errorf("nico.rest.%s: invalid X-Pagination", op.Name)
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

// Walk the payload itself so unmodeled properties still receive global rules.
func (m *Module) redactResponse(data any, schema *bindings.Schema) {
	owner := ""
	if schema != nil && schema.Ref != "" {
		owner = schema.Ref
		schema = m.catalog.Schemas[owner]
	}
	if schema == nil {
		schema = &bindings.Schema{}
	}
	// A nullable object may name its declaring type only inside a union.
	for _, group := range [][]*bindings.Schema{schema.AllOf, schema.OneOf, schema.AnyOf} {
		for _, branch := range group {
			if branch.Kind != "null" {
				m.redactResponse(data, branch)
			}
		}
	}
	switch value := data.(type) {
	case []any:
		for _, item := range value {
			m.redactResponse(item, schema.Items)
		}
	case map[string]any:
		for key, child := range value {
			if m.redactor.Matches(owner, key) {
				delete(value, key)
				continue
			}
			field := schema.Properties[key]
			if field == nil {
				field = schema.Additional
			}
			m.redactResponse(child, field)
		}
	}
}
