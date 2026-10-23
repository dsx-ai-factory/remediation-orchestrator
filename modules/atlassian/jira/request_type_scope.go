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

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// RequestTypeScope routes operations to a single (project, service desk,
// request type). Constructed as pure data: one of RequestTypeID
// (numeric) or RequestTypeName is set by the caller. Resolve fills the
// other field via the SD's request-type catalog on first leaf-method
// use.
//
// "Resolved" is derived: ProjectKey, RequestTypeID and RequestTypeName
// all non-empty. Clearing any of them by hand triggers a fresh
// resolution on next use.
type RequestTypeScope struct {
	ConnectionName         string
	ProjectKey             string
	ServiceDeskID          string
	RequestTypeID          string
	RequestTypeName        string
	RequestTypeDescription string
}

// EnsureWorkItem finds (or creates) a customer request. Find auto-prefixes
// JQL with `project = K AND "Request Type" = <name>` (RT name works in
// JQL; numeric id doesn't, on real Atlassian). Create routes through
// the SM portal so the request-type customfield is set correctly.
func (r *RequestTypeScope) EnsureWorkItem(ctx workflow.Context, query string, create []*messaging.Revision) (*WorkItem, error) {
	if err := r.Resolve(ctx); err != nil {
		return nil, err
	}
	conn := &Connection{Name: r.ConnectionName}
	scoped := ensureJQL(query)
	if scoped != "" {
		scoped = fmt.Sprintf(`project = %s AND "Request Type" = %q AND (%s)`, r.ProjectKey, r.RequestTypeName, scoped)
		result, err := conn.executeSearchWorkItem(ctx, scoped)
		if err == nil {
			result.WorkItem.PublicRoles = conn.PublicRoles
			return result.WorkItem, nil
		}
		if !isNotFoundErr(err) || create == nil {
			return nil, err
		}
	}
	if create == nil {
		return nil, fmt.Errorf("insufficient information to ensure a request")
	}
	// Stamp the resolved RT id onto the revisions so smPortalCreate
	// finds it the same way it does for SD-scoped creates.
	create = prependRevisions(create, messaging.Field("Request Type", messaging.SetContent(messaging.FormatText, r.RequestTypeID)))
	return smPortalCreate(ctx, r.ConnectionName, r.ServiceDeskID, create)
}

func (r *RequestTypeScope) SearchWorkItems(ctx workflow.Context, jql string) ([]*WorkItem, error) {
	if err := r.Resolve(ctx); err != nil {
		return nil, err
	}
	conn := &Connection{Name: r.ConnectionName}
	return conn.SearchWorkItems(ctx, scopedJQL(fmt.Sprintf(`project = %s AND "Request Type" = %q`, r.ProjectKey, r.RequestTypeName), jql))
}

// Resolve fills in whichever fields the user didn't provide.  Idempotent.
//
// The lookup paths:
//
//   - If RequestTypeID is set, fetch that one RT directly (no catalog scan).
//   - If only RequestTypeName is set, list the SD's request types and
//     match by name to get the id.
//   - ProjectKey resolves from the SD's project if empty.
func (r *RequestTypeScope) Resolve(ctx workflow.Context) error {
	if r.ProjectKey != "" && r.RequestTypeID != "" && r.RequestTypeName != "" {
		return nil
	}
	if r.ServiceDeskID == "" {
		return fmt.Errorf("RequestTypeScope has no service desk id")
	}
	if r.RequestTypeID == "" && r.RequestTypeName == "" {
		return fmt.Errorf("RequestTypeScope has neither id nor name to resolve")
	}
	// Resolve project key if not set. Cheap one-shot per scope.
	if r.ProjectKey == "" {
		sd, err := executeSMGetServiceDesk(ctx, r.ConnectionName, r.ServiceDeskID)
		if err != nil {
			return err
		}
		r.ProjectKey = sd.ProjectKey
	}
	// id form: single fetch via Atlassian's by-id endpoint.
	if r.RequestTypeID != "" {
		rt, err := executeSMGetRequestType(ctx, r.ConnectionName, r.ServiceDeskID, r.RequestTypeID)
		if err != nil {
			return err
		}
		r.RequestTypeName = rt.Name
		r.RequestTypeDescription = rt.Description
		return nil
	}
	// name form: must iterate the catalog.
	requestTypes, err := getAllRequestTypes(ctx, r.ConnectionName, r.ServiceDeskID)
	if err != nil {
		return err
	}
	var matches []requestTypeInfo
	for _, rt := range requestTypes {
		if rt.Name == r.RequestTypeName {
			matches = append(matches, rt)
		}
	}
	switch len(matches) {
	case 0:
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("no request type %q in service desk %s", r.RequestTypeName, r.ServiceDeskID), "not found", nil)
	case 1:
		r.RequestTypeID = matches[0].ID
		r.RequestTypeName = matches[0].Name
		r.RequestTypeDescription = matches[0].Description
		return nil
	default:
		ids := make([]string, 0, len(matches))
		for _, m := range matches {
			ids = append(ids, m.ID)
		}
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("ambiguous request type %q in service desk %s — matches: %v; pass the numeric id to disambiguate",
				r.RequestTypeName, r.ServiceDeskID, ids),
			"ambiguous", nil)
	}
}

// Info returns this request type's metadata. Triggers Resolve if needed.
func (r *RequestTypeScope) Info(ctx workflow.Context) (*RequestTypeInfo, error) {
	if err := r.Resolve(ctx); err != nil {
		return nil, err
	}
	return &RequestTypeInfo{
		RequestTypeID:          r.RequestTypeID,
		RequestTypeName:        r.RequestTypeName,
		RequestTypeDescription: r.RequestTypeDescription,
	}, nil
}

func (r *RequestTypeScope) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"connection":      connectionFn(r.ConnectionName),
		"project_key":     scriptrt.MakeStarValue("The project key this scope is bound to.", r.ProjectKey),
		"service_desk_id": scriptrt.MakeStarValue("The service desk id this scope is bound to.", r.ServiceDeskID),
		"info": scriptrt.MakeStarFn("Fetch this request type's metadata (id, name, description). Resolves the scope if necessary.",
			nil,
			[]scriptrt.Return{{Name: "info", Doc: "A RequestTypeInfo with the request type's descriptive metadata."}},
			func(ctx workflow.Context) (*RequestTypeInfo, error) {
				return r.Info(ctx)
			}),
		"request": scriptrt.MakeStarFn(`Find (or create) a customer request of this type. JQL is auto-scoped with project = K AND "Request Type" = <name>. On create, the SM portal API is used so the request type is set correctly.`,
			[]scriptrt.Param{
				{Doc: "A request key/id or JQL expression.", Name: "query"},
				{Doc: "Field revisions to use when creating the request if the query finds none. The service desk and request type are added automatically.", Name: "create", Optional: true, Default: ([]*messaging.Revision)(nil)},
			},
			[]scriptrt.Return{{Doc: "A work item representing the customer request.", Name: "request"}},
			func(ctx workflow.Context, query string, create []*messaging.Revision) (*WorkItem, error) {
				return r.EnsureWorkItem(ctx, query, create)
			}),
		"requests": scriptrt.MakeStarFn(`Search customer requests of this type. JQL is auto-scoped with project = K AND "Request Type" = <name>.`,
			[]scriptrt.Param{
				{Doc: "A JQL query.", Name: "jql"},
			},
			[]scriptrt.Return{{Doc: "A list of work items.", Name: "requests"}},
			func(ctx workflow.Context, jql string) ([]*WorkItem, error) {
				return r.SearchWorkItems(ctx, jql)
			}),
		"transition_graph": transitionGraphFn(r.TransitionGraph),
	}
}

// TransitionGraph maps each status in the workflow behind this request type's
// issue type to the statuses reachable from it in one transition. Triggers
// Resolve if needed.
func (r *RequestTypeScope) TransitionGraph(ctx workflow.Context) (map[string][]string, error) {
	if err := r.Resolve(ctx); err != nil {
		return nil, err
	}
	// Resolve fetches the request type too but keeps only its name, so the
	// issue type behind it costs a second lookup.
	rt, err := executeSMGetRequestType(ctx, r.ConnectionName, r.ServiceDeskID, r.RequestTypeID)
	if err != nil {
		return nil, err
	}
	return executeTransitionGraph(ctx, r.ConnectionName, r.ProjectKey, rt.IssueTypeID)
}

// smPortalCreate routes a create through the SM portal API.  The
// "Request Type" field must be present in revisions (id form or name
// form). The function extracts it, resolves it to a numeric id if
// necessary, and routes via the payload's RequestTypeID slot.
//
// Used by both RequestTypeScope.EnsureWorkItem (which prepends the
// resolved RT id) and ServiceDesk.EnsureRequest (where the caller
// supplied the field directly).
func smPortalCreate(ctx workflow.Context, connectionName, serviceDeskID string, revisions []*messaging.Revision) (*WorkItem, error) {
	rtRef, _ := FieldValue(revisions, "Request Type", messaging.FormatText).(string)
	if rtRef == "" {
		return nil, fmt.Errorf(`SM portal create requires a "Request Type" field in the create revisions`)
	}
	requestTypeID := rtRef
	if !isNumericString(rtRef) {
		// Name form: resolve to id via the SD's catalog.
		r := &RequestTypeScope{
			ConnectionName:  connectionName,
			ServiceDeskID:   serviceDeskID,
			RequestTypeName: rtRef,
		}
		if err := r.Resolve(ctx); err != nil {
			return nil, err
		}
		requestTypeID = r.RequestTypeID
	}

	fieldDefs, err := executeSMQueryFieldDefinitions(ctx, connectionName, serviceDeskID, requestTypeID)
	if err != nil {
		return nil, err
	}
	portalFields, leftover, err := reconcileSMFields(ctx, fieldDefs, revisions)
	if err != nil {
		return nil, fmt.Errorf("reconcile fields: %w", err)
	}
	result, err := executeSMCreateRequest(ctx, connectionName, &models.CreateCustomerRequestPayloadScheme{
		ServiceDeskID:      serviceDeskID,
		RequestTypeID:      requestTypeID,
		RequestFieldValues: portalFields,
	})
	if err != nil {
		return nil, err
	}
	conn := &Connection{Name: connectionName}
	wi, err := conn.EnsureWorkItem(ctx, result.IssueKey, nil)
	if err != nil {
		return nil, err
	}
	if len(leftover) > 0 {
		if err := wi.Write(ctx, leftover); err != nil {
			return nil, err
		}
	}
	return wi, nil
}

func isNumericString(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
