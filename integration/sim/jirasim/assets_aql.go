// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasim

import (
	"strings"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim/jql"
)

// objectIssueData adapts an assetObject to the jql.IssueData interface so
// AQL queries can be evaluated with the existing JQL evaluator.
type objectIssueData struct {
	obj *assetObject
}

func (o *objectIssueData) GetField(fieldName string) interface{} {
	upper := strings.ToUpper(fieldName)
	if upper == "OBJECTTYPE" {
		if o.obj.scheme.ObjectType != nil {
			return o.obj.scheme.ObjectType.Name
		}
		return nil
	}
	for _, attr := range o.obj.scheme.Attributes {
		if attr.ObjectTypeAttribute == nil {
			continue
		}
		if strings.ToUpper(attr.ObjectTypeAttribute.Name) == upper {
			if len(attr.ObjectAttributeValues) == 0 {
				return nil
			}
			v := attr.ObjectAttributeValues[0]
			switch {
			case v.Value != "":
				return v.Value
			case v.SearchValue != "":
				return v.SearchValue
			case v.DisplayValue != "":
				return v.DisplayValue
			}
		}
	}
	return nil
}

func (o *objectIssueData) GetFieldChangelog(_ string) []jql.ChangelogEntry {
	return nil
}

func filterAssets(aql string, objects []*assetObject) ([]*models.ObjectScheme, error) {
	issues := make([]jql.IssueData, len(objects))
	for i, o := range objects {
		issues[i] = &objectIssueData{obj: o}
	}
	matched, err := jql.FilterIssues(aql, issues, "")
	if err != nil {
		return nil, err
	}
	result := make([]*models.ObjectScheme, len(matched))
	for i, m := range matched {
		result[i] = m.(*objectIssueData).obj.scheme
	}
	return result, nil
}
