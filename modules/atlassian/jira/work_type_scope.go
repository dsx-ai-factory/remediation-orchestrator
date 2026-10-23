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
	"fmt"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// WorkTypeScope routes operations to a single (project, issue type)
// combination. Constructed as pure data: one of IssueTypeID (numeric)
// or IssueTypeName is set by the caller. Resolve fills in the other
// field via the project's issue-type catalog on first leaf-method use.
//
// "Resolved" is derived: both IssueTypeID and IssueTypeName non-empty.
// Clearing either by hand triggers a fresh resolution on next use.
type WorkTypeScope struct {
	ConnectionName       string
	ProjectKey           string
	IssueTypeID          string
	IssueTypeName        string
	IssueTypeDescription string
}

func (w *WorkTypeScope) EnsureWorkItem(ctx workflow.Context, query string, create []*messaging.Revision) (*WorkItem, error) {
	if err := w.Resolve(ctx); err != nil {
		return nil, err
	}
	scoped := ensureJQL(query)
	if scoped != "" {
		scoped = fmt.Sprintf("project = %s AND issuetype = %s AND (%s)", w.ProjectKey, w.IssueTypeID, scoped)
	}
	conn := &Connection{Name: w.ConnectionName}
	return conn.EnsureWorkItem(ctx, scoped, prependRevisions(create,
		messaging.Field("project", messaging.SetContent(messaging.FormatText, w.ProjectKey)),
		messaging.Field("issuetype", messaging.SetContent(messaging.FormatText, w.IssueTypeID)),
	))
}

func (w *WorkTypeScope) SearchWorkItems(ctx workflow.Context, jql string) ([]*WorkItem, error) {
	if err := w.Resolve(ctx); err != nil {
		return nil, err
	}
	conn := &Connection{Name: w.ConnectionName}
	return conn.SearchWorkItems(ctx, scopedJQL(fmt.Sprintf("project = %s AND issuetype = %s", w.ProjectKey, w.IssueTypeID), jql))
}

// Resolve fills in whichever of IssueTypeID / IssueTypeName the user
// didn't provide, by listing the project's issue types and matching.
// Idempotent: returns early if already resolved.
//
// Both errors (no match, ambiguous name) are non-retryable: the user
// gave a ref that doesn't correspond to a unique issue type in this
// project, retrying won't help.
func (w *WorkTypeScope) Resolve(ctx workflow.Context) error {
	if w.IssueTypeID != "" && w.IssueTypeName != "" {
		return nil
	}
	if w.IssueTypeID == "" && w.IssueTypeName == "" {
		return fmt.Errorf("WorkTypeScope has neither id nor name to resolve")
	}
	conn := &Connection{Name: w.ConnectionName}
	result, err := conn.executeGetSpace(ctx, w.ProjectKey)
	if err != nil {
		return err
	}
	var matches []struct{ id, name, desc string }
	for _, it := range result.Space.IssueTypes {
		if w.IssueTypeID != "" && it.ID == w.IssueTypeID {
			matches = append(matches, struct{ id, name, desc string }{it.ID, it.Name, it.Description})
		} else if w.IssueTypeName != "" && it.Name == w.IssueTypeName {
			matches = append(matches, struct{ id, name, desc string }{it.ID, it.Name, it.Description})
		}
	}
	switch len(matches) {
	case 0:
		ref := w.IssueTypeID
		if ref == "" {
			ref = w.IssueTypeName
		}
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("no work type %q in project %q", ref, w.ProjectKey), "not found", nil)
	case 1:
		w.IssueTypeID = matches[0].id
		w.IssueTypeName = matches[0].name
		w.IssueTypeDescription = matches[0].desc
		return nil
	default:
		// Names aren't unique within a project (rare but possible). The
		// caller must pass the numeric id to disambiguate.
		ids := make([]string, 0, len(matches))
		for _, m := range matches {
			ids = append(ids, m.id)
		}
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("ambiguous work type %q in project %q — matches: %v; pass the numeric id to disambiguate",
				w.IssueTypeName, w.ProjectKey, ids),
			"ambiguous", nil)
	}
}

// Info returns this work type's metadata. Triggers Resolve if needed.
func (w *WorkTypeScope) Info(ctx workflow.Context) (*WorkTypeInfo, error) {
	if err := w.Resolve(ctx); err != nil {
		return nil, err
	}
	return &WorkTypeInfo{
		IssueTypeID:          w.IssueTypeID,
		IssueTypeName:        w.IssueTypeName,
		IssueTypeDescription: w.IssueTypeDescription,
	}, nil
}

func (w *WorkTypeScope) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"connection":  connectionFn(w.ConnectionName),
		"project_key": scriptrt.MakeStarValue("The project key this scope is bound to.", w.ProjectKey),
		"info": scriptrt.MakeStarFn("Fetch this issue type's metadata (id, name, description). Resolves the scope if necessary.",
			nil,
			[]scriptrt.Return{{Name: "info", Doc: "A WorkTypeInfo with the issue type's descriptive metadata."}},
			func(ctx workflow.Context) (*WorkTypeInfo, error) {
				return w.Info(ctx)
			}),
		"workitem": scriptrt.MakeStarFn("Find (or create) a work item of this type. JQL is auto-scoped with project = K AND issuetype = T; on create, project and issuetype fields are added automatically.",
			[]scriptrt.Param{
				{Doc: "A work item key/id or JQL expression.", Name: "query"},
				{Doc: "Revisions to use when creating the work item if the query finds none.", Name: "create", Optional: true, Default: ([]*messaging.Revision)(nil)},
			},
			[]scriptrt.Return{{Doc: "A work item.", Name: "workitem"}},
			func(ctx workflow.Context, query string, create []*messaging.Revision) (*WorkItem, error) {
				return w.EnsureWorkItem(ctx, query, create)
			}),
		"workitems": scriptrt.MakeStarFn("Search work items of this type. JQL is auto-scoped with project = K AND issuetype = T.",
			[]scriptrt.Param{
				{Doc: "A JQL query.", Name: "jql"},
			},
			[]scriptrt.Return{{Doc: "A list of work items.", Name: "workitems"}},
			func(ctx workflow.Context, jql string) ([]*WorkItem, error) {
				return w.SearchWorkItems(ctx, jql)
			}),
		"transition_graph": transitionGraphFn(w.TransitionGraph),
	}
}

// TransitionGraph maps each status in this issue type's workflow to the
// statuses reachable from it in one transition. Triggers Resolve if needed.
func (w *WorkTypeScope) TransitionGraph(ctx workflow.Context) (map[string][]string, error) {
	if err := w.Resolve(ctx); err != nil {
		return nil, err
	}
	return executeTransitionGraph(ctx, w.ConnectionName, w.ProjectKey, w.IssueTypeID)
}
