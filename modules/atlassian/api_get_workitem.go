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
	"net/url"
	"strings"

	v3 "github.com/ctreminiom/go-atlassian/v2/jira/v3"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"github.com/ctreminiom/go-atlassian/v2/service"
)

type WorkItemEditMeta struct {
	Fields map[string]*WorkItemFieldMetadata `json:"fields"`
}

// WorkItemCommentScheme overrides go-atlassian's IssueCommentScheme to expose
// jsdPublic as *bool. The upstream type uses a plain bool, which collapses
// two distinct response states into the same Go zero value: "field absent"
// (non-JSM) and "field present and false" (JSM internal note). The override
// lets the read path tell them apart.
//
// Field-name shadowing rules in encoding/json take care of the swap: the
// outer JSDPublic at depth 0 wins over the embedded one at depth 1, in
// both marshal and unmarshal. Reach for c.JSDPublic, never
// c.IssueCommentScheme.JSDPublic. The latter bypasses the override.
type WorkItemCommentScheme struct {
	models.IssueCommentScheme
	JSDPublic *bool `json:"jsdPublic,omitempty"`
}

// WorkItemCommentPageScheme mirrors the upstream IssueCommentPageScheme but
// carries WorkItemCommentScheme entries so jsdPublic round-trips as *bool
// through pagination too.
type WorkItemCommentPageScheme struct {
	models.IssueCommentPageScheme
	Comments []*WorkItemCommentScheme `json:"comments,omitempty"`
}

type WorkItemScheme struct {
	ID             string                                    `json:"id,omitempty"`
	Key            string                                    `json:"key,omitempty"`
	Self           string                                    `json:"self,omitempty"`
	Schema         map[string]*models.IssueFieldSchemaScheme `json:"schema,omitempty"`
	EditMeta       *WorkItemEditMeta                         `json:"editmeta,omitempty"`
	Fields         map[string]any                            `json:"fields,omitempty"`
	Properties     map[string]any                            `json:"properties,omitempty"`
	RenderedFields map[string]interface{}                    `json:"renderedFields,omitempty"`
	Names          map[string]string                         `json:"names,omitempty"`
	Transitions    []*models.IssueTransitionScheme           `json:"transitions,omitempty"`
}

type GetWorkItemOptions struct {
	FailFast               bool
	Fields                 []string
	FieldsByKeys           bool
	Expand                 []string
	OverrideEditableFlag   bool
	OverrideScreenSecurity bool
	Properties             []string
	UpdateHistory          bool
}

func (o *GetWorkItemOptions) QueryParams() url.Values {
	params := url.Values{}
	if o == nil {
		return params
	}

	if len(o.Expand) != 0 {
		params.Add("expand", strings.Join(o.Expand, ","))
	}
	if len(o.Fields) != 0 {
		params.Add("fields", strings.Join(o.Fields, ","))
	}
	if len(o.Properties) != 0 {
		params.Add("properties", strings.Join(o.Properties, ","))
	}
	if o.FailFast {
		params.Set("failFast", "true")
	}
	if o.FieldsByKeys {
		params.Set("fieldsByKeys", "true")
	}
	if o.OverrideEditableFlag {
		params.Set("overrideEditableFlag", "true")
	}
	if o.OverrideScreenSecurity {
		params.Set("overrideScreenSecurity", "true")
	}
	if o.UpdateHistory {
		params.Set("updateHistory", "true")
	}

	return params
}

func GetWorkItem(ctx context.Context, client service.Connector, issueKeyOrID string, options *GetWorkItemOptions) (*WorkItemScheme, *models.ResponseScheme, error) {
	version := 3
	if _, ok := client.(*v3.Client); !ok {
		version = 2
	}
	params := options.QueryParams()

	var endpoint strings.Builder
	endpoint.WriteString(fmt.Sprintf("rest/api/%v/issue/%v", version, issueKeyOrID))

	if params.Encode() != "" {
		endpoint.WriteString(fmt.Sprintf("?%v", params.Encode()))
	}

	req, err := client.NewRequest(ctx, http.MethodGet, endpoint.String(), "application/json", nil)
	if err != nil {
		return nil, nil, err
	}
	var fieldMap WorkItemScheme
	resp, err := client.Call(req, &fieldMap)
	if err != nil {
		return nil, nil, err
	}

	return &fieldMap, resp, nil
}
