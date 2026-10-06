// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// SpaceInfo / WorkTypeInfo / RequestTypeInfo carry the descriptive
// metadata that used to live on the scope structs themselves. Scopes
// are now pure routing handles (connection + project + service desk +
// issue type + request type); .info() fetches the API metadata on
// demand. Mirrors the conn.info() pattern.

type SpaceInfo struct {
	ProjectID          string
	ProjectKey         string
	ProjectName        string
	ProjectDescription string
	ProjectTypeKey     string
	// Set on JSM projects; empty otherwise.
	ServiceDeskID string
}

func (s *SpaceInfo) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":              scriptrt.MakeStarValue("The project id.", s.ProjectID),
		"key":             scriptrt.MakeStarValue("The project key.", s.ProjectKey),
		"name":            scriptrt.MakeStarValue("The project name.", s.ProjectName),
		"description":     scriptrt.MakeStarValue("The project description.", s.ProjectDescription),
		"type":            scriptrt.MakeStarValue(`The project type key, one of "software", "business", or "service_desk".`, s.ProjectTypeKey),
		"service_desk_id": scriptrt.MakeStarValue("The service desk id, set on JSM projects only.", s.ServiceDeskID),
	}
}

type WorkTypeInfo struct {
	IssueTypeID          string
	IssueTypeName        string
	IssueTypeDescription string
}

func (w *WorkTypeInfo) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":          scriptrt.MakeStarValue("The issue type id.", w.IssueTypeID),
		"name":        scriptrt.MakeStarValue("The issue type name.", w.IssueTypeName),
		"description": scriptrt.MakeStarValue("The issue type description.", w.IssueTypeDescription),
	}
}

type RequestTypeInfo struct {
	RequestTypeID          string
	RequestTypeName        string
	RequestTypeDescription string
}

func (r *RequestTypeInfo) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":          scriptrt.MakeStarValue("The request type id.", r.RequestTypeID),
		"name":        scriptrt.MakeStarValue("The request type name.", r.RequestTypeName),
		"description": scriptrt.MakeStarValue("The request type description.", r.RequestTypeDescription),
	}
}

// fetchSpaceInfo wraps the existing project + (optional) SM service desk
// activities into a single SpaceInfo. ProjectKey identifies which project
// to look up; serviceDeskID is set on the result for JSM projects so the
// caller can read both pieces in one round through the API.
func fetchSpaceInfo(ctx workflow.Context, connectionName, projectKey string) (*SpaceInfo, error) {
	conn := &Connection{Name: connectionName}
	result, err := conn.executeGetSpace(ctx, projectKey)
	if err != nil {
		return nil, err
	}
	info := &SpaceInfo{
		ProjectID:          result.Space.ID,
		ProjectKey:         result.Space.Key,
		ProjectName:        result.Space.Name,
		ProjectDescription: result.Space.Description,
		ProjectTypeKey:     result.Space.ProjectTypeKey,
	}
	if result.Space.ProjectTypeKey == "service_desk" {
		sd, err := executeSMGetServiceDesk(ctx, connectionName, result.Space.Key)
		if err != nil {
			return nil, err
		}
		info.ServiceDeskID = sd.ServiceDeskID
	}
	return info, nil
}
