// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jsmassets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/araddon/dateparse"
	"github.com/ctreminiom/go-atlassian/v2/assets"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

// activities are temporal activities that are registered and used by the module.
type activities struct {
	objectActivities
	queryObjectsFn temporalutil.ExecuteActivityFunc[queryObjectsArgs, queryObjectsResult]
	getObjectFn    temporalutil.ExecuteActivityFunc[getObjectArgs, getObjectResult]
}

// module is the Jira Service Management Assets module.
type module struct {
	name        string
	client      *assets.Client
	workspaceID string
	activities  activities
}

// New initializes a new module.
func New(cfg *ModuleConfig, name string, w worker.Worker, client *assets.Client) *module {
	return (&module{
		name:        name,
		client:      client,
		workspaceID: cfg.WorkspaceID,
	}).
		registerQueryObjectsActivity(w).
		registerGetObjectActivity(w).
		registerTransformActivity(w).
		registerObjectFieldsActivity(w).
		registerModule()
}

func (m *module) Doc() string {
	return "This module provides functionality for interacting with Jira Service Management Assets."
}

func (m *module) newObject(o *models.ObjectScheme) *Object {
	// we store a bare minimum amount of information to identify an object
	// to keep the serialized size of the object down.
	// Most of the use cases need the object.ref() call and nothing else,
	// so values required for that are all we keep around.
	return &Object{
		workspaceID: o.WorkspaceID,
		ID:          o.ID,
		globalID:    o.GlobalID,
		ModuleName:  m.name,
	}
}

func (m *module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A Jira Service Management Asset object.", &Object{}),
	}
}

func (m *module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		methodNameQueryObjects: scriptrt.MakeStarFn(
			"Query asset objects.",
			[]scriptrt.Param{
				{Name: "aql_query", Doc: "The AQL query to perform."},
			},
			[]scriptrt.Return{
				{Name: "results", Doc: "The results of the queries."},
			},
			func(ctx workflow.Context, query string) ([]*Object, error) {
				if query == "" {
					return nil, errors.New("no AQL query specified")
				}

				results, err := m.activities.queryObjectsFn(ctx, queryObjectsArgs{
					Query: query,
				}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("failed to wait for activity to finish: %w", err)
				}

				return results.Objects, nil
			},
		),
	}
}

type (
	queryObjectsArgs struct {
		Query string
	}
	queryObjectsResult struct {
		Objects []*Object
	}
)

func (m *module) registerQueryObjectsActivity(w worker.Worker) *module {
	m.activities.queryObjectsFn = temporalutil.RegisterActivity(w, m.name, "query_objects", func(ctx context.Context, args queryObjectsArgs) (*queryObjectsResult, error) {
		objects, err := atlassian.ErrorFromResponseWithValue(m.client.Object.Filter(ctx, m.workspaceID, args.Query, true, 0, 200))
		if err != nil {
			return nil, fmt.Errorf("failed to query objects: %w", err)
		}
		var result queryObjectsResult
		for _, o := range objects.Values {
			result.Objects = append(result.Objects, m.newObject(o))
		}
		return &result, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	getObjectArgs struct {
		ObjectID string
	}

	getObjectResult struct {
		Object *Object
	}
)

func (m *module) registerGetObjectActivity(w worker.Worker) *module {
	m.activities.getObjectContentsFn = func(ctx context.Context, objectID string) (*models.ObjectScheme, error) {
		object, err := atlassian.ErrorFromResponseWithValue(m.client.Object.Get(ctx, m.workspaceID, objectID))
		if err != nil {
			return nil, fmt.Errorf("failed to get object by id: %w", err)
		}
		return object, nil
	}

	m.activities.getObjectFn = temporalutil.RegisterActivity(w, m.name, "get_object", func(ctx context.Context, args getObjectArgs) (*getObjectResult, error) {
		o, err := m.activities.getObjectContentsFn(ctx, args.ObjectID)
		if err != nil {
			return nil, err
		}
		return &getObjectResult{
			Object: m.newObject(o),
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

func (m *module) registerTransformActivity(w worker.Worker) *module {
	m.activities.transformFn = temporalutil.RegisterTransformActivity[*Object](w, m.name, "object.transform", temporalutil.DefaultFastTimeout)
	return m
}

type (
	getObjectFieldsArgs struct {
		Object *Object
		Fields []string
	}
	getObjectFieldsResult struct {
		Values map[string]any
	}
)

func (m *module) registerObjectFieldsActivity(w worker.Worker) *module {
	m.activities.getObjectFieldsFn = temporalutil.RegisterActivity(w, m.name, "object.fields", func(ctx context.Context, args getObjectFieldsArgs) (*getObjectFieldsResult, error) {
		// get the full object
		scheme, err := m.activities.getObjectContentsFn(ctx, args.Object.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to get object contents: %w", err)
		}
		// make a lookup map. We'll use toLower for the key because AQL is case insensitive
		// but, we'll keep track of the casing so that the script can maintain the same casing in the call,
		// e.g.,  o.fields(["MyField"])["MyField"]
		includeField := make(map[string]string)
		for _, f := range args.Fields {
			includeField[strings.ToLower(f)] = f
		}

		results := &getObjectFieldsResult{
			Values: make(map[string]any),
		}
		// assets stores field names and values as separate objects
		for _, attr := range scheme.Attributes {
			if fieldName, ok := includeField[strings.ToLower(attr.ObjectTypeAttribute.Name)]; ok || len(includeField) == 0 {
				if fieldName == "" {
					fieldName = attr.ObjectTypeAttribute.Name
				}
				var values []any

				// there are 3 valuse stored. the real value, a searchable value and a display value
				// we'll see if we can get any one of them.
				for _, v := range attr.ObjectAttributeValues {
					var value string
					switch {
					case v.Value != "":
						value = v.Value
					case v.SearchValue != "":
						value = v.SearchValue
					case v.DisplayValue != "":
						value = v.DisplayValue
					}
					if value == "" {
						continue
					}

					// values are stored as strings, but there is type info
					// to do translation.
					defaultType := attr.ObjectTypeAttribute.DefaultType
					switch {
					case defaultType == nil, strings.ToLower(defaultType.Name) == "string":
						values = append(values, value)
					case strings.ToLower(defaultType.Name) == "boolean":
						// skip anything that doesn't parse. Its not likely to happen
						if b, err := strconv.ParseBool(value); err == nil {
							values = append(values, b)
						}
					case strings.ToLower(defaultType.Name) == "datetime":
						// skip anything that doesn't parse. Its not likely to happen
						if t, err := dateparse.ParseAny(value); err == nil {
							values = append(values, t)
						}
					default:
						values = append(values, value)
					}
				}
				switch len(values) {
				case 0:
				case 1:
					results.Values[fieldName] = values[0]
				default:
					results.Values[fieldName] = values
				}
			}
		}

		return results, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

func (m *module) registerModule() *module {
	moduleRegistry[m.name] = m
	return m
}
