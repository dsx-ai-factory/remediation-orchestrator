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
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ctreminiom/go-atlassian/v2/jira/sm"
	v3 "github.com/ctreminiom/go-atlassian/v2/jira/v3"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/entrypointpoller"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type activities struct {
	requestActivities
	createRequestFn         temporalutil.ExecuteActivityFunc[createRequestArgs, createRequestResult]
	queryResultsFn          temporalutil.ExecuteActivityFunc[queryRequestsArgs, queryRequestsResult]
	queryFieldDefinitionsFn temporalutil.ExecuteActivityFunc[queryFieldDefinitionsArgs, queryFieldDefinitionsResult]
	matchRequestsFn         temporalutil.ExecuteActivityFunc[pollerMatchRequestsArgs, pollerMatchRequestsResult]
}

type module struct {
	name            string
	client          *sm.Client
	swClient        *v3.Client
	serviceDeskID   int
	requestTypeID   int
	pollingInterval atlassian.Duration
	cfg             *ModuleConfig
	activities      activities
	issueTypeID     string
	projectID       string
	metrics         *metrics
	store           store.Store

	requestQueryPoller     *entrypointpoller.Poller
	waitForChangePollerReg *signalstore.PollerRegistration
}

// New initializes a new module.
func New(cfg *ModuleConfig, name string, store store.Store, w worker.Worker, smClient *sm.Client, swClient *v3.Client, signalstoreModule *signalstore.Module, datacenter string, getEntrypoints entrypointpoller.GetEntrypointsFunc, executeWorkflow entrypointpoller.ExecuteWorkflowFunc) (*module, error) {
	pollingInterval := time.Duration(cfg.PollingInterval)
	m := (&module{
		name:          name,
		client:        smClient,
		swClient:      swClient,
		serviceDeskID: cfg.ServiceDeskID,
		requestTypeID: cfg.RequestTypeID,
		cfg:           cfg,
		metrics:       NewMetrics(datacenter, cfg.ServiceDeskID, cfg.RequestTypeID),
		store:         store,
	}).
		registerCreateRequestActivity(w).
		registerGetCreateMetaActivity(w).
		registerGetIssueTypeActivity(w).
		registerGetProjectKeyActivity(w).
		registerGetRequestActivity(w).
		registerMatchRequestsActivity(w).
		registerQueryFieldDefinitionsActivity(w).
		registerQueryRequestsActivity(w).
		registerRequestAttachActivity(w).
		registerRequestAttachmentsActivity(w).
		registerRequestCommentActivity(w).
		registerRequestUpdateFieldActivity(w).
		registerRequestCommentsActivity(w).
		registerRequestFieldsActivity(w).
		registerRequestFindTransitionActivity(w).
		registerRequestStatusActivity(w).
		registerRequestTranstionActivity(w).
		registerRequestTransformActivity(w)

	m.requestQueryPoller = entrypointpoller.New(
		m.name,
		scriptrt.EntrypointTypeOnJiraSMRequestQuery,
		m.startWorkflowWhenFilter,
		pollingInterval,
		getEntrypoints,
		executeWorkflow,
		w.TaskQueue(),
	)
	w.RegisterWorkflow(m.requestQueryPoller.WorkflowName(), m.requestQueryPoller.Workflow())

	if signalstoreModule != nil {
		m.registerWaitForChangePoller(signalstoreModule, w, pollingInterval)
	}

	if err := m.metrics.DefineMetrics(); err != nil {
		return nil, err
	}

	return m.registerModule(), nil
}

func (m *module) Doc() string {
	return "This module provides functionality for interacting with Jira Service Management requests."
}

func (m *module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	specs := []client.ScheduleOptions{m.requestQueryPoller.ScheduleSpec(taskQueue)}
	if m.waitForChangePollerReg != nil {
		specs = append(specs, m.waitForChangePollerReg.ScheduleOptions(taskQueue))
	}
	return specs
}

func (m *module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A Jira Service Management request.", &Request{}),
		scriptrt.MakeStarType("A Jira Service Management user.", &User{}),
		scriptrt.MakeStarType("A Jira Service Management request comment.", &Comment{}),
	}
}

func (m *module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	if m != nil && s != nil {
		m.activities.rt = s.Runtime()
	}
	return scriptrt.StarDict{
		methodNameCreateRequest: scriptrt.MakeStarFn(
			"Create a new Jira Service Management request.",
			[]scriptrt.Param{
				{Name: "summary", Doc: "The summary of the request."},
				{Name: "fields", Doc: "Dict of fields.", Optional: true, Default: map[string]any{}},
			},
			[]scriptrt.Return{
				{Name: "request", Doc: "The created request."},
			},
			func(t *starlark.Thread, summary string, fields map[string]any) (*Request, error) {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return nil, errors.New("cannot call create_request from outside temporal workflow")
				}

				v := workflow.GetVersion(ctx, "summary", workflow.DefaultVersion, 1)
				if v == workflow.DefaultVersion {
					fields["summary"] = summary
				}

				// Version the default create fields access to use SideEffect for determinism.
				// Old workflows accessed cfg.DefaultCreateFields directly, new ones use SideEffect.
				var defaultCreateFields map[string]any
				vDefaultCreateFields := workflow.GetVersion(ctx, "default_create_fields_sideeffect", workflow.DefaultVersion, 1)
				if vDefaultCreateFields == workflow.DefaultVersion {
					// Old code path: direct access (non-deterministic if config changes)
					defaultCreateFields = m.cfg.DefaultCreateFields
				} else {
					// New code path: use SideEffect for deterministic replay
					var err error
					defaultCreateFields, err = m.cfg.GetDefaultCreateFields(ctx)
					if err != nil {
						return nil, fmt.Errorf("failed to get default create fields: %w", err)
					}
				}
				createFieldsOrder := workflow.DeterministicKeys(defaultCreateFields)
				for _, k := range createFieldsOrder {
					fields[k] = defaultCreateFields[k]
				}

				fieldresult, err := m.activities.queryFieldDefinitionsFn(ctx, queryFieldDefinitionsArgs{}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("could not get field definitions: %w", err)
				}

				if v == 1 {
					// only add summary if it is actually a field in the request
					for _, f := range fieldresult.Fields {
						if strings.ToLower(f.Name) == "summary" {
							fields["summary"] = summary
							break
						}
					}
				}

				fieldValues, err := m.reconcileFields(ctx, fieldresult.Fields, fields)
				if err != nil {
					return nil, fmt.Errorf("could not reconcile fields: %w", err)
				}

				// TODO: if there are any attachments, we'll need to upload them as a temp file
				// see: https://docs.go-atlassian.io/jira-service-management/request/service-desk#attach-temporary-file
				// reconcilation should return a list of scriptrt.Files to upload.

				req := &models.CreateCustomerRequestPayloadScheme{
					ServiceDeskID:      strconv.Itoa(m.serviceDeskID),
					RequestTypeID:      strconv.Itoa(m.requestTypeID),
					RequestFieldValues: fieldValues,
				}

				request, err := m.activities.createRequestFn(ctx, createRequestArgs{
					ClusterID: scriptrt.ClusterID(t),
					Payload:   req,
				}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("failed to wait for activity to finish: %w", err)
				}

				return request.Request, nil
			},
		),
		methodNameGetRequest: scriptrt.MakeStarFn(
			"Get a Jira Service Management request.",
			[]scriptrt.Param{
				{Name: "issue_key", Doc: "The key of the request."},
			},
			[]scriptrt.Return{
				{Name: "request", Doc: "The request."},
			},
			func(t *starlark.Thread, issueKey string) (*Request, error) {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return nil, errors.New("cannot call get_request from outside temporal workflow")
				}

				result, err := m.activities.getRequestFn(ctx, getRequestArgs{IssueKey: issueKey}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("failed to wait for activity to finish: %w", err)
				}

				return result.Request, nil
			},
		),
		methodNameQueryRequests: scriptrt.MakeStarFn(
			"Query Jira Service Management requests.",
			[]scriptrt.Param{
				{Name: "query", Doc: "The JQL query to perform."},
			},
			[]scriptrt.Return{
				{Name: "requests", Doc: "The requests."},
			},
			func(t *starlark.Thread, query string) ([]*Request, error) {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return nil, errors.New("cannot call query_requests from outside temporal workflow")
				}

				if query == "" {
					return nil, nil
				}

				proj, err := m.activities.getProjectIDFn(ctx, getProjectIDArgs{}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("failed to get project key: %w", err)
				}
				itype, err := m.activities.getIssueTypeFn(ctx, getIssueTypeArgs{}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("failed to get issue type: %w", err)
				}

				results, err := m.activities.queryResultsFn(ctx, queryRequestsArgs{
					ProjectID:   proj.ID,
					IssueTypeID: itype.IssueTypeID,
					Query:       query,
				}).Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("failed to wait for activity to finish: %w", err)
				}

				return results.Requests, nil
			},
		),
		methodNameStartWorkflowWhen: scriptrt.MakeStarFn(
			"Schedule a callback for each request that matches a query",
			[]scriptrt.Param{
				{Name: "callback_name", Doc: "The name of the callback to register."},
				{Name: "workflow", Doc: "The workflow to launch when request matches the query."},
				{Name: "query", Doc: "The JQL query to check."},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, callbackName string, wf *workflows.Workflow, query string) error {
				if _, ok := scriptrt.TemporalWorkflowContextFromThread(t); ok {
					return fmt.Errorf("cannot call %s from a temporal workflow", methodNameStartWorkflowWhen)
				}
				return core.RegisterEntrypoint(s, wf.Spec, callbackName, scriptrt.EntrypointTypeOnJiraSMRequestQuery, nil, map[string]any{
					"opts": startWorkflowWhenOpts{
						ModuleName: m.name,
						Query:      query,
					},
				})
			},
			scriptrt.AllowDuringValidation(),
		),
	}
}

func (m *module) createRequest(internalRequest *models.CustomerRequestScheme) (*Request, error) {
	id, err := strconv.Atoi(internalRequest.IssueID)
	if err != nil {
		return nil, err
	}

	return &Request{
		ModuleName: m.name,
		activities: m.activities.requestActivities,
		IssueKey:   internalRequest.IssueKey,
		IssueID:    id,
	}, nil
}

type (
	getProjectIDArgs   struct{}
	getProjectIDResult struct {
		ID string
	}
)

func (m *module) registerGetProjectKeyActivity(w worker.Worker) *module {
	m.activities.getProjectIDFn = temporalutil.RegisterActivity(w, m.name, "get_project_id", func(ctx context.Context, args getProjectIDArgs) (*getProjectIDResult, error) {
		if m.projectID != "" {
			return &getProjectIDResult{ID: m.projectID}, nil
		}
		scheme, err := atlassian.ErrorFromResponseWithValue(m.client.ServiceDesk.Get(ctx, strconv.Itoa(m.serviceDeskID)))
		if err != nil {
			return nil, fmt.Errorf("failed to get issue type: %w", err)
		}
		m.projectID = scheme.ProjectID
		return &getProjectIDResult{
			ID: scheme.ProjectID,
		}, nil
	}, temporalutil.Timeout{
		StartToClose:    1 * time.Minute,
		ScheduleToClose: 4 * time.Hour,
	})
	return m
}

type (
	getIssueTypeArgs   struct{}
	getIssueTypeResult struct {
		IssueTypeID string
	}
)

func (m *module) registerGetIssueTypeActivity(w worker.Worker) *module {
	m.activities.getIssueTypeFn = temporalutil.RegisterActivity(w, m.name, "get_issue_type", func(ctx context.Context, args getIssueTypeArgs) (*getIssueTypeResult, error) {
		if m.issueTypeID != "" {
			return &getIssueTypeResult{IssueTypeID: m.issueTypeID}, nil
		}
		scheme, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Type.Get(ctx, m.serviceDeskID, m.requestTypeID))
		if err != nil {
			return nil, fmt.Errorf("failed to get issue type: %w", err)
		}
		m.issueTypeID = scheme.IssueTypeID
		return &getIssueTypeResult{
			IssueTypeID: scheme.IssueTypeID,
		}, nil
	}, temporalutil.Timeout{
		StartToClose:    1 * time.Minute,
		ScheduleToClose: 4 * time.Hour,
	})
	return m
}

type (
	createRequestArgs struct {
		ClusterID string
		Payload   *models.CreateCustomerRequestPayloadScheme
	}

	createRequestResult struct {
		Request *Request
	}
)

func (m *module) registerCreateRequestActivity(w worker.Worker) *module {
	m.activities.createRequestFn = temporalutil.RegisterActivity(w, m.name, "create_request", func(ctx context.Context, args createRequestArgs) (*createRequestResult, error) {
		scheme, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Create(ctx, args.Payload))
		if err != nil {
			return nil, fmt.Errorf("failed to create new customer request: %w", err)
		}

		req, err := m.createRequest(scheme)
		if err != nil {
			return nil, err
		}

		m.metrics.RecordCreateRequest(ctx, args.ClusterID)

		return &createRequestResult{
			Request: req,
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	queryFieldDefinitionsArgs   struct{}
	queryFieldDefinitionsResult struct {
		Fields []*models.RequestTypeFieldScheme
	}
)

func (m *module) registerQueryFieldDefinitionsActivity(w worker.Worker) *module {
	m.activities.queryFieldDefinitionsFn = temporalutil.RegisterActivity(w, m.name, "query_field_definitions", func(ctx context.Context, i queryFieldDefinitionsArgs) (*queryFieldDefinitionsResult, error) {
		// TODO: we may want to cache this result, since it should not change frequently.
		payload, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Type.Fields(ctx, m.serviceDeskID, m.requestTypeID))
		if err != nil {
			return nil, fmt.Errorf("failed to get fields to create request: %w", err)
		}
		return &queryFieldDefinitionsResult{
			Fields: payload.RequestTypeFields,
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	getCreateMetaArgs struct {
		ProjectID   string
		IssueTypeID string
	}
	getCreateMetaResult struct {
		Fields atlassian.FieldCreateMetadatas
	}
)

func (m *module) registerGetCreateMetaActivity(w worker.Worker) *module {
	m.activities.getCreateMetaFn = temporalutil.RegisterActivity(w, m.name, "get_create_meta", func(ctx context.Context, args getCreateMetaArgs) (*getCreateMetaResult, error) {
		payload, err := atlassian.ErrorFromResponseWithValue(m.swClient.Issue.Metadata.FetchFieldMappings(ctx, args.ProjectID, args.IssueTypeID, 0, 200))
		if err != nil {
			return nil, fmt.Errorf("failed to get field definitions: %w", err)
		}

		var fields []*atlassian.FieldCreateMetadata
		if err := json.Unmarshal([]byte(payload.Get("fields").Raw), &fields); err != nil {
			return nil, fmt.Errorf("failed to deserialize field definitions: %w", err)
		}

		return &getCreateMetaResult{
			Fields: fields,
		}, nil
	}, temporalutil.Timeout{
		StartToClose:    1 * time.Minute,
		ScheduleToClose: 4 * time.Hour,
	})
	return m
}

func (m *module) reconcileFields(ctx workflow.Context, fieldDefs []*models.RequestTypeFieldScheme, fields map[string]any) (map[string]any, error) {
	reconciler := make(map[string]*models.RequestTypeFieldScheme)

	// Some fields have spaces or other special characters that
	// are incompatible with kwargs keys, since those must be identifiers.
	// this just turns those strings into an identifer by replacing any
	// such character with an underscore.
	toIdentifier := func(s string) string {
		var sb strings.Builder
		// prefix the string with IDENT so we can keep this separate
		// from the "real" names, which are all lowercase.
		sb.WriteString("IDENT")
		for i, c := range strings.ToLower(s) {
			if i == 0 && unicode.IsNumber(c) {
				sb.WriteRune('_')
			}
			if !unicode.IsLetter(c) && !unicode.IsNumber(c) {
				sb.WriteRune('_')
				continue
			}
			sb.WriteRune(c)
		}
		return sb.String()
	}

	for _, f := range fieldDefs {
		reconciler[strings.ToLower(f.FieldID)] = f
		reconciler[strings.ToLower(f.Name)] = f
		reconciler[toIdentifier(f.Name)] = f
	}

	fieldValues := make(map[string]interface{})

	fieldOrder := workflow.DeterministicKeys(fields)
	for _, k := range fieldOrder {
		v := fields[k]
		scheme, ok := reconciler[strings.ToLower(k)]
		if !ok {
			// if we didn't find the field by name, try looking for it
			// using the identifier.
			if scheme, ok = reconciler["IDENT"+strings.ToLower(k)]; !ok {
				return nil, fmt.Errorf("could not find a field named %q", k)
			}
		}

		validValues := atlassian.CoerceToArray(scheme.ValidValues)
		value, err := atlassian.ReconcileFieldValue(ctx, v, scheme.JiraSchema, validValues)
		if err != nil {
			return nil, fmt.Errorf("could not reconcile field %q: %w", k, err)
		}
		fieldValues[scheme.FieldID] = value
	}

	return fieldValues, nil
}

type (
	getRequestArgs struct {
		IssueKey string
	}

	getRequestResult struct {
		Request *Request
	}
)

func (m *module) registerGetRequestActivity(w worker.Worker) *module {
	m.activities.getRequestContentsFn = func(ctx context.Context, args getRequestArgs) (*models.CustomerRequestScheme, error) {
		// see: https://developer.atlassian.com/cloud/jira/service-desk/rest/api-group-request/#api-rest-servicedeskapi-request-issueidorkey-get
		scheme, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Get(ctx, args.IssueKey, requestExpandProperties))
		if err != nil {
			return nil, fmt.Errorf("failed to get issue: %w", err)
		}
		return scheme, nil
	}

	m.activities.getRequestFn = temporalutil.RegisterActivity(w, m.name, "get_request", func(ctx context.Context, args getRequestArgs) (*getRequestResult, error) {
		scheme, err := m.activities.getRequestContentsFn(ctx, args)
		if err != nil {
			return nil, err
		}

		req, err := m.createRequest(scheme)
		if err != nil {
			return nil, err
		}
		return &getRequestResult{
			Request: req,
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	pollerMatchRequestsArgs struct {
		JQLs     []string
		IssueIDs []int
	}
	pollerMatchRequestsResult struct {
		Matches map[string][]int
		Errors  map[string][]string
	}
)

func (m *module) registerMatchRequestsActivity(w worker.Worker) *module {
	m.activities.matchRequestsFn = temporalutil.RegisterActivity(w, m.name, "match_requests", func(ctx context.Context, args pollerMatchRequestsArgs) (*pollerMatchRequestsResult, error) {
		// the SearchADFService isn't available in the jiraSM client, so we use the JiraSW one.
		issues, err := atlassian.ErrorFromResponseWithValue(m.swClient.Issue.Search.Checks(ctx, &models.IssueSearchCheckPayloadScheme{
			IssueIDs: args.IssueIDs,
			JQLs:     args.JQLs,
		}))
		if err != nil {
			return nil, fmt.Errorf("failed to match JQLs: %w", err)
		}

		matches := make(map[string][]int)
		errors := make(map[string][]string)
		for i, match := range issues.Matches {
			if len(match.Errors) != 0 {
				// TODO: this should alert because it affects a set of workflows
				// but not necessarily all of them...
				errors[args.JQLs[i]] = match.Errors
				continue
			}
			matches[args.JQLs[i]] = match.MatchedIssues
		}

		return &pollerMatchRequestsResult{
			Matches: matches,
			Errors:  errors,
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	queryRequestsArgs struct {
		ProjectID   string
		IssueTypeID string
		Query       string
	}

	queryRequestsResult struct {
		Requests []*Request
	}
)

func (m *module) registerQueryRequestsActivity(w worker.Worker) *module {
	m.activities.queryResultsFn = temporalutil.RegisterActivity(w, m.name, "query_results", func(ctx context.Context, args queryRequestsArgs) (*queryRequestsResult, error) {
		scheme, err := atlassian.ErrorFromResponseWithValue(m.swClient.Issue.Search.SearchJQL(ctx, fmt.Sprintf("(project = %s AND issuetype = %s ) AND %s", args.ProjectID, args.IssueTypeID, args.Query), []string{"key"}, nil, 200, ""))
		if err != nil {
			return nil, fmt.Errorf("failed query customer requests: %w", err)
		}

		requests := make([]*Request, len(scheme.Issues))
		for i, r := range scheme.Issues {
			req, err := m.createRequest(&models.CustomerRequestScheme{IssueID: r.ID, IssueKey: r.Key})
			if err != nil {
				return nil, err
			}
			requests[i] = req
		}

		return &queryRequestsResult{
			Requests: requests,
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	requestFindTransitionArgs struct {
		Request *Request
		To      string
	}
	requestFindTransitionResult struct {
		Transition *models.IssueTransitionScheme
	}
)

func (m *module) registerRequestFindTransitionActivity(w worker.Worker) *module {
	m.activities.findTransitionFn = temporalutil.RegisterActivity(w, m.name, "request.find_transition", func(ctx context.Context, args requestFindTransitionArgs) (*requestFindTransitionResult, error) {
		// Some Jira SM deployments do not return every possible transition from
		// https://jira.example.com/rest/servicedeskapi/request/DEMO-123/transition.
		// So, we instead use the Jira Software API to get the available transitions.

		logger := activity.GetLogger(ctx)

		transitions, err := atlassian.ErrorFromResponseWithValue(m.swClient.Issue.Transitions(ctx, args.Request.IssueKey))
		if err != nil {
			return nil, fmt.Errorf("failed to get available transitions from Jira: %w", err)
		}

		// Log the available transitions for debugging
		var availableTransitions []string
		for _, t := range transitions.Transitions {
			// Format: "TransitionName (ID: x) -> ToState (ID: y)"
			transitionInfo := fmt.Sprintf("%s (ID: %s) -> %s (ID: %s)", t.Name, t.ID, t.To.Name, t.To.ID)
			availableTransitions = append(availableTransitions, transitionInfo)
		}

		if len(availableTransitions) == 0 {
			logger.Warn("Jira returned no available transitions",
				slog.String("issue_key", args.Request.IssueKey),
				slog.String("requested_transition", args.To))
		} else {
			logger.Debug("available transitions from Jira",
				slog.String("issue_key", args.Request.IssueKey),
				slog.String("requested_transition", args.To),
				slog.Any("available_transitions", availableTransitions))
		}

		var transition *models.IssueTransitionScheme
		for _, t := range transitions.Transitions {
			// check the transition by name and id and the state to transition to by name and id
			if strings.EqualFold(t.Name, args.To) ||
				strings.EqualFold(t.To.Name, args.To) ||
				strings.EqualFold(t.ID, args.To) ||
				strings.EqualFold(t.To.ID, args.To) {
				transition = t
				break
			}
		}
		if transition == nil {
			return nil, fmt.Errorf("could not find transition %q for issue %s; available transitions: %v", args.To, args.Request.IssueKey, availableTransitions)
		}

		return &requestFindTransitionResult{
			Transition: transition,
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	requestTransitionArgs struct {
		Request    *Request
		Transition *models.IssueTransitionScheme
		Comment    string
		Fields     map[string]any
	}
	requestTranstionResult struct{}
)

func (m *module) registerRequestTranstionActivity(w worker.Worker) *module {
	m.activities.transitionFn = temporalutil.RegisterActivity(w, m.name, "request.transition", func(ctx context.Context, args requestTransitionArgs) (*requestTranstionResult, error) {
		var options models.IssueMoveOptionsV3
		if args.Comment != "" {
			body, err := atlassian.CoerceToComment(args.Comment)
			if err != nil {
				return nil, fmt.Errorf("could not coerce value to comment: %w", err)
			}
			options.Operations = new(models.UpdateOperations)
			options.Operations.AddMultiRawOperation("comment", []map[string]any{
				{
					"add": body,
				},
			})
			options.Fields = &models.IssueScheme{}
		}

		if len(args.Fields) > 0 {
			options.CustomFields = &models.CustomFields{}
			for _, k := range workflow.DeterministicKeys(args.Fields) {
				v := args.Fields[k]
				options.CustomFields.Raw(k, v)
			}
		}

		if err := atlassian.ErrorFromResponse(m.swClient.Issue.Move(ctx, args.Request.IssueKey, args.Transition.ID, &options)); err != nil {
			return nil, fmt.Errorf("failed to transition issue: %w", err)
		}
		return &requestTranstionResult{}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

func buildRequests(signals []signalstore.Signal, maxClauses, maxIssues int) []map[string]map[int][]int {
	// helper type to mark clauses and issues as having been seen
	type request struct {
		clauses map[string]struct{}
		issues  map[int]struct{}
		records map[string]map[int][]int
	}

	var requests []request
	for i, record := range signals {
		if clause, ok := record.Metadata["clause"].(string); ok {
			if issueID, ok := record.Metadata["issueID"]; ok {
				var id int
				switch v := issueID.(type) {
				case int:
					id = v
				case float64:
					id = int(v)
				}
				written := false
				for _, req := range requests {
					// if this clause/id combo is already present
					// then we can just add the signal to the already existing
					// entries.
					if _, ok := req.clauses[clause]; ok {
						if _, ok := req.issues[id]; ok {
							written = true
							if req.records[clause] == nil {
								req.records[clause] = make(map[int][]int)
							}
							req.records[clause][id] = append(req.records[clause][id], i)
							break
						}
					}
					// we didn't find it. check to see if there's space
					// to add a new issue to an existing clause
					if _, ok := req.clauses[clause]; ok && len(req.issues) < maxIssues {
						written = true
						req.issues[id] = struct{}{}
						if req.records[clause] == nil {
							req.records[clause] = make(map[int][]int)
						}
						req.records[clause][id] = []int{i}
						break
					}
					// or a new clause to an existing issue
					if _, ok := req.issues[id]; ok && len(req.clauses) < maxClauses {
						written = true
						req.clauses[clause] = struct{}{}
						if req.records[clause] == nil {
							req.records[clause] = make(map[int][]int)
						}
						req.records[clause][id] = []int{i}
						break
					}
					// or, finally, if there's space to add a new clause and a new issue
					if len(req.clauses) < maxClauses && len(req.issues) < maxIssues {
						written = true
						req.clauses[clause] = struct{}{}
						req.issues[id] = struct{}{}
						if req.records[clause] == nil {
							req.records[clause] = make(map[int][]int)
						}
						req.records[clause][id] = []int{i}
						break
					}
				}
				if !written {
					// we couldn't add the record to the current request. So we need to start a new one.
					requests = append(requests, request{
						clauses: map[string]struct{}{
							clause: {},
						},
						issues: map[int]struct{}{
							id: {},
						},
						records: map[string]map[int][]int{
							clause: {
								id: {i},
							},
						},
					})
				}
			}
		}
	}
	var results []map[string]map[int][]int
	for _, req := range requests {
		results = append(results, req.records)
	}
	return results
}

func (m *module) waitForChangeSignalFilter(ctx workflow.Context, args signalstore.SignalFilterArgs) (*signalstore.SignalFilterResult, error) {
	// we need to limit to < 50 issue ids or JQLs per request
	requests := buildRequests(args.Signals, 50, 50)

	var result signalstore.SignalFilterResult
	for _, request := range requests {
		// next, get a list of JQL queries
		// and the unique issue IDs
		var clauses []string
		var issueIDs []int
		for _, clause := range workflow.DeterministicKeys(request) {
			clauses = append(clauses, clause)
			issueIDs = append(issueIDs, workflow.DeterministicKeys(request[clause])...)
		}
		// see which issues match the JQLs by querying Jira
		matchresult, err := m.activities.matchRequestsFn(ctx, pollerMatchRequestsArgs{
			JQLs:     clauses,
			IssueIDs: issueIDs,
		}).Get(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to wait for activity to finish: %w", err)
		}
		for _, clause := range workflow.DeterministicKeys(matchresult.Matches) {
			for _, issue := range matchresult.Matches[clause] {
				if signalIndecies, ok := request[clause][issue]; ok {
					for _, idx := range signalIndecies {
						result.Filtered = append(result.Filtered, args.Signals[idx])
					}
				}
			}
		}
	}
	return &result, nil
}

type (
	requestAttachArgs struct {
		Request *Request
		File    *scriptrt.File
		Comment string
	}
	requestAttachResult struct{}
)

func (m *module) registerRequestAttachActivity(w worker.Worker) *module {
	// An even longer timeout than DefaultSlowTimeout to handle large attachments.
	attachAttachmentTimeout := temporalutil.Timeout{
		StartToClose:    time.Hour,
		ScheduleToClose: 12 * time.Hour,
	}
	m.activities.attachFn = temporalutil.RegisterActivity(w, m.name, "request.attach", func(ctx context.Context, args requestAttachArgs) (*requestAttachResult, error) {
		f, err := args.File.Open(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to open file: %w", err)
		}
		defer f.Close()

		// in Jira sm, we first upload the file to the service desk and that creates a temporary file.
		tempFile, err := atlassian.ErrorFromResponseWithValue(m.client.ServiceDesk.Attach(ctx, strconv.Itoa(m.serviceDeskID), filepath.Base(args.File.Name), f))
		if err != nil {
			return nil, fmt.Errorf("failed to upload file to service desk: %w", err)
		}

		var tempFileIDs []string
		for _, t := range tempFile.TemporaryAttachments {
			tempFileIDs = append(tempFileIDs, t.TemporaryAttachmentID)
		}
		var comment *models.RequestAttachmentCreationAdditionalCommentPayloadScheme
		if args.Comment != "" {
			comment = &models.RequestAttachmentCreationAdditionalCommentPayloadScheme{
				Body: atlassian.TruncateString(args.Comment, atlassian.MaxMultiLineTextLen),
			}
		}

		// we can then attach the temp file to the request
		if _, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Attachment.Create(ctx, args.Request.IssueKey, &models.RequestAttachmentCreationPayloadScheme{
			TemporaryAttachmentIDs: tempFileIDs,
			Public:                 true,
			AdditionalComment:      comment,
		})); err != nil {
			return nil, fmt.Errorf("failed to attach file to request: %w", err)
		}
		return &requestAttachResult{}, nil
	}, attachAttachmentTimeout)
	return m
}

type (
	requestCommentArgs struct {
		Request *Request
		Comment string
	}
	requestCommentResult struct{}

	requestUpdateFieldArgs struct {
		Request       *Request
		FieldNameOrID string
		Value         any
	}
	requestUpdateFieldResult struct{}
)

func (m *module) registerRequestCommentActivity(w worker.Worker) *module {
	m.activities.commentFn = temporalutil.RegisterActivity(w, m.name, "request.comment", func(ctx context.Context, args requestCommentArgs) (*requestCommentResult, error) {
		if _, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Comment.Create(ctx, args.Request.IssueKey, atlassian.TruncateString(args.Comment, atlassian.MaxMultiLineTextLen), true)); err != nil {
			return nil, fmt.Errorf("failed to add comment: %w", err)
		}
		return &requestCommentResult{}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

func (m *module) registerRequestUpdateFieldActivity(w worker.Worker) *module {
	m.activities.updateFieldFn = temporalutil.RegisterActivity(w, m.name, "request.update_field", func(ctx context.Context, args requestUpdateFieldArgs) (*requestUpdateFieldResult, error) {
		// Resolve field name to field ID by querying JIRA Issue field metadata
		// Use module's projectID and issueTypeID instead of querying the issue (avoids permission requirements)
		projectID := m.projectID
		if projectID == "" {
			scheme, err := atlassian.ErrorFromResponseWithValue(m.client.ServiceDesk.Get(ctx, strconv.Itoa(m.serviceDeskID)))
			if err != nil {
				return nil, fmt.Errorf("failed to get project ID: %w", err)
			}
			projectID = scheme.ProjectID
			m.projectID = projectID
		}

		issueTypeID := m.issueTypeID
		if issueTypeID == "" {
			scheme, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Type.Get(ctx, m.serviceDeskID, m.requestTypeID))
			if err != nil {
				return nil, fmt.Errorf("failed to get issue type: %w", err)
			}
			issueTypeID = scheme.IssueTypeID
			m.issueTypeID = issueTypeID
		}

		// Get field metadata for this project and issue type
		payload, metaErr := atlassian.ErrorFromResponseWithValue(m.swClient.Issue.Metadata.FetchFieldMappings(ctx, projectID, issueTypeID, 0, 200))
		if metaErr != nil {
			return nil, fmt.Errorf("failed to get field metadata: %w", metaErr)
		}

		var fields []*atlassian.FieldCreateMetadata
		if parseErr := json.Unmarshal([]byte(payload.Get("fields").Raw), &fields); parseErr != nil {
			return nil, fmt.Errorf("failed to parse field metadata: %w", parseErr)
		}

		// Resolve field name to ID
		fieldID := args.FieldNameOrID
		for _, field := range fields {
			if strings.EqualFold(field.Name, args.FieldNameOrID) || field.FieldID == args.FieldNameOrID {
				fieldID = field.FieldID
				break
			}
		}

		customFields := &models.CustomFields{}
		customFields.Raw(fieldID, args.Value)

		if err := atlassian.ErrorFromResponse(m.swClient.Issue.Update(ctx, args.Request.IssueKey, true, nil, customFields, nil)); err != nil {
			return nil, fmt.Errorf("failed to update field %s (resolved to ID: %s): %w", args.FieldNameOrID, fieldID, err)
		}
		return &requestUpdateFieldResult{}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	requestAttachmentsArgs struct {
		Request *Request
	}

	requestAttachmentsResult struct {
		Attachments []*scriptrt.File
	}
)

func (m *module) registerRequestAttachmentsActivity(w worker.Worker) *module {
	m.activities.attachmentsFn = temporalutil.RegisterActivity(w, m.name, "request.attachments", func(ctx context.Context, args requestAttachmentsArgs) (*requestAttachmentsResult, error) {
		attachments, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Attachment.Gets(ctx, args.Request.IssueKey, 0, 50))
		if err != nil {
			return nil, fmt.Errorf("failed to get request attachment list: %w", err)
		}
		result := new(requestAttachmentsResult)
		for _, a := range attachments.Values {
			result.Attachments = append(result.Attachments, &scriptrt.File{
				Name:                 a.Filename,
				FileSource:           m.name,
				Size:                 int64(a.Size),
				FileSourceInternalID: a.Links.Content,
			})
		}
		return result, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

func (m *module) registerRequestTransformActivity(w worker.Worker) *module {
	m.activities.transformFn = temporalutil.RegisterTransformActivity[*Request](w, m.name, "request.transform", temporalutil.DefaultFastTimeout)
	return m
}

type (
	requestStatusArgs struct {
		Request *Request
	}
	requestStatusResult struct {
		Status *models.CustomerRequestStatusPageScheme
	}
)

func (m *module) registerRequestStatusActivity(w worker.Worker) *module {
	m.activities.statusFn = temporalutil.RegisterActivity(w, m.name, "request.status", func(ctx context.Context, args requestStatusArgs) (*requestStatusResult, error) {
		scheme, err := m.activities.getRequestContentsFn(ctx, getRequestArgs{
			IssueKey: args.Request.IssueKey,
		})
		if err != nil {
			return nil, err
		}
		return &requestStatusResult{
			Status: scheme.Status,
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	requestFieldsArgs struct {
		Request *Request
		Fields  []string
	}
	requestFieldsResult struct {
		Values map[string]any
	}
)

func (m *module) registerRequestFieldsActivity(w worker.Worker) *module {
	m.activities.fieldsFn = temporalutil.RegisterActivity(w, m.name, "request.fields", func(ctx context.Context, args requestFieldsArgs) (*requestFieldsResult, error) {
		_, resp, err := m.swClient.Issue.Get(ctx, args.Request.IssueKey, args.Fields, nil)
		err = atlassian.ErrorFromResponse(resp, err)
		if err != nil {
			return nil, fmt.Errorf("failed to get field values: %w", err)
		}

		var m map[string]any
		if err := json.Unmarshal(resp.Bytes.Bytes(), &m); err != nil {
			return nil, fmt.Errorf("failed to map field values: %w", err)
		}

		return &requestFieldsResult{
			Values: m["fields"].(map[string]any),
		}, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	requestCommentsArgs struct {
		Request *Request
	}
	requestCommentsResult struct {
		Comments []*Comment
	}
)

// getAllComments fetches all comments for a request with pagination
func (m *module) getAllComments(ctx context.Context, issueKey string) ([]*models.RequestCommentScheme, error) {
	var allComments []*models.RequestCommentScheme
	start := 0
	limit := 200

	for {
		comments, err := atlassian.ErrorFromResponseWithValue(m.client.Request.Comment.Gets(ctx, issueKey, &models.RequestCommentOptionsScheme{
			Start: start,
			Limit: limit,
		}))
		if err != nil {
			return nil, fmt.Errorf("failed to get request comments: %w", err)
		}

		allComments = append(allComments, comments.Values...)

		// Check if we've fetched all comments
		if len(comments.Values) < limit {
			break
		}

		start += limit
	}

	return allComments, nil
}

func (m *module) registerRequestCommentsActivity(w worker.Worker) *module {
	m.activities.commentsFn = temporalutil.RegisterActivity(w, m.name, "request.comments", func(ctx context.Context, args requestCommentsArgs) (*requestCommentsResult, error) {
		// Fetch all comments with pagination
		comments, err := m.getAllComments(ctx, args.Request.IssueKey)
		if err != nil {
			return nil, err
		}

		// Sort comments by created time in descending order (newest to oldest)
		slices.SortStableFunc(comments, func(a, b *models.RequestCommentScheme) int {
			if a.Created == nil || b.Created == nil {
				return 0
			}
			// Convert DateTimeScheme to time.Time and compare
			timeA := time.Time(a.Created.ISO8601)
			timeB := time.Time(b.Created.ISO8601)
			// Reverse comparison for descending order (newest first)
			return timeB.Compare(timeA)
		})

		result := new(requestCommentsResult)
		for _, a := range comments {
			result.Comments = append(result.Comments, (*Comment)(a))
		}
		return result, nil
	}, temporalutil.DefaultFastTimeout)
	return m
}

type (
	requestWaitForChangeArgs struct {
		Request    *Request
		WorkflowID string
		RunID      string
		Query      string
	}

	requestWaitForChangeResult struct {
		SignalName string
	}

	requestRemoveSignalArgs struct {
		SignalName string
	}
	requestRemoveSignalResult struct{}
)

func (m *module) registerWaitForChangePoller(signalstoreModule *signalstore.Module, w worker.Worker, pollingInterval time.Duration) {
	reg := signalstoreModule.RegisterPollerWorkflow(w, m.name, "request.wait_for_change", m.waitForChangeSignalFilter, pollingInterval, nil)
	m.waitForChangePollerReg = reg
	m.activities.createPollerSignalFn = reg.CreateSignalFn
	m.activities.removePollerSignalFn = reg.RemoveSignalFn

	// temporary previous version support
	m.activities.waitForChangeFn = temporalutil.RegisterActivity(w, m.name, "request.wait_for_change", func(ctx context.Context, args requestWaitForChangeArgs) (*requestWaitForChangeResult, error) {
		signalName, err := signalstoreModule.Client.Create(ctx, m.name+"_status_change_poller", args.WorkflowID, args.RunID, map[string]any{
			"issueKey": args.Request.IssueKey,
			"issueID":  args.Request.IssueID,
			"clause":   args.Query,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to create signal: %w", err)
		}

		return &requestWaitForChangeResult{
			SignalName: signalName,
		}, nil
	}, temporalutil.Timeout{
		StartToClose:    1 * time.Minute,
		ScheduleToClose: 14 * 24 * time.Hour, // 2 weeks
	})
	m.activities.requestRemoveSignalFn = temporalutil.RegisterActivity(w, m.name, "request.remove_signal", func(ctx context.Context, args requestRemoveSignalArgs) (*requestRemoveSignalResult, error) {
		if err := signalstoreModule.Client.Remove(ctx, args.SignalName); err != nil {
			return nil, err
		}
		return &requestRemoveSignalResult{}, nil
	}, temporalutil.DefaultFastTimeout)
}

type (
	startWorkflowWhenOpts struct {
		ModuleName string
		Query      string
	}
)

func (m *module) startWorkflowWhenFilter(ctx workflow.Context, args core.EntrypointFilterArgs) (*core.EntrypointFilterResult, error) {
	var results core.EntrypointFilterResult
	// handleEntrypoint works on a single entrypoint
	handleEntrypoint := func(entrypoint *scriptrt.Entrypoint) error {
		opts, err := scriptrt.GetEntrypointOpt[startWorkflowWhenOpts](entrypoint, "opts")
		if err != nil {
			return fmt.Errorf("couldn't get opts: %w", err)
		}
		if opts.Query == "" {
			return errors.New("cannot use empty query")
		}
		if opts.ModuleName == "" {
			return errors.New("a module name was not specified")
		}
		if opts.ModuleName != m.name {
			// wrong module, bail out
			return nil
		}

		// we need to get the projectID and issue type. These map directly to the service desk id and request type id
		// but are used in the issues API, which we'll need below.
		proj, err := m.activities.getProjectIDFn(ctx, getProjectIDArgs{}).Get(ctx)
		if err != nil {
			return fmt.Errorf("failed to get project key: %w", err)
		}
		itype, err := m.activities.getIssueTypeFn(ctx, getIssueTypeArgs{}).Get(ctx)
		if err != nil {
			return fmt.Errorf("failed to get issue type: %w", err)
		}

		// run the provided JQL and see what issues come back
		queried, err := m.activities.queryResultsFn(ctx, queryRequestsArgs{
			ProjectID:   proj.ID,
			IssueTypeID: itype.IssueTypeID,
			Query:       opts.Query,
		}).Get(ctx)
		if err != nil {
			return fmt.Errorf("failed to query requests: %w", err)
		}

		if len(entrypoint.ArgTypes().GetPositionalArgs()) != 1 {
			return fmt.Errorf("incompatible callback. expected one parameter, got %d", len(entrypoint.ArgTypes().GetPositionalArgs()))
		}
		reqArgName := entrypoint.ArgTypes().GetPositionalArgs()[0].Name

		// loop over each of the issues and run the endpoint workflow
		// capture errors for later, so we don't miss running any of the issues.
		for _, req := range queried.Requests {
			wfArgs := entrypoint.Args()
			wfArgs[reqArgName] = req

			results.Filtered = append(results.Filtered, &core.FilteredEntrypoint{
				Entrypoint: entrypoint,
				WorkflowID: fmt.Sprintf("jirasm-request-query-%s-%s", m.name, req.IssueKey),
				Args:       wfArgs,
			})
		}
		return nil
	}

	var errs []error
	for _, entrypoint := range args.Entrypoints {
		if err := handleEntrypoint(entrypoint); err != nil {
			errs = append(errs, err)
		}
	}

	if len(errs) > 0 {
		// return errors in batch, so all the signals get a chance to be raised
		return nil, errors.Join(errs...)
	}

	return &results, nil
}

func (m *module) FileSourceSpecs() []scriptrt.FileSourceSpec {
	return []scriptrt.FileSourceSpec{{Name: m.name, Source: m}}
}

// OpenFile implements scriptrt.FileSource.
func (m *module) OpenFile(ctx context.Context, name string, internalID string) (io.ReadCloser, error) {
	req, err := m.client.NewRequest(ctx, http.MethodGet, internalID, "application/json", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request for file: %w", err)
	}

	resp, err := m.client.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get file: %w", err)
	}

	return resp.Body, nil
}

func (m *module) registerModule() *module {
	moduleRegistry[m.name] = m
	return m
}
