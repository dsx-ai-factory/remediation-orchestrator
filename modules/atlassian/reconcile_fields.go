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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/araddon/dateparse"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"github.com/tidwall/gjson"
	"go.temporal.io/sdk/workflow"
)

const (
	MaxMultiLineTextLen  = 32767
	MaxSingleLineTextLen = 255
)

// reconcileComponentFieldVersion gates support for the "component" schema
// type. Histories recorded before it failed reconciliation for that type.
const reconcileComponentFieldVersion = "atlassian-reconcile-component-field"

func ReconcileFieldValue(ctx workflow.Context, value any, schema *models.RequestTypeJiraSchema, validValues []any) (any, error) {
	objectID := func(value any, key string) (any, error) {
		if _, isMap := value.(map[string]any); isMap {
			// if we get a map, assume they know what they're doing
			return value, nil
		}
		if m, ok := value.(map[any]any); ok {
			// there may have been a bad starlark.Dict conversion?
			// try to make it a map[string]any so it is json-able.
			newvalue := make(map[string]any, len(m))
			for _, k := range workflow.DeterministicKeysFunc(m, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) }) {
				s, ok := k.(string)
				if !ok {
					return nil, fmt.Errorf("receieved map[any]any with non-string key %v", k)
				}
				newvalue[s] = m[k]
			}
			return newvalue, nil
		}
		width := MaxMultiLineTextLen
		if schema.System == "summary" {
			width = MaxSingleLineTextLen
		}
		// otherwise, create a map with what we have.
		v, err := CoerceToString(value, width)
		if err != nil {
			return "", err
		}
		return map[string]any{
			key: v,
		}, nil
	}

	valid := func(value any) (any, error) {
		if len(validValues) == 0 {
			return value, nil
		}
		for _, v := range validValues {
			switch t := v.(type) {
			case *models.RequestTypeFieldValueScheme:
				if t.Label == value || t.Value == value {
					// jira sm returns valid values using a particular type.
					// the keys need to be translated when creating the fields.
					// NOTE: this does not work for cascading field values.
					return map[string]any{
						"id":    t.Value,
						"value": t.Label,
					}, nil
				}
			case map[string]any:
				if t["id"] == value || t["name"] == value || t["label"] == value || t["value"] == value {
					return t, nil
				}
			default:
				if t == value {
					return t, nil
				}
			}
		}
		return nil, errors.New("value was not in the list of valid values")
	}

	toSchemaValue := func(schemaType string, value any) (any, error) {
		switch schemaType {
		case "cmdb-object-field":
			return objectID(value, "id")
		case "comments-page":
			return CoerceToComment(value)
		case "component":
			if workflow.GetVersion(ctx, reconcileComponentFieldVersion, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
				break
			}
			return objectID(value, "name")
		case "date":
			t, err := CoerceToDateTime(value)
			if err != nil {
				return nil, fmt.Errorf("could not coerce value to date: %w", err)
			}
			return t.Format("2006-01-02"), nil
		case "datetime":
			t, err := CoerceToDateTime(value)
			if err != nil {
				return nil, fmt.Errorf("could not coerce value to date: %w", err)
			}
			return t.Format(time.RFC3339), nil
		case "issuelink":
		case "issuetype":
		case "number":
			n, err := CoerceToNumber(value)
			if err != nil {
				return nil, fmt.Errorf("could not coerce value to number: %w", err)
			}
			return n, nil
		case "option":
			return objectID(value, "value")
		case "priority":
			return objectID(value, "name")
		case "project":
			return objectID(value, "key")
		case "resolution":
			return objectID(value, "name")
		case "sd-customerrequesttype":
			return objectID(value, "key")
		case "sd-request-lang":
		case "string":
			width := MaxMultiLineTextLen
			if schema.System == "summary" {
				width = MaxSingleLineTextLen
			}
			return CoerceToString(value, width)
		case "timetracking":
		case "user":
			return objectID(value, "name")
		}
		return nil, fmt.Errorf("could not reconcile schema type %q", schemaType)
	}

	// if the field had a list of valid values, then make sure that we only
	// use one of those.
	value, err := valid(value)
	if err != nil {
		return nil, err
	}

	// the schema type tells you how the value is to be formatted.
	// see: https://developer.atlassian.com/cloud/jira/service-desk/rest/intro/#fieldformats
	if schema.Type == "array" {
		value := CoerceToArray(value)

		eachElement := func(fn func(el any) (any, error)) ([]any, error) {
			v := reflect.ValueOf(value)
			var result []any
			for i := 0; i < v.Len(); i++ {
				item, err := fn(v.Index(i).Interface())
				if err != nil {
					return nil, err
				}
				result = append(result, item)
			}
			return result, nil
		}

		return eachElement(func(el any) (any, error) {
			// schema.Items is the type of each of the array elements
			return toSchemaValue(schema.Items, el)
		})
	}

	return toSchemaValue(schema.Type, value)
}

func CoerceToArray(value any) []any {
	if value == nil {
		return nil
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Array, reflect.Slice:
		result := make([]any, v.Len())
		for i := 0; i < v.Len(); i++ {
			result[i] = v.Index(i).Interface()
		}
		return result
	default:
		return []any{value}
	}
}

func CoerceToString(value any, width int) (string, error) {
	switch val := value.(type) {
	case string:
		return TruncateString(val, width), nil
	case *string:
		return TruncateString(*val, width), nil
	default:
		v := reflect.ValueOf(val)
		switch v.Kind() {
		case reflect.Array, reflect.Slice:
			return "", errors.New("cannot coerce array to string")
		case reflect.Map:
			return "", errors.New("cannot coerce map to string")
		default:
			return TruncateString(fmt.Sprint(value), width), nil
		}
	}
}

func TruncateString(text string, width int) string {
	if width < 1 {
		return text
	}

	if len(text) <= width {
		return text
	}
	if width <= 3 {
		return text[:width]
	}
	return text[:width-3] + "..."
}

func CoerceToDateTime(value any) (time.Time, error) {
	switch v := value.(type) {
	case time.Time:
		return v, nil
	case int:
		return time.Unix(int64(v), 0), nil
	case int64:
		return time.Unix(v, 0), nil
	case float64:
		return time.Unix(int64(v), 0), nil
	default:
		s, err := CoerceToString(value, 0)
		if err != nil {
			return time.Time{}, err
		}
		tm, err := dateparse.ParseAny(s)
		if err != nil {
			return tm, fmt.Errorf("failed to parse time value: %w", err)
		}
		return tm, nil
	}
}

func CoerceToDuration(value any) (time.Duration, error) {
	switch v := value.(type) {
	case time.Duration:
		return v, nil
	case int:
		return time.Duration(int64(v)), nil
	case int64:
		return time.Duration(v), nil
	case float64:
		return time.Duration(int64(v)), nil
	default:
		if value == nil {
			return time.Duration(0), nil
		}
		s, err := CoerceToString(value, 0)
		if err != nil {
			return time.Duration(0), err
		}
		tm, err := time.ParseDuration(s)
		if err != nil {
			return tm, fmt.Errorf("failed to parse duration value: %w", err)
		}
		return tm, nil
	}
}

func CoerceToNumber(value any) (float64, error) {
	switch v := value.(type) {
	case int8:
		return float64(v), nil
	case int32:
		return float64(v), nil
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case float32:
		return float64(v), nil
	case float64:
		return v, nil
	default:
		s, err := CoerceToString(value, 0)
		if err != nil {
			return 0, err
		}
		return strconv.ParseFloat(s, 64)
	}
}

func CoerceToComment(value any) (map[string]any, error) {
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Map:
		// assume this is formatted as a jira comment
		return CoerceToMap(value)
	default:
		c, err := CoerceToString(value, MaxMultiLineTextLen)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"body": map[string]any{
				"type":    "doc",
				"version": 1,
				"content": []map[string]any{
					{
						"type": "paragraph",
						"content": []map[string]any{
							{
								"type": "text",
								"text": c,
							},
						},
					},
				},
			},
		}, nil
	}
}

func CoerceToCommentScheme(value any) (*models.IssueCommentScheme, error) {
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Map:
		// assume this is formatted as a jira comment
		v, err := CoerceToMap(value)
		if err != nil {
			return nil, err
		}
		value = v
		fallthrough
	default:
		switch v := value.(type) {
		case map[string]any:
			return CoerceViaJSONTo[*models.IssueCommentScheme](v)
		case *models.IssueCommentScheme:
			return v, nil
		case *models.CommentNodeScheme:
			return &models.IssueCommentScheme{
				Body: v,
			}, nil
		case string:
			return &models.IssueCommentScheme{
				Body: &models.CommentNodeScheme{
					Type:    "doc",
					Version: 1,
					Content: []*models.CommentNodeScheme{
						{
							Type: "paragraph",
							Content: []*models.CommentNodeScheme{
								{
									Type: "text",
									Text: v,
								},
							},
						},
					},
				},
			}, nil
		default:
			c, err := CoerceToString(v, MaxMultiLineTextLen)
			if err != nil {
				return nil, err
			}
			return &models.IssueCommentScheme{
				Body: &models.CommentNodeScheme{
					Type:    "doc",
					Version: 1,
					Content: []*models.CommentNodeScheme{
						{
							Type: "paragraph",
							Content: []*models.CommentNodeScheme{
								{
									Type: "text",
									Text: c,
								},
							},
						},
					},
				},
			}, nil
		}
	}
}

func CoerceToCommentNode(value any) (*models.CommentNodeScheme, error) {
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Map:
		// assume this is formatted as a jira comment
		v, err := CoerceToMap(value)
		if err != nil {
			return nil, err
		}
		value = v
		fallthrough
	default:
		switch v := value.(type) {
		case map[string]any:
			return CoerceViaJSONTo[*models.CommentNodeScheme](v)
		case *models.CommentNodeScheme:
			return v, nil
		case string:
			return &models.CommentNodeScheme{
				Type:    "doc",
				Version: 1,
				Content: []*models.CommentNodeScheme{
					{
						Type: "paragraph",
						Content: []*models.CommentNodeScheme{
							{
								Type: "text",
								Text: v,
							},
						},
					},
				},
			}, nil
		default:
			c, err := CoerceToString(v, MaxMultiLineTextLen)
			if err != nil {
				return nil, err
			}
			return &models.CommentNodeScheme{
				Type:    "doc",
				Version: 1,
				Content: []*models.CommentNodeScheme{
					{
						Type: "paragraph",
						Content: []*models.CommentNodeScheme{
							{
								Type: "text",
								Text: c,
							},
						},
					},
				},
			}, nil
		}
	}
}

func WikiMarkupToCommentNode(markup string) (*models.CommentNodeScheme, error) {
	adf, err := WikiMarkupToADF(markup)
	if err != nil {
		return nil, fmt.Errorf("failed to convert wiki markup to ADF: %w", err)
	}
	return CoerceViaJSONTo[*models.CommentNodeScheme](adf)
}

// ApplyAttribution prepends attribution block(s), parsed from Jira wiki
// markup, to the top of body.Content. If body.Content already starts with
// the exact same block(s), the body is returned unchanged (idempotent for
// re-writes of an already-attributed comment).
//
// body is expected to be a "doc" root ADF node with Content containing the
// comment's block children. markup is whatever Jira wiki markup the caller
// wants rendered as the attribution; it may produce one or more blocks.
//
// Dedup caveat: reflect.DeepEqual compares the parsed attribution against
// what the destination currently has. If Jira normalizes stored ADF in a
// way that diverges from our WikiMarkupToADF output (reordered attribute
// maps, merged adjacent marks, etc.), the comparison can fail and a
// re-edit of an already-attributed comment will stack attributions. The
// sync flow does not currently re-edit synced comments, so this is a
// latent risk rather than an active bug.
func ApplyAttribution(body *models.CommentNodeScheme, markup string) (*models.CommentNodeScheme, error) {
	if body == nil || markup == "" {
		return body, nil
	}
	attr, err := WikiMarkupToCommentNode(markup)
	if err != nil {
		return nil, fmt.Errorf("failed to parse attribution markup: %w", err)
	}
	n := len(attr.Content)
	if n == 0 {
		return body, nil
	}
	if len(body.Content) >= n && reflect.DeepEqual(body.Content[:n], attr.Content) {
		return body, nil
	}
	body.Content = append(attr.Content, body.Content...)
	return body, nil
}

func CoerceToMap(value any) (map[string]any, error) {
	jsonb, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal value for coersion to map: %w", err)
	}
	var result map[string]any
	if err = json.Unmarshal(jsonb, &result); err != nil {
		return nil, fmt.Errorf("failed to unmarshal value for coersion to map: %w", err)
	}
	return result, nil
}

func CoerceViaJSONTo[T any](value any) (T, error) {
	var result T
	jsonb, err := json.Marshal(value)
	if err != nil {
		var zeroT T
		return zeroT, fmt.Errorf("failed to marshal value for coersion to map: %w", err)
	}
	if err = json.Unmarshal(jsonb, &result); err != nil {
		var zeroT T
		return zeroT, fmt.Errorf("failed to unmarshal value for coersion to map: %w", err)
	}
	return result, nil
}

func ParseFieldBySchema(buf bytes.Buffer, fieldID string, schema *models.IssueFieldSchemaScheme) (any, error) {
	switch schema.Type {
	case "any":
		return ParseField[any](buf, fieldID)
	case "array":
		switch schema.Items {
		case "attachment":
			return ParseField[[]*models.IssueAttachmentScheme](buf, fieldID)
		case "component":
			return ParseField[[]*models.ComponentScheme](buf, fieldID)
		case "design.field.name":
		case "Focus Areas":
		case "Goals":
		case "group":
			return models.ParseMultiGroupPickerCustomFields(buf, fieldID)
		case "issuelinks":
			return ParseField[[]*models.IssueLinkScheme](buf, fieldID)
		case "json":
		case "option":
			return models.ParseSelectCustomFields(buf, fieldID)
		case "sd-csm-entitlement":
		case "sd-customerorganization":
		case "sd-sentiment":
		case "service-entity-field":
		case "string":
			return ParseField[[]string](buf, fieldID)
		case "user":
			return models.ParseUserPickerCustomFields(buf, fieldID)
		case "version":
			return models.ParseMultiVersionCustomFields(buf, fieldID)
		case "worklog":
			return ParseField[[]*models.IssueWorklogADFPageScheme](buf, fieldID)
		}
	case "date":
		return models.ParseDateTimeCustomField(buf, fieldID)
	case "datetime":
		return models.ParseDateTimeCustomField(buf, fieldID)
	case "issuetype":
		return ParseField[*models.IssueTypeScheme](buf, fieldID)
	case "number":
		return models.ParseFloatCustomField(buf, fieldID)
	case "option":
		return models.ParseSelectCustomField(buf, fieldID)
	case "option2":
	case "option-with-child":
		return models.ParseCascadingSelectCustomField(buf, fieldID)
	case "priority":
		return ParseField[*models.PriorityScheme](buf, fieldID)
	case "progress":
	case "project":
		return ParseField[*models.ProjectScheme](buf, fieldID)
	case "resolution":
		return ParseField[*models.ResolutionScheme](buf, fieldID)
	case "sd-approvals":
	case "sd-customerrequesttype":
		return ParseField[*models.CustomerRequestTypeScheme](buf, fieldID)
	case "sd-feedback":
	case "sd-request-lang":
	case "sd-servicelevelagreement":
	case "securitylevel":
	case "status":
		return ParseField[*models.StatusDetailScheme](buf, fieldID)
	case "statusCategory":
		return ParseField[*models.StatusCategoryScheme](buf, fieldID)
	case "string":
		if schema.System == "description" || schema.System == "environment" || strings.HasSuffix(schema.Custom, "textarea") {
			return ParseField[*models.CommentNodeScheme](buf, fieldID)
		}
		return models.ParseStringCustomField(buf, fieldID)
	case "team":
		return ParseField[*models.JiraTeamScheme](buf, fieldID)
	case "timetracking":
	case "user":
		return models.ParseUserPickerCustomField(buf, fieldID)
	case "votes":
		return ParseField[*models.IssueVoteScheme](buf, fieldID)
	case "watches":
		return ParseField[*models.IssueWatcherScheme](buf, fieldID)
	case "comments-page":
	case "issuerestriction":
	}
	return ParseField[any](buf, fieldID)
}

func ParseField[T any](buffer bytes.Buffer, customField string) (T, error) {
	raw := gjson.ParseBytes(buffer.Bytes())
	path := fmt.Sprintf("fields.%v", customField)

	// Check if the buffer contains the "fields" object
	if !raw.Get("fields").Exists() {
		return *new(T), models.ErrNoFieldInformation
	}

	// Check if the issue iteration contains information on the customfield selected,
	// if not, continue
	if raw.Get(path).Type == gjson.Null {
		return *new(T), models.ErrNoAssetType
	}

	var result T
	if err := json.Unmarshal([]byte(raw.Get(path).String()), &result); err != nil {
		return *new(T), models.ErrNoAssetType
	}

	return result, nil
}
