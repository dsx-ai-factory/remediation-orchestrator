// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	workflowpb "go.temporal.io/api/workflow/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmseed"
)

type slurmEndpoints struct {
	activities *slurmActivities
	history    *history.Module
}

func newSlurmEndpoints(activities *slurmActivities, history *history.Module) *slurmEndpoints {
	return &slurmEndpoints{
		activities: activities,
		history:    history,
	}
}

func (se *slurmEndpoints) registerAuthorizedRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /api/v1/slurm/node_state", rbac.ScopeSlurmView, se.getNodeStateEndpoint)
	mux.HandleFunc("POST /api/v1/slurm/resolve_node_workflows", rbac.ScopeWorkflowOperate, se.resolveNodeWorkflowsEndpoint)
}

type PageDescriptor struct {
	Index        int `json:"index"`
	Size         int `json:"size"`
	TotalRecords int `json:"total_records"`
	TotalPages   int `json:"totalPages"`
}

type SlurmNode struct {
	ClusterID       string    `json:"cluster_id"`
	NodeID          string    `json:"node_id"`
	State           []string  `json:"state"`
	Reservations    []string  `json:"reservations"`
	Partitions      []string  `json:"partitions"`
	Reason          string    `json:"reason"`
	ReasonSetByUser string    `json:"reason_set_by_user"`
	ReasonChangedAt time.Time `json:"reason_changed_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type GetNodesEndpointResponse struct {
	Page  PageDescriptor `json:"page"`
	Nodes []*SlurmNode   `json:"nodes"`
}

type JsonErrorResponse struct {
	Error string `json:"error"`
}

func writeErrorResponse(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(JsonErrorResponse{Error: msg})
}

// getNodeStateEndpoint handles the HTTP request for getting the node state.
//
// @Summary Get Node State
// @Description Gets the node state.
// @Tags Slurm
// @Produce json
// @Param page query int false "Page number"
// @Param pageSize query int false "Page size"
// @Param clusterID query string false "Cluster ID"
// @Success 200 {object} GetNodesEndpointResponse
// @Failure 400 {object} JsonErrorResponse
// @Failure 500 {object} JsonErrorResponse
// @Router /api/v1/slurm/node_state [get]
func (se *slurmEndpoints) getNodeStateEndpoint(w http.ResponseWriter, r *http.Request) {
	if se.activities == nil {
		writeErrorResponse(w, http.StatusInternalServerError, "slurm activities module not initialized")
		return
	}

	page := 1
	pageSize := 1000
	var err error

	queryParams := r.URL.Query()
	if queryParams.Has("page") {
		page, err = strconv.Atoi(queryParams.Get("page"))
		if err != nil {
			writeErrorResponse(w, http.StatusBadRequest, fmt.Sprintf("failed to parse page parameter: %v", err))
			return
		}
	}

	if queryParams.Has("pageSize") {
		pageSize, err = strconv.Atoi(queryParams.Get("pageSize"))
		if err != nil {
			writeErrorResponse(w, http.StatusBadRequest, fmt.Sprintf("failed to parse pageSize parameter: %v", err))
			return
		}
	}

	if page <= 0 || pageSize <= 0 {
		writeErrorResponse(w, http.StatusBadRequest, "page and page_size must be positive")
		return
	}

	paginationArgs := PaginationArgs{
		Page:     page,
		PageSize: pageSize,
	}

	nodeFilters := NodeFilters{}
	if queryParams.Has("clusterID") {
		nodeFilters.ExactClusterIDsFilter = queryParams["clusterID"]
	}

	result, err := se.activities.getNodesWithPagination(r.Context(), getNodesWithPaginationArgs{
		PaginationArgs: paginationArgs,
		NodeFilters:    nodeFilters,
	})
	if err != nil {
		writeErrorResponse(w, http.StatusInternalServerError, fmt.Sprintf("failed to get nodes: %v", err))
		return
	}

	paginatedNodes := result.Nodes
	responseNodes := make([]*SlurmNode, 0, len(paginatedNodes.Nodes))
	for _, node := range paginatedNodes.Nodes {
		responseNodes = append(responseNodes, &SlurmNode{
			ClusterID:       node.ClusterID,
			NodeID:          node.NodeID,
			State:           node.ScontrolState,
			Reservations:    node.ActiveReservations,
			Partitions:      node.Partitions,
			Reason:          node.Reason,
			ReasonSetByUser: node.ReasonSetByUser,
			ReasonChangedAt: node.ReasonChangedAt,
			UpdatedAt:       node.UpdatedAt,
		})
	}

	response := GetNodesEndpointResponse{
		Page: PageDescriptor{
			Index:        page,
			Size:         pageSize,
			TotalRecords: paginatedNodes.Total,
			TotalPages:   int(math.Ceil(float64(paginatedNodes.Total) / float64(pageSize))),
		},
		Nodes: responseNodes,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(response)
}

type resolveNodeWorkflowsRequest struct {
	Nodes []resolveNodeIdentifier `json:"nodes"`
}

type resolveNodeIdentifier struct {
	NodeID    string `json:"node_id"`
	ClusterID string `json:"cluster_id"`
}

type nodeWorkflow struct {
	WorkflowID string `json:"workflow_id"`
	RunID      string `json:"run_id"`
	NodeID     string `json:"node_id"`
	ClusterID  string `json:"cluster_id"`
}

type resolveNodeWorkflowsResponse struct {
	Workflows             []nodeWorkflow          `json:"workflows"`
	NodesWithoutWorkflows []resolveNodeIdentifier `json:"nodes_without_workflows"`
	UnverifiedWorkflows   []nodeWorkflow          `json:"unverified_workflows"`
}

const (
	maxResolveNodes         = 5000
	maxResolveBodySize      = 1 << 20 // 1MB
	temporalQueryBatchSize  = 100
	temporalResolverTimeout = 30 * time.Second
)

type workflowKey struct{ workflowID, runID string }

type requestedHostname struct {
	clusters   []string
	clusterSet map[string]struct{}
}

// Prevents Temporal visibility query injection -- do not loosen without reviewing
// the query construction in queryTemporalForHostnames.
var validResolveIdentifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,252}$`)

func validateAndDedupeResolveNodes(nodes []resolveNodeIdentifier) ([]resolveNodeIdentifier, error) {
	unique := make([]resolveNodeIdentifier, 0, len(nodes))
	seen := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		if !validResolveIdentifier.MatchString(n.ClusterID) {
			return nil, fmt.Errorf("invalid cluster_id: %q", n.ClusterID)
		}
		if !validResolveIdentifier.MatchString(n.NodeID) {
			return nil, fmt.Errorf("invalid node_id: %q", n.NodeID)
		}
		key := n.NodeID + "|" + n.ClusterID
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, n)
	}
	return unique, nil
}

func temporalQueryLiteral(value string) string {
	return strconv.Quote(value)
}

func requestedHostnameIndex(selectedNodes []resolveNodeIdentifier) ([]string, map[string]*requestedHostname) {
	hostnames := make([]string, 0)
	requestedByHostname := make(map[string]*requestedHostname)
	for _, node := range selectedNodes {
		requestedClusters, ok := requestedByHostname[node.NodeID]
		if !ok {
			requestedClusters = &requestedHostname{clusterSet: map[string]struct{}{}}
			requestedByHostname[node.NodeID] = requestedClusters
			hostnames = append(hostnames, node.NodeID)
		}
		if _, ok := requestedClusters.clusterSet[node.ClusterID]; ok {
			continue
		}
		requestedClusters.clusterSet[node.ClusterID] = struct{}{}
		requestedClusters.clusters = append(requestedClusters.clusters, node.ClusterID)
	}
	return hostnames, requestedByHostname
}

func workflowScriptName(workflowExecution *workflowpb.WorkflowExecutionInfo) (string, bool) {
	return core.WorkflowKeywordSearchAttribute(workflowExecution, core.SearchAttributeScriptWorkflowName)
}

func isRegisteredSlurmOnDrainWorkflowExecution(workflowExecution *workflowpb.WorkflowExecutionInfo, onDrainScriptWorkflows map[string]struct{}) bool {
	workflowType := workflowExecution.GetType().GetName()
	scriptWorkflowName, ok := workflowScriptName(workflowExecution)
	if !ok {
		return false
	}
	if workflowType != core.ScriptWorkflowName {
		return false
	}
	_, ok = onDrainScriptWorkflows[scriptWorkflowName]
	return ok
}

func isSeedStubBreakfixWorkflowExecution(workflowExecution *workflowpb.WorkflowExecutionInfo) bool {
	workflowType := workflowExecution.GetType().GetName()
	scriptWorkflowName, ok := workflowScriptName(workflowExecution)
	if !ok || workflowType != slurmseed.StubBreakfixWorkflowName {
		return false
	}
	createdBy, ok := core.WorkflowKeywordSearchAttribute(workflowExecution, core.SearchAttributeCreatedBy)
	return ok &&
		createdBy == slurmseed.SeedCreatedBy &&
		scriptWorkflowName == slurmseed.SeedScriptWorkflowName
}

func isVerifiedHistoryWorkflowExecution(workflowExecution *workflowpb.WorkflowExecutionInfo, onDrainScriptWorkflows map[string]struct{}) bool {
	return isRegisteredSlurmOnDrainWorkflowExecution(workflowExecution, onDrainScriptWorkflows) ||
		isSeedStubBreakfixWorkflowExecution(workflowExecution)
}

func workflowExecutionNode(workflowExecution *workflowpb.WorkflowExecutionInfo) (string, string, bool) {
	hostname, ok := core.WorkflowKeywordSearchAttribute(workflowExecution, core.SearchAttributeHostname)
	if !ok {
		return "", "", false
	}
	clusterID, ok := core.WorkflowKeywordSearchAttribute(workflowExecution, core.SearchAttributeClusterID)
	if !ok {
		return "", "", false
	}
	return hostname, clusterID, true
}

func temporalWorkflowVisibilityQuery(hostnames []string, tenantUUID uuid.UUID) string {
	hostnameConditions := make([]string, 0, len(hostnames))
	for _, hostname := range hostnames {
		hostnameConditions = append(hostnameConditions, fmt.Sprintf("%s = %s", core.SearchAttributeHostname, temporalQueryLiteral(hostname)))
	}
	query := fmt.Sprintf("(%s) AND WorkflowType = %s AND ExecutionStatus = %s", strings.Join(hostnameConditions, " OR "), temporalQueryLiteral(core.ScriptWorkflowName), temporalQueryLiteral("Running"))
	if tenantClause := core.WorkflowTenantVisibilityQueryClause(tenantUUID); tenantClause != "" {
		query += " AND " + tenantClause
	}
	return query
}

func historyVerificationWorkflowTypeQuery() string {
	return fmt.Sprintf("(WorkflowType = %s OR WorkflowType = %s)", temporalQueryLiteral(core.ScriptWorkflowName), temporalQueryLiteral(slurmseed.StubBreakfixWorkflowName))
}

func slurmOnDrainScriptWorkflowNames(ctx context.Context, activities *slurmActivities) (map[string]struct{}, error) {
	if activities == nil || activities.store == nil {
		return nil, fmt.Errorf("slurm entrypoint store is not configured")
	}
	entrypoints, err := activities.store.GetLatestEntrypoints(ctx, scriptrt.EntrypointTypeOnDrainNode)
	if err != nil {
		return nil, fmt.Errorf("get Slurm on-drain entrypoints: %w", err)
	}
	scriptWorkflows := make(map[string]struct{}, len(entrypoints))
	for _, entrypoint := range entrypoints {
		scriptWorkflowName := entrypoint.ScriptName() + "/" + entrypoint.WorkflowName()
		scriptWorkflows[scriptWorkflowName] = struct{}{}
	}
	return scriptWorkflows, nil
}

func (se *slurmEndpoints) resolveNodeWorkflowsEndpoint(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxResolveBodySize)
	var req resolveNodeWorkflowsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		if strings.Contains(err.Error(), "http: request body too large") {
			writeErrorResponse(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeErrorResponse(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Nodes) == 0 {
		writeErrorResponse(w, http.StatusBadRequest, "nodes list cannot be empty")
		return
	}
	if len(req.Nodes) > maxResolveNodes {
		writeErrorResponse(w, http.StatusBadRequest, fmt.Sprintf("too many nodes (max %d)", maxResolveNodes))
		return
	}
	requestedNodes, err := validateAndDedupeResolveNodes(req.Nodes)
	if err != nil {
		writeErrorResponse(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()

	historyNodes := make([]history.NodeIdentifier, len(requestedNodes))
	for i, node := range requestedNodes {
		historyNodes[i] = history.NodeIdentifier{
			Hostname:  node.NodeID,
			ClusterID: node.ClusterID,
		}
	}

	historyResults, err := se.history.ActiveWorkflowsForNodes(ctx, historyNodes)
	if err != nil {
		slog.Error("failed to query node history", "error", err)
		writeErrorResponse(w, http.StatusInternalServerError, "failed to query node history")
		return
	}

	unverifiedWorkflowsByNodeKey := map[string]nodeWorkflow{}
	var onDrainScriptWorkflows map[string]struct{}
	workflowClient := temporalutil.ClientFromContext(ctx)
	if workflowClient != nil {
		onDrainScriptWorkflows, err = slurmOnDrainScriptWorkflowNames(ctx, se.activities)
		if err != nil {
			slog.Error("failed to load Slurm on-drain entrypoints", "error", err)
			writeErrorResponse(w, http.StatusInternalServerError, "failed to load Slurm on-drain entrypoints")
			return
		}

		verifyCtx, verifyCancel := context.WithTimeout(ctx, temporalResolverTimeout)
		var unverifiedWorkflows []nodeWorkflow
		historyResults, unverifiedWorkflows, err = verifyHistoryWorkflowsRunning(verifyCtx, workflowClient, historyResults, onDrainScriptWorkflows)
		verifyCancel()
		if err != nil {
			slog.Error("failed to verify node history workflows in Temporal", "error", err)
			writeErrorResponse(w, http.StatusInternalServerError, "failed to verify node history workflows")
			return
		}
		for _, unverified := range unverifiedWorkflows {
			nodeKey := unverified.NodeID + "|" + unverified.ClusterID
			unverifiedWorkflowsByNodeKey[nodeKey] = unverified
		}
	}

	workflowsByNodeKey := map[string]workflowKey{}
	for _, historyWorkflow := range historyResults {
		nodeKey := historyWorkflow.Hostname + "|" + historyWorkflow.ClusterID
		workflowsByNodeKey[nodeKey] = workflowKey{historyWorkflow.WorkflowID, historyWorkflow.RunID}
	}

	nodesMissingFromHistory := make([]resolveNodeIdentifier, 0)
	for _, node := range requestedNodes {
		nodeKey := node.NodeID + "|" + node.ClusterID
		if _, ok := workflowsByNodeKey[nodeKey]; ok {
			continue
		}
		if _, ok := unverifiedWorkflowsByNodeKey[nodeKey]; ok {
			continue
		}
		nodesMissingFromHistory = append(nodesMissingFromHistory, node)
	}

	if len(nodesMissingFromHistory) > 0 && workflowClient != nil {
		visibilityCtx, visibilityCancel := context.WithTimeout(ctx, temporalResolverTimeout)
		err := queryTemporalForHostnames(visibilityCtx, workflowClient, nodesMissingFromHistory, workflowsByNodeKey, onDrainScriptWorkflows)
		visibilityCancel()
		if err != nil {
			slog.Error("failed to query Temporal visibility for node workflows", "error", err)
			writeErrorResponse(w, http.StatusInternalServerError, "failed to query Temporal visibility")
			return
		}
	}

	workflows := make([]nodeWorkflow, 0)
	nodesWithoutWorkflows := make([]resolveNodeIdentifier, 0)
	unverifiedWorkflows := make([]nodeWorkflow, 0)
	for _, node := range requestedNodes {
		nodeKey := node.NodeID + "|" + node.ClusterID
		if workflow, ok := workflowsByNodeKey[nodeKey]; ok {
			workflows = append(workflows, nodeWorkflow{
				WorkflowID: workflow.workflowID,
				RunID:      workflow.runID,
				NodeID:     node.NodeID,
				ClusterID:  node.ClusterID,
			})
		} else if unverified, ok := unverifiedWorkflowsByNodeKey[nodeKey]; ok {
			unverifiedWorkflows = append(unverifiedWorkflows, unverified)
		} else {
			nodesWithoutWorkflows = append(nodesWithoutWorkflows, resolveNodeIdentifier{NodeID: node.NodeID, ClusterID: node.ClusterID})
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resolveNodeWorkflowsResponse{
		Workflows:             workflows,
		NodesWithoutWorkflows: nodesWithoutWorkflows,
		UnverifiedWorkflows:   unverifiedWorkflows,
	})
}

// verifyHistoryWorkflowsRunning returns verified history mappings and separately reports live
// executions that exist but lack enough Temporal proof to act on safely.
func verifyHistoryWorkflowsRunning(
	ctx context.Context,
	workflowClient temporalutil.WorkflowLister,
	historyWorkflows []history.NodeWorkflow,
	onDrainScriptWorkflows map[string]struct{},
) ([]history.NodeWorkflow, []nodeWorkflow, error) {
	if len(historyWorkflows) == 0 {
		return historyWorkflows, nil, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	workflowIDs := make([]string, 0, len(historyWorkflows))
	seenWorkflowIDs := make(map[string]struct{}, len(historyWorkflows))
	for _, historyWorkflow := range historyWorkflows {
		if _, ok := seenWorkflowIDs[historyWorkflow.WorkflowID]; ok {
			continue
		}
		seenWorkflowIDs[historyWorkflow.WorkflowID] = struct{}{}
		workflowIDs = append(workflowIDs, historyWorkflow.WorkflowID)
	}

	liveWorkflowByID := make(map[string]*workflowpb.WorkflowExecutionInfo, len(workflowIDs))
	for i := 0; i < len(workflowIDs); i += temporalQueryBatchSize {
		end := i + temporalQueryBatchSize
		if end > len(workflowIDs) {
			end = len(workflowIDs)
		}
		workflowIDBatch := workflowIDs[i:end]

		workflowIDConditions := make([]string, 0, len(workflowIDBatch))
		for _, workflowID := range workflowIDBatch {
			workflowIDConditions = append(workflowIDConditions, fmt.Sprintf("WorkflowId = %s", temporalQueryLiteral(workflowID)))
		}
		query := fmt.Sprintf("(%s) AND %s AND ExecutionStatus = %s", strings.Join(workflowIDConditions, " OR "), historyVerificationWorkflowTypeQuery(), temporalQueryLiteral("Running"))
		if tenantClause := core.WorkflowTenantVisibilityQueryClause(tenantUUID); tenantClause != "" {
			query += " AND " + tenantClause
		}

		executions, err := temporalutil.ListAllWorkflowExecutions(ctx, workflowClient, query)
		if err != nil {
			return nil, nil, fmt.Errorf("list workflows for history verification: %w", err)
		}
		for _, workflowExecution := range executions {
			if !core.WorkflowExecutionMatchesTenant(workflowExecution, tenantUUID) {
				continue
			}
			executionInfo := workflowExecution.GetExecution()
			if _, ok := seenWorkflowIDs[executionInfo.GetWorkflowId()]; !ok {
				continue
			}
			liveWorkflowByID[executionInfo.GetWorkflowId()] = workflowExecution
		}
	}

	verifiedWorkflows := make([]history.NodeWorkflow, 0, len(historyWorkflows))
	unverifiedWorkflows := make([]nodeWorkflow, 0)
	for _, historyWorkflow := range historyWorkflows {
		workflowExecution, ok := liveWorkflowByID[historyWorkflow.WorkflowID]
		if !ok {
			continue
		}
		executionInfo := workflowExecution.GetExecution()
		if !isVerifiedHistoryWorkflowExecution(workflowExecution, onDrainScriptWorkflows) {
			unverifiedWorkflows = append(unverifiedWorkflows, nodeWorkflow{
				WorkflowID: executionInfo.GetWorkflowId(),
				RunID:      executionInfo.GetRunId(),
				NodeID:     historyWorkflow.Hostname,
				ClusterID:  historyWorkflow.ClusterID,
			})
			continue
		}
		hostname, clusterID, ok := workflowExecutionNode(workflowExecution)
		if !ok || hostname != historyWorkflow.Hostname || clusterID != historyWorkflow.ClusterID {
			unverifiedWorkflows = append(unverifiedWorkflows, nodeWorkflow{
				WorkflowID: executionInfo.GetWorkflowId(),
				RunID:      executionInfo.GetRunId(),
				NodeID:     historyWorkflow.Hostname,
				ClusterID:  historyWorkflow.ClusterID,
			})
			continue
		}
		historyWorkflow.RunID = executionInfo.GetRunId()
		verifiedWorkflows = append(verifiedWorkflows, historyWorkflow)
	}
	return verifiedWorkflows, unverifiedWorkflows, nil
}

// queryTemporalForHostnames queries Temporal visibility in batches and paginates each batch.
func queryTemporalForHostnames(
	ctx context.Context,
	workflowClient temporalutil.WorkflowLister,
	nodesMissingFromHistory []resolveNodeIdentifier,
	workflowsByNodeKey map[string]workflowKey,
	onDrainScriptWorkflows map[string]struct{},
) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	hostnames, requestedByHostname := requestedHostnameIndex(nodesMissingFromHistory)
	candidateWorkflowsByNodeKey := map[string]workflowKey{}
	ambiguousNodeKeys := map[string]struct{}{}

	// Hold Temporal matches until all pages are read. If visibility returns two distinct running
	// breakfix workflows for the same requested node, the node stays unresolved rather than guessed.
	for i := 0; i < len(hostnames); i += temporalQueryBatchSize {
		end := i + temporalQueryBatchSize
		if end > len(hostnames) {
			end = len(hostnames)
		}
		hostnameBatch := hostnames[i:end]

		// Query by hostname first so older workflows without ClusterID remain visible; the decoded
		// search attributes below still have to prove a breakfix workflow and a unique requested node.
		query := temporalWorkflowVisibilityQuery(hostnameBatch, tenantUUID)

		executions, err := temporalutil.ListAllWorkflowExecutions(ctx, workflowClient, query)
		if err != nil {
			return fmt.Errorf("list workflows for hostnames %v: %w", hostnameBatch, err)
		}
		for _, workflowExecution := range executions {
			if !core.WorkflowExecutionMatchesTenant(workflowExecution, tenantUUID) {
				continue
			}
			if !isRegisteredSlurmOnDrainWorkflowExecution(workflowExecution, onDrainScriptWorkflows) {
				continue
			}
			executionInfo := workflowExecution.GetExecution()
			hostname, ok := core.WorkflowKeywordSearchAttribute(workflowExecution, core.SearchAttributeHostname)
			if !ok {
				continue
			}

			requestedClusters, ok := requestedByHostname[hostname]
			if !ok || len(requestedClusters.clusters) == 0 {
				continue
			}

			workflowClusterID, _ := core.WorkflowKeywordSearchAttribute(workflowExecution, core.SearchAttributeClusterID)

			candidateNodeKey := ""
			if workflowClusterID != "" {
				if _, ok := requestedClusters.clusterSet[workflowClusterID]; !ok {
					continue
				}
				candidateNodeKey = hostname + "|" + workflowClusterID
			} else if len(requestedClusters.clusters) == 1 {
				candidateNodeKey = hostname + "|" + requestedClusters.clusters[0]
			} else {
				slog.Warn("dropping ambiguous workflow visibility match without ClusterID", "hostname", hostname, "requested_clusters", requestedClusters.clusters, "workflow_id", executionInfo.GetWorkflowId(), "run_id", executionInfo.GetRunId())
				continue
			}

			candidateWorkflow := workflowKey{workflowID: executionInfo.GetWorkflowId(), runID: executionInfo.GetRunId()}
			if _, alreadyResolved := workflowsByNodeKey[candidateNodeKey]; alreadyResolved {
				continue
			}
			if _, isAmbiguous := ambiguousNodeKeys[candidateNodeKey]; isAmbiguous {
				continue
			}
			if existingWorkflow, ok := candidateWorkflowsByNodeKey[candidateNodeKey]; ok {
				if existingWorkflow != candidateWorkflow {
					delete(candidateWorkflowsByNodeKey, candidateNodeKey)
					ambiguousNodeKeys[candidateNodeKey] = struct{}{}
					slog.Warn("dropping ambiguous workflow visibility matches", "node_key", candidateNodeKey, "first_workflow_id", existingWorkflow.workflowID, "first_run_id", existingWorkflow.runID, "workflow_id", candidateWorkflow.workflowID, "run_id", candidateWorkflow.runID)
				}
				continue
			}
			candidateWorkflowsByNodeKey[candidateNodeKey] = candidateWorkflow
		}
	}

	for nodeKey, workflow := range candidateWorkflowsByNodeKey {
		if _, isAmbiguous := ambiguousNodeKeys[nodeKey]; isAmbiguous {
			continue
		}
		workflowsByNodeKey[nodeKey] = workflow
	}

	return nil
}
