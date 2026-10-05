// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
)

var ErrTimeout = errors.New("timed out")

type requestActivities struct {
	attachFn             temporalutil.ExecuteActivityFunc[requestAttachArgs, requestAttachResult]
	attachmentsFn        temporalutil.ExecuteActivityFunc[requestAttachmentsArgs, requestAttachmentsResult]
	commentFn            temporalutil.ExecuteActivityFunc[requestCommentArgs, requestCommentResult]
	updateFieldFn        temporalutil.ExecuteActivityFunc[requestUpdateFieldArgs, requestUpdateFieldResult]
	findTransitionFn     temporalutil.ExecuteActivityFunc[requestFindTransitionArgs, requestFindTransitionResult]
	getRequestContentsFn func(ctx context.Context, args getRequestArgs) (*models.CustomerRequestScheme, error)
	getRequestFn         temporalutil.ExecuteActivityFunc[getRequestArgs, getRequestResult]
	transitionFn         temporalutil.ExecuteActivityFunc[requestTransitionArgs, requestTranstionResult]
	transformFn          temporalutil.ExecuteTransformActivityFunc[*Request]
	statusFn             temporalutil.ExecuteActivityFunc[requestStatusArgs, requestStatusResult]
	fieldsFn             temporalutil.ExecuteActivityFunc[requestFieldsArgs, requestFieldsResult]
	getCreateMetaFn      temporalutil.ExecuteActivityFunc[getCreateMetaArgs, getCreateMetaResult]
	getIssueTypeFn       temporalutil.ExecuteActivityFunc[getIssueTypeArgs, getIssueTypeResult]
	getProjectIDFn       temporalutil.ExecuteActivityFunc[getProjectIDArgs, getProjectIDResult]
	commentsFn           temporalutil.ExecuteActivityFunc[requestCommentsArgs, requestCommentsResult]
	createPollerSignalFn signalstore.CreatePollerSignalFunc
	removePollerSignalFn signalstore.RemovePollerSignalFunc

	waitForChangeFn       temporalutil.ExecuteActivityFunc[requestWaitForChangeArgs, requestWaitForChangeResult]
	requestRemoveSignalFn temporalutil.ExecuteActivityFunc[requestRemoveSignalArgs, requestRemoveSignalResult]

	rt *scriptrt.Runtime
}

type Request struct {
	IssueKey   string `json:"issue_key,omitempty"`
	IssueID    int    `json:"issue_id,omitempty"`
	ModuleName string `json:"module_name,omitempty"`
	activities requestActivities
}

func (r *Request) Key() string {
	return r.IssueKey
}

func (r *Request) TransitionState(ctx workflow.Context, to, comment string, fields map[string]any) error {
	status, err := r.Status(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to get current request status: %w", err)
	}
	if strings.EqualFold(status, to) {
		// nothing to do. we're already in this state
		if comment != "" {
			if err = r.Comment(ctx, comment); err != nil {
				return fmt.Errorf("request is already in correct state, but failed to add comment: %w", err)
			}
		}
		return nil
	}
	result, err := r.activities.findTransitionFn(ctx, requestFindTransitionArgs{
		Request: r,
		To:      to,
	}).Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get available request transitions: %w", err)
	}

	args := requestTransitionArgs{
		Request:    r,
		Transition: result.Transition,
		Comment:    comment,
	}

	if len(fields) > 0 {
		proj, err := r.activities.getProjectIDFn(ctx, getProjectIDArgs{}).Get(ctx)
		if err != nil {
			return fmt.Errorf("failed to get project key: %w", err)
		}
		itype, err := r.activities.getIssueTypeFn(ctx, getIssueTypeArgs{}).Get(ctx)
		if err != nil {
			return fmt.Errorf("failed to get issue type: %w", err)
		}
		metadata, err := r.activities.getCreateMetaFn(ctx, getCreateMetaArgs{
			ProjectID:   proj.ID,
			IssueTypeID: itype.IssueTypeID,
		}).Get(ctx)
		if err != nil {
			return fmt.Errorf("failed to get field metadata: %w", err)
		}

		fieldDefs, err := metadata.Fields.Reconcile(slices.Values(workflow.DeterministicKeys(fields)))
		if err != nil {
			return err
		}

		args.Fields = make(map[string]any)
		for _, k := range workflow.DeterministicKeys(fields) {
			v := fields[k]
			value, err := atlassian.ReconcileFieldValue(ctx, v, fieldDefs[k].Schema, fieldDefs[k].AllowedValues)
			if err != nil {
				return err
			}
			args.Fields[fieldDefs[k].FieldID] = value
		}
	}
	if _, err := r.activities.transitionFn(ctx, args).Get(ctx); err != nil {
		return fmt.Errorf("failed to transition request: %w", err)
	}
	return nil
}

func (r *Request) WaitForChange(ctx workflow.Context, query string, timeout time.Duration) error {
	var signalName string
	v := workflow.GetVersion(ctx, "create_signal", workflow.DefaultVersion, 1)
	if v == workflow.DefaultVersion {
		info := workflow.GetInfo(ctx)
		result, err := r.activities.waitForChangeFn(ctx, requestWaitForChangeArgs{
			Request:    r,
			WorkflowID: info.WorkflowExecution.ID,
			RunID:      info.WorkflowExecution.RunID,
			Query:      query,
		}).Get(ctx)
		if err != nil {
			return fmt.Errorf("failed to wait for activity to finish: %w", err)
		}
		signalName = result.SignalName
	} else {
		result, err := r.activities.createPollerSignalFn(ctx, signalstore.CreatePollerSignalArgs{
			Metadata: map[string]any{
				"issueKey": r.IssueKey,
				"issueID":  r.IssueID,
				"clause":   query,
			},
		}).Get(ctx)
		if err != nil {
			return fmt.Errorf("failed to wait for activity to finish: %w", err)
		}
		signalName = result.SignalName
	}

	ok := false
	// always try to remove the signal. But we don't want to bubble up a failure here
	// because that would create an inactionable error for OCE to look at.
	// the signalstore module will log a warning if a failure occurs.
	defer func() {
		v = workflow.GetVersion(ctx, "remove_signal", workflow.DefaultVersion, 2)
		switch v {
		case workflow.DefaultVersion:
			if ok {
				// ok is true if we didn't timeout. The default version did not remove the signal on timeout
				_, _ = r.activities.requestRemoveSignalFn(ctx, requestRemoveSignalArgs{SignalName: signalName}).Get(ctx)
			}
		case 1:
			if ok {
				// ok is true if we didn't timeout. Version 1 did not remove the signal on timeout
				_, _ = r.activities.removePollerSignalFn(ctx, signalstore.RemoveSignalArgs{SignalName: signalName}).Get(ctx)
			}
		case 2:
			_, _ = r.activities.removePollerSignalFn(ctx, signalstore.RemoveSignalArgs{SignalName: signalName}).Get(ctx)
		}
	}()

	if timeout <= 0 {
		timeout = time.Hour * 24 * 7
	}

	ok, _ = workflow.GetSignalChannel(ctx, signalName).ReceiveWithTimeout(ctx, timeout, nil)
	if !ok {
		return ErrTimeout
	}

	return nil
}

func (r *Request) Attach(ctx workflow.Context, file *scriptrt.File, comment string) error {
	if _, err := r.activities.attachFn(ctx, requestAttachArgs{
		Request: r,
		File:    file,
		Comment: comment,
	}).Get(ctx); err != nil {
		return fmt.Errorf("failed to attach file: %w", err)
	}
	return nil
}

func (r *Request) Comment(ctx workflow.Context, comment string) error {
	if _, err := r.activities.commentFn(ctx, requestCommentArgs{
		Request: r,
		Comment: comment,
	}).Get(ctx); err != nil {
		return fmt.Errorf("failed to add comment: %w", err)
	}
	return nil
}

func (r *Request) UpdateField(ctx workflow.Context, fieldNameOrID string, value any) error {
	if _, err := r.activities.updateFieldFn(ctx, requestUpdateFieldArgs{
		Request:       r,
		FieldNameOrID: fieldNameOrID,
		Value:         value,
	}).Get(ctx); err != nil {
		return fmt.Errorf("failed to update field: %w", err)
	}
	return nil
}

func (r *Request) Attachments(ctx workflow.Context) ([]*scriptrt.File, error) {
	result, err := r.activities.attachmentsFn(ctx, requestAttachmentsArgs{
		Request: r,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get attachments: %w", err)
	}
	return result.Attachments, nil
}

func (r *Request) Status(ctx workflow.Context, filters []string) (string, error) {
	result, err := r.activities.statusFn(ctx, requestStatusArgs{
		Request: r,
	}).Get(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get status: %w", err)
	}

	if result.Status == nil || len(result.Status.Values) == 0 {
		return "", errors.New("invalid status history returned")
	}

	values := result.Status.Values
	slices.SortStableFunc(values, func(a, b *models.CustomerRequestCurrentStatusScheme) int {
		return -time.Time(a.StatusDate.ISO8601).Compare(time.Time(b.StatusDate.ISO8601))
	})

	// Skip entries with empty Status: the SM /request/{key}/status endpoint
	// emits dated, status-less entries for non-transition writes such as
	// Resolution changes set by Jira automation. They are not real statuses.
	if len(filters) == 0 {
		for _, s := range values {
			if s.Status != "" {
				return s.Status, nil
			}
		}
		return "", nil
	}

	upper := make([]string, len(filters))
	for i, s := range filters {
		upper[i] = strings.ToUpper(s)
	}
	for _, s := range values {
		if s.Status != "" && slices.Contains(upper, strings.ToUpper(s.Status)) {
			return s.Status, nil
		}
	}
	return "", nil
}

func (r *Request) Transform(ctx workflow.Context, template string) (string, error) {
	result, err := r.activities.transformFn(ctx, temporalutil.TransformArgs[*Request]{
		Data:     r,
		Template: template,
	}).Get(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to transform request: %w", err)
	}
	return result.Text, nil
}

func (r *Request) Fields(ctx workflow.Context, fields []string) (map[string]any, error) {
	proj, err := r.activities.getProjectIDFn(ctx, getProjectIDArgs{}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get project key: %w", err)
	}
	itype, err := r.activities.getIssueTypeFn(ctx, getIssueTypeArgs{}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get issue type: %w", err)
	}
	metadata, err := r.activities.getCreateMetaFn(ctx, getCreateMetaArgs{
		ProjectID:   proj.ID,
		IssueTypeID: itype.IssueTypeID,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get field metadata: %w", err)
	}

	fieldDefs, err := metadata.Fields.Reconcile(slices.Values(fields))
	if err != nil {
		return nil, err
	}

	var fieldIDs []string
	for _, k := range workflow.DeterministicKeys(fieldDefs) {
		fieldIDs = append(fieldIDs, fieldDefs[k].FieldID)
	}

	fieldVals, err := r.activities.fieldsFn(ctx, requestFieldsArgs{
		Request: r,
		Fields:  fieldIDs,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get field values: %w", err)
	}

	result := make(map[string]any)
	for _, k := range fields {
		v := fieldVals.Values[fieldDefs[k].FieldID]
		if m, ok := v.(map[string]any); ok {
			// if this looks like ADF and we can translate it to wiki markup
			// use that value instead
			if wiki, err := atlassian.ADFToWikiMarkup(m); err == nil {
				result[k] = wiki
				continue
			}
		}
		result[k] = v
	}

	return result, nil
}

func (r *Request) Comments(ctx workflow.Context) ([]*Comment, error) {
	result, err := r.activities.commentsFn(ctx, requestCommentsArgs{Request: r}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get comments: %w", err)
	}
	return result.Comments, nil
}

func (r *Request) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		propertyNameKey: scriptrt.MakeStarValue("The key of the request.", r.IssueKey),
		methodNameRequestAttach: scriptrt.MakeStarFn(
			"Attach a file to the request.",
			[]scriptrt.Param{
				{Name: "file", Doc: "The file to attach."},
				{Name: "comment", Doc: "The comment to add to the request.", Optional: true, Default: ""},
			},
			[]scriptrt.Return{},
			r.Attach,
		),
		methodNameRequestAttachments: scriptrt.MakeStarFn(
			"Get the attachments of the request.",
			[]scriptrt.Param{},
			[]scriptrt.Return{
				{Name: "attachments", Doc: "List of file attachments."},
			},
			r.Attachments,
		),
		methodNameRequestComment: scriptrt.MakeStarFn(
			"Add a comment to the request.",
			[]scriptrt.Param{
				{Name: "comment", Doc: "The comment to add to the request."},
			},
			[]scriptrt.Return{},
			r.Comment,
		),
		methodNameRequestUpdateCustomField: scriptrt.MakeStarFn(
			"Update a custom field on the request.",
			[]scriptrt.Param{
				{Name: "field_name_or_id", Doc: "The name or ID of the custom field to update (e.g., 'Automation labels' or 'customfield_10757'). Field names are dynamically resolved to IDs."},
				{Name: "value", Doc: "The value to set."},
			},
			[]scriptrt.Return{},
			r.UpdateField,
		),
		methodNameRequestStatus: scriptrt.MakeStarFn(
			"Get the status of the request.",
			[]scriptrt.Param{
				{Name: "historical", Doc: "A list of statuses to check that the request was or is in", Optional: true, Default: []string{}},
			},
			[]scriptrt.Return{
				{Name: "status", Doc: "The status of the request."},
			},
			r.Status,
		),
		methodNameRequestTransition: scriptrt.MakeStarFn(
			"Transition the request to a new state.",
			[]scriptrt.Param{
				{Name: "state", Doc: "The state to transition to."},
				{Name: "comment", Doc: "The comment to add to the request."},
				{Name: "fields", Doc: "Additional fields to update during the transition.", Optional: true, Default: map[string]any{}},
			},
			[]scriptrt.Return{},
			r.TransitionState,
		),
		methodNameRequestTransform: scriptrt.MakeStarFn(
			"Transform the request to a new state.",
			[]scriptrt.Param{
				{Name: "template", Doc: "The template to transform the request to."},
			},
			[]scriptrt.Return{
				{Name: "transformed", Doc: "The transformed request."},
			},
			r.Transform,
		),
		methodNameRequestWaitForChange: scriptrt.MakeStarFn(
			"Wait for the request to change.",
			[]scriptrt.Param{
				{Name: "query", Doc: "The AQL query describing how the request has changed. If empty, will wait for any change."},
				{Name: "timeout", Doc: "The timeout to wait for the request to change.", Optional: true, Default: ""},
				{Name: "retry_timeout_fn", Doc: "A function that is called when the query times out. It can accept the request and returns True if the query should be tried again.", Optional: true, Default: nil},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, query string, timeout string, retryTimeoutFn *starlark.Function) error {
				temporalContext, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return fmt.Errorf("cannot call wait for change from outside temporal workflow")
				}

				duration := time.Duration(0)
				var err error
				if timeout != "" {
					duration, err = time.ParseDuration(timeout)
					if err != nil {
						return fmt.Errorf("failed to parse timeout as a duration: %w", err)
					}
				}

				if query == "" {
					query = fmt.Sprintf("status CHANGED AFTER %s", time.Now().Format(models.DateFormatJira))
				}
				for {
					err := r.WaitForChange(temporalContext, query, duration)
					// did the wait timeout?
					if errors.Is(err, ErrTimeout) && retryTimeoutFn != nil {
						if retryTimeoutFn.NumParams() > 1 {
							return fmt.Errorf("the retry handler can have at most one argument, the request, but %s has %d arguments", retryTimeoutFn.Name(), retryTimeoutFn.NumParams())
						}
						var tuple starlark.Tuple
						if retryTimeoutFn.NumParams() == 1 {
							// call the provided retry handler with a single argument, the request
							var argserr error
							tuple, argserr = scriptrt.MakeTuple(r.activities.rt, []any{r})
							if argserr != nil {
								return fmt.Errorf("failed to make arguments for retry handler: %w", err)
							}
						}
						v, retryerr := starlark.Call(t, retryTimeoutFn, tuple, nil)
						// if that fails, stop, return the error
						if retryerr != nil {
							return fmt.Errorf("failed to call retry handler: %w (%v)", retryerr, *retryTimeoutFn)
						}
						retry, ok := v.(starlark.Bool)
						if ok && bool(retry) {
							// if we got back "true" then go back to waiting
							continue
						}
						if !ok {
							// bad return from retry handler
							return fmt.Errorf("got bad return value from retry handler, %v, expected boolean", v)
						}
					}
					// return the original error if it wasn't a timeout or
					// the retry handler returned false
					return err
				}
			},
		),
		methodNameRequestFields: scriptrt.MakeStarFn(
			"Retrieve specific field values.",
			[]scriptrt.Param{
				{Name: "fields", Doc: "field names.", Optional: false, Default: []string{}},
			},
			[]scriptrt.Return{
				{Name: "field values", Doc: "a dict of the values with specified fields as keys"},
			},
			r.Fields,
		),
		methodNameRequestComments: scriptrt.MakeStarFn(
			"retrieve request comments",
			[]scriptrt.Param{},
			[]scriptrt.Return{
				{Name: "comments", Doc: "a list of comments"},
			},
			r.Comments,
		),
	}
}

func (r *Request) UnmarshalJSON(data []byte) error {
	aux := struct {
		IssueID    int    `json:"issue_id,omitempty"`
		IssueKey   string `json:"issue_key,omitempty"`
		ModuleName string `json:"module_name,omitempty"`
	}{}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	r.ModuleName = aux.ModuleName
	r.IssueID = aux.IssueID
	r.IssueKey = aux.IssueKey
	m, ok := moduleRegistry[r.ModuleName]
	if !ok {
		return fmt.Errorf("could not find module %q in registry", r.ModuleName)
	}
	r.activities = m.activities.requestActivities

	return nil
}

func (r *Request) MarshalJSON() ([]byte, error) {
	aux := struct {
		IssueID    int    `json:"issue_id,omitempty"`
		IssueKey   string `json:"issue_key,omitempty"`
		ModuleName string `json:"module_name,omitempty"`
	}{
		IssueID:    r.IssueID,
		IssueKey:   r.IssueKey,
		ModuleName: r.ModuleName,
	}
	return json.Marshal(aux)
}

// TemplateData implements temporalutil.TemplateDataProvider
func (r *Request) TemplateData(ctx context.Context) (any, error) {
	scheme, err := r.activities.getRequestContentsFn(ctx, getRequestArgs{
		IssueKey: r.IssueKey,
	})
	if err != nil {
		return nil, err
	}
	return atlassian.CoerceViaJSONTo[map[string]any](scheme)
}
