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
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// A Jira project maps each of its issue types to one workflow, so every work
// item of a given project and issue type shares the same transition graph.

const (
	transitionGraphDoc = "Map each status in the workflow for this project and issue type to the statuses reachable from it in one transition. " +
		"Costly: do not call it on a workflow's hot path. On Jira Cloud, it reads the workflow definition in one request when " +
		"the connection has permission to view workflows. Otherwise, and always on Server and Data Center, it probes one work " +
		"item per status, two requests per status, and the result only shows transitions the connection's account is allowed to take."
	transitionGraphReturnDoc = "A dict of status name to a sorted list of reachable status names. Workflow conditions can still " +
		"refuse a listed transition on a given work item. An empty list means no transition leaves that status, or, when probed, " +
		"that conditions hid every transition. A status missing from the dict had no work item to probe."
)

func transitionGraphFn(graph func(ctx workflow.Context) (map[string][]string, error)) scriptrt.StarFn {
	return scriptrt.MakeStarFn(transitionGraphDoc,
		nil,
		[]scriptrt.Return{{Name: "graph", Doc: transitionGraphReturnDoc}},
		graph)
}

type (
	transitionGraphArgs struct {
		Connection  *Connection
		ProjectKey  string
		IssueTypeID string
	}
	transitionGraphResult struct {
		Graph map[string][]string
	}
)

func executeTransitionGraph(ctx workflow.Context, connectionName, projectKey, issueTypeID string) (map[string][]string, error) {
	// A retry reruns every request in the graph, so give up after a few
	// attempts rather than retrying for the hours DefaultSlowTimeout allows.
	fn := temporalutil.NewExecuteActivityFunc[transitionGraphArgs, transitionGraphResult](
		ModuleName, ActivityTransitionGraph, nil, temporalutil.DefaultSlowTimeout,
		temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
			InitialInterval:    5 * time.Second,
			BackoffCoefficient: 2,
			MaximumAttempts:    3,
		}),
		temporalutil.WithActivityScheduleToCloseTimeout(20*time.Minute))
	result, err := fn(ctx, transitionGraphArgs{
		Connection:  &Connection{Name: connectionName},
		ProjectKey:  projectKey,
		IssueTypeID: issueTypeID,
	}).Get(ctx)
	if err != nil {
		return nil, err
	}
	return result.Graph, nil
}

func registerTransitionGraphActivity(w worker.Worker, clients *jiraClientProvider) {
	temporalutil.RegisterActivity(w, string(ModuleName), ActivityTransitionGraph, func(ctx context.Context, args transitionGraphArgs) (*transitionGraphResult, error) {
		client, err := clients.Client(ctx, args.Connection.Name)
		if err != nil {
			return nil, fmt.Errorf("failed to create client: %w", err)
		}
		graph, err := transitionGraph(ctx, client, args.ProjectKey, args.IssueTypeID)
		if err != nil {
			return nil, err
		}
		return &transitionGraphResult{Graph: graph}, nil
	}, temporalutil.DefaultSlowTimeout)
}

// transitionGraph reads the full workflow definition when the connection is
// allowed to, and otherwise probes the transitions of one work item in each
// status. Reading workflows needs a workflow admin permission that most
// service accounts lack, so a 403 falls through to the probe.
func transitionGraph(ctx context.Context, client *connectionImpl, projectKey, issueTypeID string) (map[string][]string, error) {
	project, err := atlassian.ErrorFromResponseWithValue(client.ProjectGet(ctx, projectKey, nil))
	if err != nil {
		return nil, err
	}

	// The bulk workflows endpoint only exists in the v3 (Cloud) API.
	if client.IsV3() {
		workflows, resp, err := searchWorkflows(ctx, client, project.ID, issueTypeID)
		switch {
		case resp != nil && resp.StatusCode == http.StatusForbidden:
		case err != nil:
			return nil, atlassian.ErrorFromResponse(resp, err)
		default:
			if graph := workflowTransitionGraph(workflows); graph != nil {
				return graph, nil
			}
		}
	}

	return probeTransitionGraph(ctx, client, project.ID, issueTypeID)
}

// workflowSearchResponse is the subset of POST /rest/api/3/workflows that the
// graph needs. go-atlassian's WorkflowStatusDetailScheme omits
// statusReference, which the transitions refer to, so it is declared here.
type workflowSearchResponse struct {
	Statuses []struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		StatusReference string `json:"statusReference"`
	} `json:"statuses"`
	Workflows []struct {
		Statuses []struct {
			StatusReference string `json:"statusReference"`
		} `json:"statuses"`
		Transitions []struct {
			Type              string `json:"type"`
			ToStatusReference string `json:"toStatusReference"`
			Links             []struct {
				FromStatusReference string `json:"fromStatusReference"`
			} `json:"links"`
		} `json:"transitions"`
	} `json:"workflows"`
}

func searchWorkflows(ctx context.Context, client *connectionImpl, projectID, issueTypeID string) (*workflowSearchResponse, *models.ResponseScheme, error) {
	req, err := client.NewRequest(ctx, http.MethodPost, "rest/api/3/workflows?useTransitionLinksFormat=true", "application/json",
		&models.WorkflowSearchCriteria{
			ProjectAndIssueTypes: []*models.WorkflowSearchProjectIssueTypeMapping{{
				ProjectID:   projectID,
				IssueTypeID: issueTypeID,
			}},
		})
	if err != nil {
		return nil, nil, err
	}
	var workflows workflowSearchResponse
	resp, err := client.Call(req, &workflows)
	if err != nil {
		return nil, resp, err
	}
	return &workflows, resp, nil
}

// workflowTransitionGraph returns nil when the response holds no workflow, so
// the caller can fall back to probing.
func workflowTransitionGraph(resp *workflowSearchResponse) map[string][]string {
	if resp == nil || len(resp.Workflows) == 0 {
		return nil
	}
	names := map[string]string{}
	for _, s := range resp.Statuses {
		names[s.ID] = s.Name
		if s.StatusReference != "" {
			names[s.StatusReference] = s.Name
		}
	}
	name := func(ref string) string {
		if n, ok := names[ref]; ok {
			return n
		}
		return ref
	}

	// A project and issue type pair maps to exactly one workflow.
	wf := resp.Workflows[0]
	edges := map[string]map[string]bool{}
	for _, s := range wf.Statuses {
		edges[name(s.StatusReference)] = map[string]bool{}
	}
	for _, t := range wf.Transitions {
		if t.ToStatusReference == "" {
			continue
		}
		to := name(t.ToStatusReference)
		switch t.Type {
		case "INITIAL":
			// Creates the work item; there is no status to leave from.
		case "GLOBAL":
			for from := range edges {
				edges[from][to] = true
			}
		default:
			for _, l := range t.Links {
				from := name(l.FromStatusReference)
				if edges[from] == nil {
					edges[from] = map[string]bool{}
				}
				edges[from][to] = true
			}
		}
	}
	return sortedGraph(edges)
}

type projectIssueTypeStatuses struct {
	ID       string `json:"id"`
	Statuses []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"statuses"`
}

// probeTransitionGraph lists the statuses of the issue type, finds one work
// item in each status, and reads the transitions Jira offers it. Statuses with
// no work item to probe are left out of the graph.
func probeTransitionGraph(ctx context.Context, client *connectionImpl, projectID, issueTypeID string) (map[string][]string, error) {
	var issueTypes []projectIssueTypeStatuses
	if err := getJSON(ctx, client, fmt.Sprintf("rest/api/%d/project/%s/statuses", client.APIVersion(), projectID), &issueTypes); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(issueTypes, func(it projectIssueTypeStatuses) bool { return it.ID == issueTypeID })
	if i < 0 {
		return nil, fmt.Errorf("project %s has no statuses for issue type %s", projectID, issueTypeID)
	}

	edges := map[string]map[string]bool{}
	for _, status := range issueTypes[i].Statuses {
		jql := fmt.Sprintf("project = %s AND issuetype = %s AND status = %s ORDER BY updated DESC", projectID, issueTypeID, status.ID)
		found, err := atlassian.ErrorFromResponseWithValue(client.IssueSearchJQL(ctx, jql, []string{"status"}, nil, 1, ""))
		if err != nil {
			return nil, err
		}
		if len(found.Issues) == 0 {
			continue
		}

		var issue struct {
			Fields struct {
				Status struct {
					ID string `json:"id"`
				} `json:"status"`
			} `json:"fields"`
			Transitions []*models.IssueTransitionScheme `json:"transitions"`
		}
		endpoint := fmt.Sprintf("rest/api/%d/issue/%s?fields=status&expand=transitions", client.APIVersion(), found.Issues[0].ID)
		if err := getJSON(ctx, client, endpoint, &issue); err != nil {
			return nil, err
		}
		// The search index can lag a recent transition, so the work item
		// may have left the status it was found under. Its transitions
		// would then be filed under the wrong status.
		if issue.Fields.Status.ID != status.ID {
			continue
		}
		edges[status.Name] = map[string]bool{}
		for _, t := range issue.Transitions {
			if t.To != nil {
				edges[status.Name][t.To.Name] = true
			}
		}
	}
	return sortedGraph(edges), nil
}

func getJSON(ctx context.Context, client *connectionImpl, endpoint string, out any) error {
	req, err := client.NewRequest(ctx, http.MethodGet, endpoint, "application/json", nil)
	if err != nil {
		return err
	}
	return atlassian.ErrorFromResponse(client.Call(req, out))
}

// sortedGraph drops self-transitions, which .transition() treats as a no-op,
// and sorts each list so the result is stable across calls.
func sortedGraph(edges map[string]map[string]bool) map[string][]string {
	graph := make(map[string][]string, len(edges))
	for from, tos := range edges {
		list := []string{}
		for to := range tos {
			if to != from {
				list = append(list, to)
			}
		}
		slices.Sort(list)
		graph[from] = list
	}
	return graph
}
