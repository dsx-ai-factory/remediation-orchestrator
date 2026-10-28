// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type CommandMode string

const (
	CommandModeState         CommandMode = "state"
	CommandModeTemplate      CommandMode = "template"
	CommandModeSample        CommandMode = "sample"
	CommandModePassthrough   CommandMode = "passthrough"
	CommandModeSilentSuccess CommandMode = "silent_success"
)

type CommandResponse struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Action   ActionResult
}

type RenderContext struct {
	Node                 NodeState
	nodesSnapshot        func() []NodeState
	nodesPage            func(string, int) ([]NodeState, int)
	reservationsSnapshot func() []Reservation
	recordVeracityUpload func(string, VeracityUploadRecord)
	lookupVeracityUpload func(string) (VeracityUploadRecord, bool)
	uploadToObjectStore  func(string, []byte) error
	ClusterID            string
	Scenario             *Scenario
	Event                Event
	Mode                 CommandMode
	Action               ActionResult
	Now                  time.Time
	ControllersDown      bool
}

// RecordVeracityUpload stores a veracity submit's outcome via a closure
// injected at RenderContext construction, since renderers only ever see
// RenderContext, never *ClusterState directly. Nil-checked because a
// zero-value RenderContext (e.g. in a test) is otherwise a valid, harmless
// no-op rather than a panic.
func (c RenderContext) RecordVeracityUpload(runID string, record VeracityUploadRecord) {
	if c.recordVeracityUpload == nil {
		return
	}
	c.recordVeracityUpload(runID, record)
}

// LookupVeracityUpload returns the previously recorded outcome for runID
// via a closure injected at RenderContext construction, so a status poll
// can report a submit's outcome without recomputing it from current fault
// state. The bool reports whether an outcome has been recorded yet.
func (c RenderContext) LookupVeracityUpload(runID string) (VeracityUploadRecord, bool) {
	if c.lookupVeracityUpload == nil {
		return VeracityUploadRecord{}, false
	}
	return c.lookupVeracityUpload(runID)
}

// UploadToObjectStore returns the exact ErrObjectStoreUploaderNotConfigured
// value ClusterState.UploadToObjectStore returns, rather than a distinct
// sentinel, so a single errors.Is check covers both a nil closure (test
// RenderContext) and a ClusterState with no uploader configured.
func (c RenderContext) UploadToObjectStore(key string, data []byte) error {
	if c.uploadToObjectStore == nil {
		return ErrObjectStoreUploaderNotConfigured
	}
	return c.uploadToObjectStore(key, data)
}

func (c RenderContext) Nodes() []NodeState {
	if c.nodesSnapshot == nil {
		return nil
	}
	return c.nodesSnapshot()
}

// NodesPage keeps live pagination independent of the callback's node snapshot.
func (c RenderContext) NodesPage(afterNodeID string, limit int) ([]NodeState, int) {
	if c.nodesPage == nil {
		return nil, 0
	}
	return c.nodesPage(afterNodeID, limit)
}

// Reservations caches its first read so node-only callbacks need no reservation copy.
func (c RenderContext) Reservations() []Reservation {
	if c.reservationsSnapshot == nil {
		return nil
	}
	return c.reservationsSnapshot()
}

type RendererFunc func(RenderContext) (CommandResponse, bool, error)

func (c *ClusterState) ResolveCommand(nodeID, command string) (CommandResponse, error) {
	return c.ResolveEvent(ClassifySSHCommand(nodeID, command))
}

func (c *ClusterState) ResolveEvent(event Event) (CommandResponse, error) {
	return c.ResolveEventWithRenderer(event, nil)
}

// ResolveEventWithRenderer lets callers customize responses without bypassing
// the state machine. Node and Nodes form a post-action snapshot so custom
// responses reflect this command's effects even if later commands change nodes.
// Optional node IDs bound copying for callbacks that need only part of the
// inventory. Nil captures all nodes; a non-nil empty slice captures none.
// NodesPage keeps ordinary live pagination, and Reservations captures live state
// on first access, so callbacks that only need nodes avoid copying either.
// A declined callback always uses ordinary Go rendering with unfiltered, lazy
// inventory and reservation access regardless of the callback's snapshot scope.
// This preserves built-in renderer behavior without applying the command again.
func (c *ClusterState) ResolveEventWithRenderer(event Event, renderer RendererFunc, snapshotNodeIDs ...string) (CommandResponse, error) {
	if event.NodeID == "" {
		return CommandResponse{}, fmt.Errorf("event node id is required")
	}

	result, ctx, registry, err := c.resolveEventContext(event, renderer != nil, snapshotNodeIDs)
	if err != nil {
		return CommandResponse{}, err
	}

	var response CommandResponse
	var outcome CommandOutcome
	if renderer != nil {
		var handled bool
		response, handled, err = renderer(ctx)
		if err != nil {
			return CommandResponse{}, err
		}
		if handled {
			outcome = OutcomeOverride
		} else {
			ctx.nodesSnapshot = sync.OnceValue(c.ListNodes)
			ctx.reservationsSnapshot = sync.OnceValue(c.reservationsSnapshot)
			response, outcome, err = renderCommand(registry, ctx)
		}
	} else {
		response, outcome, err = renderCommand(registry, ctx)
	}
	if err != nil {
		return CommandResponse{}, err
	}
	c.recordCoverage(CommandCoverageEntry{
		NodeID:  event.NodeID,
		Command: event.Command,
		Mode:    ctx.Mode,
		Outcome: outcome,
	})
	response.Action = result
	return response, nil
}

func (c *ClusterState) resolveEventContext(event Event, captureSnapshot bool, snapshotNodeIDs []string) (ActionResult, RenderContext, *RendererRegistry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Reject a bad scope before a command can change state but fail to render.
	if captureSnapshot {
		for _, nodeID := range snapshotNodeIDs {
			if _, ok := c.nodes[nodeID]; !ok {
				return ActionResult{}, RenderContext{}, nil, fmt.Errorf("snapshot node %q not found", nodeID)
			}
		}
	}
	now := c.clockNow()
	result, err := c.applyEventLocked(event, now)
	if err != nil {
		return ActionResult{}, RenderContext{}, nil, err
	}
	ctx, registry, err := c.renderContextLocked(event, result, now, captureSnapshot, snapshotNodeIDs)
	if err != nil {
		return ActionResult{}, RenderContext{}, nil, err
	}
	return result, ctx, registry, nil
}

func (c *ClusterState) renderContextLocked(event Event, result ActionResult, now time.Time, captureSnapshot bool, snapshotNodeIDs []string) (RenderContext, *RendererRegistry, error) {
	node, ok := c.nodes[event.NodeID]
	if !ok {
		return RenderContext{}, nil, fmt.Errorf("node %q not found", event.NodeID)
	}
	var scenario *Scenario
	if !event.Control {
		scenario = c.scenarios[event.NodeID]
	}
	mode := CommandModePassthrough
	if scenario != nil {
		if scenarioMode, ok := scenario.CommandMode(event.Command); ok {
			mode = scenarioMode
		}
	}
	ctx := RenderContext{
		Node:                 c.nodeSnapshotLocked(node),
		nodesSnapshot:        sync.OnceValue(c.ListNodes),
		nodesPage:            c.ListNodesPage,
		reservationsSnapshot: sync.OnceValue(c.reservationsSnapshot),
		recordVeracityUpload: c.RecordVeracityUpload,
		lookupVeracityUpload: c.LookupVeracityUpload,
		uploadToObjectStore:  c.UploadToObjectStore,
		ClusterID:            c.clusterID,
		Scenario:             scenario,
		Event:                event,
		Mode:                 mode,
		Action:               result,
		Now:                  now,
		ControllersDown:      c.controllersDown,
	}
	if captureSnapshot {
		var nodes []NodeState
		if snapshotNodeIDs == nil {
			nodes = c.nodesSnapshotLocked()
		} else {
			nodes = make([]NodeState, 0, len(snapshotNodeIDs))
			seen := make(map[string]bool, len(snapshotNodeIDs))
			for _, nodeID := range snapshotNodeIDs {
				if seen[nodeID] {
					continue
				}
				seen[nodeID] = true
				nodes = append(nodes, c.nodeSnapshotLocked(c.nodes[nodeID]))
			}
		}
		ctx.nodesSnapshot = func() []NodeState { return nodes }
	}
	return ctx, c.renderers, nil
}

func (c *ClusterState) nodeSnapshotLocked(node *NodeState) NodeState {
	cloned := node.Clone()
	cloned.Domain = c.nodeDomains[node.ID]
	cloned.ScenarioTotalChecks = 0
	if scenario := c.scenarios[node.ID]; scenario != nil {
		cloned.ScenarioTotalChecks = scenario.TotalChecks
	}
	return cloned
}

func (c *ClusterState) nodesSnapshotLocked() []NodeState {
	nodes := make([]NodeState, 0, len(c.nodes))
	for _, node := range c.nodes {
		nodes = append(nodes, c.nodeSnapshotLocked(node))
	}
	return nodes
}

func (c *ClusterState) reservationsSnapshot() []Reservation {
	c.mu.RLock()
	defer c.mu.RUnlock()

	reservations := make([]Reservation, 0, len(c.reservations))
	for _, reservation := range c.reservations {
		reservations = append(reservations, reservation.Clone())
	}
	return reservations
}

func renderCommand(registry *RendererRegistry, ctx RenderContext) (CommandResponse, CommandOutcome, error) {
	switch ctx.Mode {
	case CommandModeSilentSuccess:
		return CommandResponse{}, OutcomeSilentSuccess, nil
	case CommandModeSample:
		if response, ok, err := renderSample(ctx); ok || err != nil {
			return response, OutcomeSample, err
		}
	case CommandModeState, CommandModeTemplate, CommandModePassthrough, "":
	default:
		return unmatchedCommandResponse(ctx), OutcomeUnmatched, nil
	}

	if registry == nil {
		registry = NewRendererRegistry()
	}
	response, handled, err := registry.Render(ctx)
	if handled || err != nil {
		return response, OutcomeRenderer, err
	}
	response, handled, err = registry.RenderFallback(ctx)
	if handled || err != nil {
		return response, OutcomeFallback, err
	}
	return unmatchedCommandResponse(ctx), OutcomeUnmatched, nil
}

func renderSample(ctx RenderContext) (CommandResponse, bool, error) {
	if ctx.Scenario == nil {
		return CommandResponse{}, false, nil
	}
	sample, ok := ctx.Scenario.SampleFor(ctx.Event.Command, ctx.Node.State)
	if !ok {
		return CommandResponse{}, false, nil
	}
	path := sample.Path
	if !filepath.IsAbs(path) && ctx.Scenario.BaseDir != "" {
		path = filepath.Join(ctx.Scenario.BaseDir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return CommandResponse{}, true, fmt.Errorf("read sample %q: %w", sample.Path, err)
	}

	var encoded struct {
		Stdout   *string `json:"stdout"`
		Stderr   *string `json:"stderr"`
		ExitCode *int    `json:"exit_code"`
	}
	if err := json.Unmarshal(data, &encoded); err == nil && (encoded.Stdout != nil || encoded.Stderr != nil || encoded.ExitCode != nil) {
		response := CommandResponse{}
		if encoded.Stdout != nil {
			response.Stdout = *encoded.Stdout
		}
		if encoded.Stderr != nil {
			response.Stderr = *encoded.Stderr
		}
		if encoded.ExitCode != nil {
			response.ExitCode = *encoded.ExitCode
		}
		return response, true, nil
	}
	return CommandResponse{Stdout: string(data)}, true, nil
}

func unmatchedCommandResponse(ctx RenderContext) CommandResponse {
	policy := UnmatchedCommandSilentSuccess
	if ctx.Scenario != nil && ctx.Scenario.UnmatchedCommand != "" {
		policy = ctx.Scenario.UnmatchedCommand
	}
	switch policy {
	case UnmatchedCommandFail:
		return CommandResponse{
			Stderr:   fmt.Sprintf("unmatched simulator command: %s\n", ctx.Event.Command),
			ExitCode: 127,
		}
	case UnmatchedCommandWarn:
		return CommandResponse{
			Stderr: fmt.Sprintf("warning: unmatched simulator command: %s\n", ctx.Event.Command),
		}
	default:
		return CommandResponse{}
	}
}
