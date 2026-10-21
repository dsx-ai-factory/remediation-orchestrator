// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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

func (c RenderContext) NodesPage(afterNodeID string, limit int) ([]NodeState, int) {
	if c.nodesPage == nil {
		return nil, 0
	}
	return c.nodesPage(afterNodeID, limit)
}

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
	if event.NodeID == "" {
		return CommandResponse{}, fmt.Errorf("event node id is required")
	}

	result, ctx, registry, err := c.resolveEventContext(event)
	if err != nil {
		return CommandResponse{}, err
	}

	response, outcome, err := renderCommand(registry, ctx)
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

func (c *ClusterState) resolveEventContext(event Event) (ActionResult, RenderContext, *RendererRegistry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.clockNow()
	result, err := c.applyEventLocked(event, now)
	if err != nil {
		return ActionResult{}, RenderContext{}, nil, err
	}
	ctx, registry, err := c.renderContextLocked(event, result, now)
	if err != nil {
		return ActionResult{}, RenderContext{}, nil, err
	}
	return result, ctx, registry, nil
}

func (c *ClusterState) renderContextLocked(event Event, result ActionResult, now time.Time) (RenderContext, *RendererRegistry, error) {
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
	return RenderContext{
		Node:                 node.Clone(),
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
	}, c.renderers, nil
}

func (c *ClusterState) nodesSnapshotLocked() []NodeState {
	nodes := make([]NodeState, 0, len(c.nodes))
	for _, node := range c.nodes {
		cloned := node.Clone()
		cloned.Domain = c.nodeDomains[node.ID]
		nodes = append(nodes, cloned)
	}
	return nodes
}

func (c *ClusterState) reservationsSnapshotLocked() []Reservation {
	reservations := make([]Reservation, 0, len(c.reservations))
	for _, reservation := range c.reservations {
		reservations = append(reservations, reservation.Clone())
	}
	return reservations
}

func (c *ClusterState) reservationsSnapshot() []Reservation {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.reservationsSnapshotLocked()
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
