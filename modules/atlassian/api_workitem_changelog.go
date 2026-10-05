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

// WorkItemChangelogPageScheme represents the changelog of an issue in Jira.
type WorkItemChangelogPageScheme struct {
	StartAt    int                                   `json:"startAt,omitempty"`    // The starting index of the changelog.
	MaxResults int                                   `json:"maxResults,omitempty"` // The maximum number of results in the changelog.
	Total      int                                   `json:"total,omitempty"`      // The total number of changes in the changelog.
	Values     []*models.IssueChangelogHistoryScheme `json:"values,omitempty"`     // The history of changes in the changelog.
}

// WorkItemChangelogPageSchemeV2 represents the changelog of an issue in Jira.
type WorkItemChangelogPageSchemeV2 struct {
	StartAt    int                                   `json:"startAt,omitempty"`    // The starting index of the changelog.
	MaxResults int                                   `json:"maxResults,omitempty"` // The maximum number of results in the changelog.
	Total      int                                   `json:"total,omitempty"`      // The total number of changes in the changelog.
	Values     []*models.IssueChangelogHistoryScheme `json:"histories,omitempty"`  // The history of changes in the changelog.
}

func WorkItemChangeLogPage(ctx context.Context, client service.Connector, issueKeyOrID string, startAt, maxResults int) (*WorkItemChangelogPageScheme, *models.ResponseScheme, error) {
	if _, ok := client.(*v3.Client); ok {
		req, err := client.NewRequest(ctx, http.MethodGet, fmt.Sprintf("rest/api/3/issue/%s/changelog?startAt=%d&maxResults=%d", issueKeyOrID, startAt, maxResults), "application/json", nil)
		if err != nil {
			return nil, nil, err
		}
		var changelog WorkItemChangelogPageScheme
		resp, err := client.Call(req, &changelog)
		if err != nil {
			return nil, nil, err
		}

		return &changelog, resp, nil
	}

	var res struct {
		Changelog WorkItemChangelogPageSchemeV2 `json:"changelog"`
	}

	req, err := client.NewRequest(ctx, http.MethodGet, fmt.Sprintf("rest/api/2/issue/%s?expand=changelog&fields=summary", issueKeyOrID), "application/json", nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := client.Call(req, &res)
	if err != nil {
		return nil, nil, err
	}

	return &WorkItemChangelogPageScheme{
		StartAt:    res.Changelog.StartAt,
		MaxResults: res.Changelog.MaxResults,
		Total:      res.Changelog.Total,
		Values:     res.Changelog.Values,
	}, resp, nil
}
