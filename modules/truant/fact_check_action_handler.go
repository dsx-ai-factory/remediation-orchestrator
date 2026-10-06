// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package truant

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/sliceutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

type FactCheckActionHandler struct {
	run          FactCheckRun
	nodeProvider NodeProvider
	config       *HandlerConfig

	result *FactCheckActionHandlerResult

	// hoistDrainEventSetup records the version gate's answer so the frozen branch in
	// getRecentDrainEvents keys off the gate rather than off whether a field happens to be set.
	// The CLI host and its time zone are resolved together in Execute when it is true and the run
	// has something to evaluate.
	hoistDrainEventSetup bool
	drainEventNode       *noderegistry.DatacenterNode
	drainEventTimeZone   *time.Location
}

type HandlerConfig struct {
	MaxNodeActionsPerRun      int
	MaxDomainActionsPerRun    int
	ClusterID                 string
	ReservationIgnorePrefixes []string

	// DomainRedrainSuppressionWindow is the lookback (anchored to now) used by shouldActOnDomain
	// to decide whether a prior FACT-tagged drain on the action's hostname should suppress a new
	// domain drain. Set from FactCheckActionHandlerConfig and defaults to 72h to match fact-checks'
	// general_lookback.
	DomainRedrainSuppressionWindow time.Duration

	// When true, drain actions are routed through registered on_fact_check_drain_node /
	// on_fact_check_drain_domain Starlark entrypoints via the Trigger*Callback closures. When false,
	// DrainNode is called inline via nodeProvider. Reserve actions always run inline regardless.
	// This is the production fallback lever: flip use_entrypoints=false in the deployment TOML
	// to revert to the old code path without a code change.
	UseEntrypoints        bool
	TriggerNodeCallback   func(ctx workflow.Context, node *slurm.Node, drainReason string) error
	TriggerDomainCallback func(ctx workflow.Context, clusterID, nodePattern string, nodes []string, drainReason string) error
}

type FactCheckActionHandlerResult struct {
	NodesDrained     []string
	DomainsDrained   []string
	NodesReserved    []string
	AllNodesActioned []string
	Errors           []error
}

type domainActionContext struct {
	block  *topology.Block
	action FactCheckResult
}

func NewFactCheckActionHandler(run FactCheckRun, nodeProvider NodeProvider, config *HandlerConfig) *FactCheckActionHandler {
	return &FactCheckActionHandler{run: run, nodeProvider: nodeProvider, config: config, result: &FactCheckActionHandlerResult{}}
}

// Execute is the main entry point for the fact check action handler. It
// triggers drain entrypoints for flagged domains and nodes, and reserves nodes
// inline. Domain drains are processed first because they may cover nodes that
// also have individual actions.
//
// A node will only be acted on if:
// - It has not already been acted on in the same run by a domain action
// - It has not been drained since the last job failure in FACT
// - It is not currently drained or down
// - It is not in a SLURM reservation matching a configured ignore prefix (node actions only)
//
// Any per-action error (entrypoint dispatch, inline drain, reserve) is captured in
// result.Errors without failing the parent workflow, so one node action does not
// prevent the remaining results and metrics from being recorded.
func (h *FactCheckActionHandler) Execute(ctx workflow.Context) (*FactCheckActionHandlerResult, error) {
	logger := workflow.GetLogger(ctx)

	topo, topologyErr := h.nodeProvider.GetTopology(ctx)
	if topologyErr != nil {
		return nil, fmt.Errorf("failed to get topology: %w", topologyErr)
	}
	// Canonicalization changes downstream activity arguments, so old histories retain the
	// original FACT casing while new runs normalize before domain lookup and node deduplication.
	if workflow.GetVersion(ctx, "truant-canonicalize-fact-check-hostnames", workflow.DefaultVersion, 1) == 1 {
		h.canonicalizeResultHostnames(topo)
	}
	// One gate covers both drain-event callers below, so the whole sequence change is accounted for.
	// The scontrol host and its time zone cost two SSH round trips that the per-candidate lookup used
	// to repeat, so they are resolved once here and skipped entirely when the run has nothing to
	// evaluate. The change ID is frozen: renaming it would send in-flight executions down the wrong
	// branch on replay.
	h.hoistDrainEventSetup = workflow.GetVersion(ctx, "truant-hoist-drain-event-probes", workflow.DefaultVersion, 1) == 1
	if h.hoistDrainEventSetup && len(h.nodeActions())+len(h.domainActions()) > 0 {
		scontrolNode, nodeErr := h.nodeProvider.GetScontrolNode(ctx, false)
		if nodeErr != nil {
			return nil, fmt.Errorf("failed to get scontrol node for drain event lookups: %w", nodeErr)
		}
		timeZone, tzErr := h.nodeProvider.NodeTimeZone(ctx, scontrolNode)
		if tzErr != nil {
			return nil, fmt.Errorf("failed to get scontrol node time zone for drain event lookups: %w", tzErr)
		}
		h.drainEventNode = scontrolNode
		h.drainEventTimeZone = timeZone
	}

	actionableDomainContexts := h.actionableDomainContexts(ctx, topo)

	domainResults := workflow.NewBufferedChannel(ctx, len(actionableDomainContexts))
	for _, context := range actionableDomainContexts {
		workflow.Go(ctx, func(ctx workflow.Context) {
			if h.config.UseEntrypoints {
				hostnames := context.block.Hostnames()
				actionableHostnames := sliceutil.Filter(hostnames, func(hostname string) bool {
					return !h.nodeIsAlreadyActioned(ctx, hostname)
				})
				if len(actionableHostnames) == 0 {
					domainResults.Send(ctx, FactCheckActionHandlerResult{})
					return
				}
				if err := h.triggerDomainEntrypoint(ctx, context, actionableHostnames); err != nil {
					domainResults.Send(ctx, FactCheckActionHandlerResult{Errors: []error{err}})
					return
				}
				domainResults.Send(ctx, FactCheckActionHandlerResult{
					DomainsDrained:   []string{context.block.NodePattern},
					AllNodesActioned: actionableHostnames,
				})
				return
			}

			actionedNodes, errors := h.handleDrainDomain(ctx, context.action, context.block)
			domainsDrained := []string{}
			if len(actionedNodes) > 0 {
				domainsDrained = append(domainsDrained, context.block.NodePattern)
			}
			domainResults.Send(ctx, FactCheckActionHandlerResult{DomainsDrained: domainsDrained, AllNodesActioned: actionedNodes, Errors: errors})
		})
	}
	for i := 0; i < len(actionableDomainContexts); i++ {
		var result FactCheckActionHandlerResult
		domainResults.Receive(ctx, &result)
		h.result.Errors = append(h.result.Errors, result.Errors...)
		h.result.DomainsDrained = append(h.result.DomainsDrained, result.DomainsDrained...)
		h.result.AllNodesActioned = append(h.result.AllNodesActioned, result.AllNodesActioned...)
	}

	actionableNodes := h.actionableNodes(ctx, actionableDomainContexts)
	nodeResults := workflow.NewBufferedChannel(ctx, len(actionableNodes))
	for _, result := range actionableNodes {
		workflow.Go(ctx, func(ctx workflow.Context) {
			switch strings.ToLower(result.Action) {
			case "drain":
				logger.Info("processing drain node", "hostname", result.Hostname)
				if h.config.UseEntrypoints {
					if err := h.triggerNodeEntrypoint(ctx, result); err != nil {
						nodeResults.Send(ctx, FactCheckActionHandlerResult{Errors: []error{err}})
						return
					}
					nodeResults.Send(ctx, FactCheckActionHandlerResult{NodesDrained: []string{result.Hostname}, AllNodesActioned: []string{result.Hostname}})
					return
				}
				if err := h.handleDrainNode(ctx, result); err != nil {
					nodeResults.Send(ctx, FactCheckActionHandlerResult{Errors: []error{err}})
					return
				}
				nodeResults.Send(ctx, FactCheckActionHandlerResult{NodesDrained: []string{result.Hostname}, AllNodesActioned: []string{result.Hostname}})
			case "reserve":
				logger.Info("processing reserve node", "hostname", result.Hostname)
				if err := h.handleReserveNode(ctx, result); err != nil {
					nodeResults.Send(ctx, FactCheckActionHandlerResult{Errors: []error{err}})
					return
				}
				nodeResults.Send(ctx, FactCheckActionHandlerResult{NodesReserved: []string{result.Hostname}, AllNodesActioned: []string{result.Hostname}})
			}
		})
	}
	for i := 0; i < len(actionableNodes); i++ {
		var result FactCheckActionHandlerResult
		nodeResults.Receive(ctx, &result)
		h.result.Errors = append(h.result.Errors, result.Errors...)
		h.result.NodesDrained = append(h.result.NodesDrained, result.NodesDrained...)
		h.result.NodesReserved = append(h.result.NodesReserved, result.NodesReserved...)
		h.result.AllNodesActioned = append(h.result.AllNodesActioned, result.AllNodesActioned...)
	}
	return h.result, nil
}

// getRecentDrainEvents queries drain events for one node, reusing the run's resolved CLI host and
// time zone when the hoist is enabled. Frozen: the un-hoisted branch exists only for executions
// recorded before this rollout. Remove it once no handle_fact_check_results execution predates the
// rollout.
//
// The branch keys off the version gate, not off drainEventNode being set, so a setup value that
// went missing surfaces as GetRecentDrainEventsVia's error rather than as a silent return to the
// three-round-trips-per-node path this rollout exists to remove.
func (h *FactCheckActionHandler) getRecentDrainEvents(ctx workflow.Context, hostname string, start time.Time, limit int) ([]*slurm.DrainEvent, error) {
	if h.hoistDrainEventSetup {
		return h.nodeProvider.GetRecentDrainEventsVia(ctx, h.drainEventNode, h.drainEventTimeZone, hostname, start, time.Time{}, limit)
	}
	return h.nodeProvider.GetRecentDrainEvents(ctx, hostname, start, time.Time{}, limit)
}

func (h *FactCheckActionHandler) canonicalizeResultHostnames(topo *topology.Topology) {
	for i := range h.run.Results {
		hostname, err := canonicalFactHostname(topo, h.run.Results[i].Hostname)
		if err == nil {
			h.run.Results[i].Hostname = hostname
		}
	}
}

// canonicalFactHostname returns the exact Slurm topology hostname for a FACT-provided hostname.
// It preserves exact matches, resolves a single case-insensitive match to Slurm's spelling, and
// returns an error when the hostname is missing or matches multiple topology nodes.
func canonicalFactHostname(topo *topology.Topology, hostname string) (string, error) {
	canonicalHostname := ""
	for _, block := range topo.Blocks {
		for _, candidate := range block.Hostnames() {
			if candidate == hostname {
				return candidate, nil
			}
			if !strings.EqualFold(candidate, hostname) {
				continue
			}
			if canonicalHostname == "" {
				canonicalHostname = candidate
				continue
			}
			if canonicalHostname != candidate {
				return "", fmt.Errorf("hostname %q matches multiple topology nodes", hostname)
			}
		}
	}
	if canonicalHostname == "" {
		return "", fmt.Errorf("hostname %q did not match any topology node", hostname)
	}
	return canonicalHostname, nil
}

// actionableDomainContexts returns the domain actions that should be acted on after filtering out
// domains already drained by the handler with the same reason, and after filtering out blocks with
// no hostnames. Blocks with empty hostname lists are dropped (with a warning) to avoid dispatching
// no-op domain drains; note that pattern enumeration errors surface earlier at topology load time,
// so an empty list here means the block genuinely has no nodes. The result is capped at
// MaxDomainActionsPerRun — with zero-value meaning no domains are dispatched, so production
// configs should set a positive value.
func (h *FactCheckActionHandler) actionableDomainContexts(ctx workflow.Context, topo *topology.Topology) []domainActionContext {
	logger := workflow.GetLogger(ctx)
	actionableDomainContexts := sliceutil.Filter(h.domainActionContexts(topo), func(context domainActionContext) bool {
		if !h.shouldActOnDomain(ctx, context.action) {
			return false
		}
		if len(context.block.Hostnames()) == 0 {
			logger.Warn("dropping domain action: block has no hostnames",
				"block", context.block.NodePattern, "action_hostname", context.action.Hostname)
			return false
		}
		return true
	})
	maxDomains := min(h.config.MaxDomainActionsPerRun, len(actionableDomainContexts))
	return actionableDomainContexts[:maxDomains]
}

func (h *FactCheckActionHandler) domainActionContexts(topo *topology.Topology) []domainActionContext {
	contexts := sliceutil.Map(h.domainActions(), func(result FactCheckResult) domainActionContext {
		block, err := topo.FindBlockForHostname(result.Hostname)
		if err != nil || block == nil {
			return domainActionContext{}
		}
		return domainActionContext{block: block, action: result}
	})

	// Filter out entries where no block was found for the hostname.
	contexts = sliceutil.Filter(contexts, func(ctx domainActionContext) bool {
		return ctx.block != nil
	})

	// Remove duplicate blocks by sorting and compacting.
	slices.SortFunc(contexts, func(a, b domainActionContext) int {
		return strings.Compare(a.block.Name, b.block.Name)
	})
	return slices.CompactFunc(contexts, func(first, second domainActionContext) bool {
		return first.block.Name == second.block.Name
	})
}

func (h *FactCheckActionHandler) domainActions() []FactCheckResult {
	return sliceutil.Filter(h.run.Results, func(result FactCheckResult) bool {
		return strings.EqualFold(result.Action, "drain-domain")
	})
}

// shouldActOnDomain suppresses a domain drain when the action's hostname already has a prior
// FACT domain drain inside DomainRedrainSuppressionWindow (anchored to now). The window matches
// fact-checks' general_lookback so a domain drain only fires once per lookback turnover — once
// the original triggering failures age out, DomainFailureRule can legitimately re-trip on fresh
// data. Per-node FACT drains share the [FACT] tag with domain drains, so they must not count
// here — see isFactDomainDrain.
func (h *FactCheckActionHandler) shouldActOnDomain(ctx workflow.Context, result FactCheckResult) bool {
	logger := workflow.GetLogger(ctx)
	windowStart := workflow.Now(ctx).Add(-h.config.DomainRedrainSuppressionWindow)
	drainEvents, err := h.getRecentDrainEvents(ctx, result.Hostname, windowStart, 0)
	if err != nil {
		logger.Error("failed to get recent drain events", "error", err, "hostname", result.Hostname)
		return false
	}
	for _, event := range drainEvents {
		if isFactDomainDrain(event.Reason) {
			logger.Info("suppressing domain drain: recent FACT domain drain in window",
				"hostname", result.Hostname,
				"prior_drain_start", event.StartTime,
				"prior_drain_reason", event.Reason,
				"window_start", windowStart)
			return false
		}
	}
	return true
}

// isFactDomainDrain identifies drain events emitted by fact-checks' DomainFailureRule. The [FACT]
// tag alone is shared by per-node FACT drains, so we additionally require the "Domain experienced"
// marker that DomainFailureRule.evaluate builds into the reason string (see rules.py:250 in the
// fact-checks repo). Swap this for HasAllTags("FACT", "DOMAIN") if fact-checks ever emits a
// distinct tag.
func isFactDomainDrain(reason string) bool {
	if !slurm.ParseDrainReason(reason).HasTag("FACT") {
		return false
	}
	return strings.Contains(reason, "Domain experienced")
}

// Retrieve the list of nodes to be acted on by domain actions
func (h *FactCheckActionHandler) domainActionNodes(domainActionContexts []domainActionContext) []string {
	domainNodes := sliceutil.Map(domainActionContexts, func(context domainActionContext) []string {
		return context.block.Hostnames()
	})
	var allNodes []string
	for _, nodes := range domainNodes {
		allNodes = append(allNodes, nodes...)
	}
	return allNodes
}

// actionableNodes returns the individual node actions that should be acted on, excluding nodes
// covered by a domain action in the same run and nodes that shouldActOnNode rejects (already
// drained/reserved, in an ignored reservation, or recently drained for the current FACT failure).
// The result is capped at MaxNodeActionsPerRun — with zero-value meaning no nodes are dispatched,
// so production configs should set a positive value.
func (h *FactCheckActionHandler) actionableNodes(ctx workflow.Context, actionableDomainContexts []domainActionContext) []FactCheckResult {
	actionedNodesFromDomains := h.domainActionNodes(actionableDomainContexts)
	nodeActionsNotFromDomains := sliceutil.Filter(h.nodeActions(), func(result FactCheckResult) bool {
		return !slices.Contains(actionedNodesFromDomains, result.Hostname)
	})
	actionableNodeActions := make([]FactCheckResult, 0)
	logger := workflow.GetLogger(ctx)
	checkReservationConflicts := workflow.GetVersion(ctx, "truant-check-reservation-conflicts", workflow.DefaultVersion, 1) == 1
	capBeforeChecks := workflow.GetVersion(ctx, "truant-cap-node-actions-before-checks", workflow.DefaultVersion, 1) == 1

	for _, result := range nodeActionsNotFromDomains {
		if capBeforeChecks && len(actionableNodeActions) >= h.config.MaxNodeActionsPerRun {
			break
		}
		if strings.EqualFold(result.Action, "reserve") && strings.TrimSpace(result.Reservation) == "" {
			logger.Warn("reserve action has no reservation name; skipping", "hostname", result.Hostname)
			continue
		}
		node, err := h.nodeProvider.GetNodeByKey(ctx, result.Hostname, false)
		if err != nil {
			// FACT can contain hostnames that do not correspond to a Slurm node.
			logger.Info("failed to get node; skipping", "hostname", result.Hostname, "error", err)
			continue
		}
		result.Hostname = node.NodeID
		if h.shouldActOnNode(ctx, result, node) {
			if checkReservationConflicts && strings.EqualFold(result.Action, "reserve") {
				conflicts, err := h.nodeProvider.GetNodeReservationConflicts(ctx, result.Hostname, result.Reservation)
				if err != nil {
					logger.Error("failed to check reservation conflicts; skipping", "hostname", result.Hostname, "reservation", result.Reservation, "error", err)
					continue
				}
				if len(conflicts) > 0 {
					logger.Info("node has overlapping reservations; skipping", "hostname", result.Hostname, "reservations", conflicts)
					continue
				}
			}
			actionableNodeActions = append(actionableNodeActions, result)
		}
	}

	maxNodes := min(h.config.MaxNodeActionsPerRun, len(actionableNodeActions))
	return actionableNodeActions[:maxNodes]
}

func (h *FactCheckActionHandler) nodeActions() []FactCheckResult {
	return sliceutil.Filter(h.run.Results, func(result FactCheckResult) bool {
		return strings.EqualFold(result.Action, "drain") || strings.EqualFold(result.Action, "reserve")
	})
}

// Checks if the node should be acted on by the handler. In particular, we don't want to drain a node that has already
// been drained or reserved. We also don't want to drain a node that we're already drained since the last job failure in FACT.
func (h *FactCheckActionHandler) shouldActOnNode(ctx workflow.Context, result FactCheckResult, node *slurm.Node) bool {
	logger := workflow.GetLogger(ctx)

	if h.nodeIsAlreadyActionedNode(ctx, node) {
		return false
	}

	// Get drain events after the last failure time. If there are any, don't drain.
	drainEvents, err := h.getRecentDrainEvents(ctx, result.Hostname, result.LastFailureAt, 1)
	if err != nil {
		logger.Error("failed to get recent drain events", "error", err, "hostname", result.Hostname, "last_failure_at", result.LastFailureAt)
		return false
	}
	return len(drainEvents) == 0
}

// Checks if the node is already actioned by the handler, or if it is otherwise already drained
// or in a reservation whose name matches one of the configured ignore prefixes.
func (h *FactCheckActionHandler) nodeIsAlreadyActioned(ctx workflow.Context, hostname string) bool {
	logger := workflow.GetLogger(ctx)

	node, err := h.nodeProvider.GetNodeByKey(ctx, hostname, false)
	if err != nil {
		// Occasionally FACT gets bad node data; we just skip these nodes.
		logger.Info("failed to get node; skipping", "hostname", hostname, "error", err)
		return true
	}
	return h.nodeIsAlreadyActionedNode(ctx, node)
}

func (h *FactCheckActionHandler) nodeIsAlreadyActionedNode(ctx workflow.Context, node *slurm.Node) bool {
	logger := workflow.GetLogger(ctx)
	hostname := node.NodeID
	isDrainedOrDown := slices.ContainsFunc(node.ScontrolState, func(s string) bool {
		return slices.Contains([]string{"DRAIN", "DOWN"}, s)
	})
	if isDrainedOrDown {
		logger.Info("node is already drained or down; skipping", "hostname", hostname)
		return true
	}
	if h.nodeHasIgnoredReservation(node) {
		logger.Info("node is in a reservation matching an ignore prefix; skipping", "hostname", hostname)
		return true
	}
	return false
}

// nodeHasIgnoredReservation checks whether any of the node's active reservations match
// a configured ignore prefix. This mirrors fact-checks' reservation_ignore_prefixes behavior:
// nodes managed by other systems (e.g. oos_* reservations) are protected from fact-check actions.
func (h *FactCheckActionHandler) nodeHasIgnoredReservation(node *slurm.Node) bool {
	if len(h.config.ReservationIgnorePrefixes) == 0 {
		return false
	}
	for _, reservation := range node.ActiveReservations {
		for _, prefix := range h.config.ReservationIgnorePrefixes {
			if strings.HasPrefix(reservation, prefix) {
				return true
			}
		}
	}
	return false
}

// handleDrainNode is the inline drain path used when UseEntrypoints is false.
func (h *FactCheckActionHandler) handleDrainNode(ctx workflow.Context, result FactCheckResult) error {
	logger := workflow.GetLogger(ctx)
	logger.Info("draining node", "hostname", result.Hostname)

	err := h.nodeProvider.DrainNode(ctx, result.Hostname, result.DrainReason, false)
	if err != nil {
		logger.Error("failed to drain node", "error", err, "hostname", result.Hostname)
		return fmt.Errorf("failed to drain node: %w", err)
	}
	return nil
}

// handleDrainDomain is the inline domain-drain path used when UseEntrypoints is false. It skips
// nodes that nodeIsAlreadyActioned rejects (currently DRAIN/DOWN or in an ignored reservation)
// and drains the survivors in one scontrol call. Batching matters here: each per-node drain
// opened its own Teleport connection, so a full rack could exhaust factCheckWorkflowTimeout.
//
// A failed batch is reported as a single error covering the whole domain. scontrol applies a node
// list element by element and does not say which entries it rejected (see BulkSetSlurmState), so
// on failure an unknown subset may already be drained. The attempted nodes are logged rather than
// returned as actioned: reporting them would claim drains that cannot be confirmed, and the next
// run re-evaluates each node through nodeIsAlreadyActioned anyway.
func (h *FactCheckActionHandler) handleDrainDomain(ctx workflow.Context, result FactCheckResult, block *topology.Block) ([]string, []error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("draining domain", "block", block.NodePattern)

	// Frozen: this branch only replays histories recorded before the batch rollout. The Temporal
	// test environment always reports the newest version, so it is unreachable from tests — do not
	// edit it. Remove once no handle_fact_check_results execution predates the rollout.
	if workflow.GetVersion(ctx, "truant-bulk-drain-domain", workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		actionedNodes := []string{}
		errors := []error{}
		for _, node := range block.Hostnames() {
			nodeResult := FactCheckResult{Hostname: node, DrainReason: result.DrainReason}
			if h.nodeIsAlreadyActioned(ctx, node) {
				continue
			}
			if err := h.handleDrainNode(ctx, nodeResult); err != nil {
				errors = append(errors, fmt.Errorf("failed to drain node %s: %w", node, err))
				continue
			}
			actionedNodes = append(actionedNodes, node)
		}
		return actionedNodes, errors
	}

	actionableNodes := []string{}
	for _, node := range block.Hostnames() {
		if h.nodeIsAlreadyActioned(ctx, node) {
			continue
		}
		actionableNodes = append(actionableNodes, node)
	}
	if len(actionableNodes) == 0 {
		return []string{}, []error{}
	}

	if err := h.nodeProvider.BulkDrain(ctx, actionableNodes, result.DrainReason, false); err != nil {
		// Log the attempted nodes: scontrol may have drained some of them, and nothing else records
		// which nodes a domain drain covered.
		logger.Error("failed to drain domain; an unknown subset may already be drained",
			"block", block.NodePattern, "nodes", actionableNodes, "node_count", len(actionableNodes), "error", err)
		return []string{}, []error{fmt.Errorf("failed to drain domain %s (%d nodes attempted, drained subset unknown): %w", block.NodePattern, len(actionableNodes), err)}
	}
	logger.Info("drained domain", "block", block.NodePattern, "nodes", actionableNodes, "node_count", len(actionableNodes))
	return actionableNodes, []error{}
}

func (h *FactCheckActionHandler) handleReserveNode(ctx workflow.Context, result FactCheckResult) error {
	logger := workflow.GetLogger(ctx)
	logger.Info("reserving node", "hostname", result.Hostname)

	err := h.nodeProvider.AddNodeToReservation(ctx, result.Hostname, result.Reservation, false)
	if err != nil {
		logger.Error("failed to reserve node", "error", err, "hostname", result.Hostname)
		return fmt.Errorf("failed to reserve node: %w", err)
	}
	return nil
}

func (h *FactCheckActionHandler) triggerNodeEntrypoint(ctx workflow.Context, result FactCheckResult) error {
	node, err := h.nodeProvider.GetNodeByKey(ctx, result.Hostname, false)
	if err != nil {
		return fmt.Errorf("failed to get node %s: %w", result.Hostname, err)
	}
	if err := h.config.TriggerNodeCallback(ctx, node, result.DrainReason); err != nil {
		return fmt.Errorf("failed to trigger on_fact_check_drain_node callbacks for %s: %w", result.Hostname, err)
	}
	return nil
}

func (h *FactCheckActionHandler) triggerDomainEntrypoint(ctx workflow.Context, context domainActionContext, nodes []string) error {
	if err := h.config.TriggerDomainCallback(ctx, h.config.ClusterID, context.block.NodePattern, nodes, context.action.DrainReason); err != nil {
		return fmt.Errorf("failed to trigger on_fact_check_drain_domain callbacks for %s: %w", context.block.NodePattern, err)
	}
	return nil
}
