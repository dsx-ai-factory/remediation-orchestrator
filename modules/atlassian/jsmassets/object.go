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
	"encoding/json"
	"fmt"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// objectActivities are temporal activities and helper funcs that are used by
// Object instances.
type objectActivities struct {
	getObjectContentsFn func(context.Context, string) (*models.ObjectScheme, error)
	transformFn         temporalutil.ExecuteTransformActivityFunc[*Object]
	getObjectFieldsFn   temporalutil.ExecuteActivityFunc[getObjectFieldsArgs, getObjectFieldsResult]
}

// Object represents a Jira Service Management Asset record.
type Object struct {
	ID          string `json:"id,omitempty"`
	ModuleName  string `json:"module_name,omitempty"`
	workspaceID string
	globalID    string
	activities  objectActivities
}

func (o *Object) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		propertyNameWorkspaceID: scriptrt.MakeStarValue("The workspace ID of the object.", o.workspaceID),
		propertyNameID:          scriptrt.MakeStarValue("The ID of the object.", o.ID),
		propertyNameGlobalID:    scriptrt.MakeStarValue("The global ID of the object.", o.globalID),
		methodNameRef: scriptrt.MakeStarFn(
			"Object reference.",
			[]scriptrt.Param{},
			[]scriptrt.Return{
				{Name: "ref", Doc: "Reference to object attributes."},
			},
			func(t *starlark.Thread) (map[string]any, error) {
				return map[string]any{
					"id":          o.globalID,
					"objectId":    o.ID,
					"workspaceId": o.workspaceID,
				}, nil
			},
		),
		methodNameObjectFields: scriptrt.MakeStarFn(
			"Retrieve specific field values.",
			[]scriptrt.Param{
				{Name: "fields", Doc: "field names.", Optional: false, Default: []string{}},
			},
			[]scriptrt.Return{
				{Name: "field values", Doc: "a dict of the values with specified fields as keys"},
			},
			func(t *starlark.Thread, fields []string) (map[string]any, error) {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return nil, fmt.Errorf("cannot call fields from outside temporal workflow")
				}
				result, err := o.activities.getObjectFieldsFn(ctx, getObjectFieldsArgs{
					Object: o,
					Fields: fields,
				}).Get(ctx)
				if err != nil {
					return nil, err
				}
				return result.Values, nil
			},
		),
	}
}

func (o *Object) UnmarshalJSON(data []byte) error {
	aux := struct {
		ID         string `json:"id,omitempty"`
		ModuleName string `json:"module_name,omitempty"`
	}{}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	o.ModuleName = aux.ModuleName
	o.ID = aux.ID
	// look up the named module in the registry
	m, ok := moduleRegistry[o.ModuleName]
	if !ok {
		return fmt.Errorf("could not find module %q in registry", o.ModuleName)
	}
	// reattach the activity funcs from the module and other module specific values.
	o.activities = m.activities.objectActivities
	o.workspaceID = m.workspaceID
	// globalID is the concatenation of workspaceID and ID.
	// see: https://developer.atlassian.com/cloud/assets/rest/api-group-object/#api-object-id-get
	o.globalID = fmt.Sprintf("%s:%s", o.workspaceID, o.ID)

	return nil
}

// TemplateData implements temporalutil.TemplateDataProvider
func (o *Object) TemplateData(ctx context.Context) (any, error) {
	obj, err := o.activities.getObjectContentsFn(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	// convert the object to its json representation. users can
	// reference https://developer.atlassian.com/cloud/assets/rest/api-group-object/#api-object-id-get
	// for the values.
	m, err := atlassian.CoerceViaJSONTo[map[string]any](obj)
	if err != nil {
		return nil, fmt.Errorf("could not convert asset oject to map: %w", err)
	}
	return m, nil
}
