// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"
)

type ClusterState struct {
	mu                  sync.RWMutex
	clusterID           string
	now                 func() time.Time
	nodes               map[string]*NodeState
	serialNodes         map[string]string
	reservations        map[string]*Reservation
	scenarios           map[string]*Scenario
	nodeDomains         map[string]string
	domainNodes         map[string]map[string]bool
	renderers           *RendererRegistry
	coverage            *commandCoverage
	queuedJobPressure   bool
	controllersDown     bool
	veracityUploads     map[string]VeracityUploadRecord
	objectStoreUploader ObjectStoreUploader
	resumeRefused       map[string]bool
}

// SetResumeRefused pins a node whose drain does not lift on resume: scontrol
// accepts the update but the readback shows the state unchanged, like a
// health daemon re-draining the node the moment slurmctld frees it
func (c *ClusterState) SetResumeRefused(nodeID string, refused bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.resumeRefused == nil {
		c.resumeRefused = map[string]bool{}
	}
	c.resumeRefused[nodeID] = refused
}

// ObjectStoreUploader writes an object directly to whatever object store MCS
// is configured to use. Defined here (not in cmd/mcs) since RenderContext,
// the point of use, lives in this package; the AWS-SDK-backed implementation
// lives in cmd/mcs so this package doesn't need that dependency for tests
// that never configure an uploader. Unlike the real objectstore module,
// which resolves the bucket per call from an s3://bucket/... path, the
// bucket here is fixed at construction — there's only ever one configured
// object store per MCS instance today.
type ObjectStoreUploader interface {
	Put(key string, data []byte) error
}

// ErrObjectStoreUploaderNotConfigured distinguishes "no uploader was set up"
// (a valid local-dev state — MCS simply can't write anywhere) from "the
// uploader was set up but the write failed" (a real error to surface).
var ErrObjectStoreUploaderNotConfigured = errors.New("object store uploader not configured")

// SetObjectStoreUploader wires a direct-write client into this cluster, for
// scenario configs (`ClusterStateConfigOptions.ObjectStoreUploader`) or
// tests that want to exercise the direct-upload path without constructing
// a ClusterConfig.
func (c *ClusterState) SetObjectStoreUploader(uploader ObjectStoreUploader) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.objectStoreUploader = uploader
}

// UploadToObjectStore releases the lock before calling Put so a slow or
// hung network write never blocks unrelated command handling on other
// goroutines.
func (c *ClusterState) UploadToObjectStore(key string, data []byte) error {
	c.mu.RLock()
	uploader := c.objectStoreUploader
	c.mu.RUnlock()
	if uploader == nil {
		return ErrObjectStoreUploaderNotConfigured
	}
	return uploader.Put(key, data)
}

// VeracityUploadRecord snapshots what a simulated veracity validate submit
// uploaded, so a later status poll for the same run_id can report it back
// without recomputing pass/fail from whatever fault state the node happens
// to have at poll time (which can differ from submit time — MCS allows
// toggling faults mid-scenario).
type VeracityUploadRecord struct {
	ObjectKey     string
	OverallStatus string
	ExitCode      int
	// Uploaded is true only when MCS actually wrote resultJSON to the
	// object store (the --upload-policy branch). The no-policy branch
	// records a deterministic ObjectKey for status polls to report but
	// never writes anything there, so a status poll must be able to tell
	// the two apart rather than always claiming the upload succeeded.
	Uploaded bool
}

// RecordVeracityUpload records a veracity validate submit's outcome,
// scoped to this cluster so independent ClusterState instances (e.g. in
// tests) never share state even if they reuse the same run_id.
func (c *ClusterState) RecordVeracityUpload(runID string, record VeracityUploadRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.veracityUploads == nil {
		c.veracityUploads = make(map[string]VeracityUploadRecord)
	}
	c.veracityUploads[runID] = record
}

// LookupVeracityUpload reads what RecordVeracityUpload stored for run_id.
// A status poll uses this rather than recomputing pass/fail from the node's
// current fault state, which can differ from what was true at submit time.
func (c *ClusterState) LookupVeracityUpload(runID string) (VeracityUploadRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	record, ok := c.veracityUploads[runID]
	return record, ok
}

// SetQueuedJobPressure simulates a deep job queue. While enabled, any node left
// without a reservation that is idle and not drained is allocated a job as soon
// as the next command is applied, and a reservation update that adds an
// allocated node fails like slurmctld's "Requested nodes are busy". This models
// the race a caller opens by moving nodes between reservations without draining
// them first.
func (c *ClusterState) SetQueuedJobPressure(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queuedJobPressure = enabled
}

// SetControllersDown simulates every Slurm controller being down: scontrol ping
// answers DOWN and exits non-zero
func (c *ClusterState) SetControllersDown(down bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.controllersDown = down
}

func NewClusterState(nodeIDs ...string) *ClusterState {
	c := &ClusterState{
		clusterID:    "simulated-cluster",
		now:          time.Now,
		nodes:        make(map[string]*NodeState, len(nodeIDs)),
		serialNodes:  make(map[string]string),
		reservations: make(map[string]*Reservation),
		scenarios:    make(map[string]*Scenario),
		nodeDomains:  make(map[string]string),
		domainNodes:  make(map[string]map[string]bool),
		renderers:    NewRendererRegistry(),
	}
	for _, nodeID := range nodeIDs {
		c.AddNode(nodeID)
	}
	return c
}

func (c *ClusterState) clockNow() time.Time {
	if c.now == nil {
		return time.Now()
	}
	return c.now()
}

func (c *ClusterState) SetClockForTest(now func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now == nil {
		c.now = time.Now
		return
	}
	c.now = now
}

func (c *ClusterState) SetClusterID(clusterID string) {
	if clusterID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clusterID = clusterID
}

func (c *ClusterState) ClusterID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.clusterID
}

// CloneSlurmState replaces the cluster's Slurm-facing state with a deep copy
// of the supplied snapshot.
func (c *ClusterState) CloneSlurmState(nodes []NodeState, reservations []Reservation) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.clockNow()
	c.nodes = make(map[string]*NodeState, len(nodes))
	c.serialNodes = make(map[string]string)
	c.reservations = make(map[string]*Reservation, len(reservations))
	c.scenarios = make(map[string]*Scenario)
	c.nodeDomains = make(map[string]string)
	c.domainNodes = make(map[string]map[string]bool)
	c.veracityUploads = make(map[string]VeracityUploadRecord)
	snapshotFlags := make(map[string]map[SlurmFlag]bool, len(nodes))

	for _, input := range nodes {
		if input.ID == "" {
			return fmt.Errorf("clone Slurm state: node id is required")
		}
		if _, ok := c.nodes[input.ID]; ok {
			return fmt.Errorf("clone Slurm state: duplicate node %q", input.ID)
		}
		node := cloneSlurmNodeState(input, now)
		c.nodes[node.ID] = node
		snapshotFlags[node.ID] = maps.Clone(node.SlurmFlags)
		if input.Domain != "" {
			c.nodeDomains[input.ID] = input.Domain
			if c.domainNodes[input.Domain] == nil {
				c.domainNodes[input.Domain] = map[string]bool{}
			}
			c.domainNodes[input.Domain][input.ID] = true
		}
	}

	for _, input := range reservations {
		if input.Name == "" {
			return fmt.Errorf("clone Slurm state: reservation name is required")
		}
		if _, ok := c.reservations[input.Name]; ok {
			return fmt.Errorf("clone Slurm state: duplicate reservation %q", input.Name)
		}
		reservation := input.Clone()
		reservation.Nodes = cloneEnabledMap(reservation.Nodes)
		reservation.Flags = cloneEnabledMap(reservation.Flags)
		if reservation.State == "" {
			reservation.State = reservation.EffectiveState(now)
		}
		c.reservations[reservation.Name] = &reservation
		for nodeID := range reservation.Nodes {
			node, ok := c.nodes[nodeID]
			if !ok {
				return fmt.Errorf("clone Slurm state: reservation %q references unknown node %q", reservation.Name, nodeID)
			}
			node.Reservations[reservation.Name] = true
		}
	}

	c.reconcileReservationsLocked()
	for nodeID, flags := range snapshotFlags {
		node := c.nodes[nodeID]
		for flag := range flags {
			setSlurmFlag(node, flag)
		}
	}
	return nil
}

func (c *ClusterState) RegisterRenderer(kind ActionKind, renderer RendererFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.renderers == nil {
		c.renderers = NewRendererRegistry()
	}
	c.renderers.Register(kind, renderer)
}

func (c *ClusterState) RegisterFallbackRenderer(renderer RendererFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.renderers == nil {
		c.renderers = NewRendererRegistry()
	}
	c.renderers.RegisterFallback(renderer)
}

func (c *ClusterState) AddNode(nodeID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearNodeDomainLocked(nodeID)
	if node, ok := c.nodes[nodeID]; ok {
		delete(c.serialNodes, node.Serial)
	}
	c.nodes[nodeID] = newNodeState(nodeID, c.clockNow())
}

func (c *ClusterState) SetNodeHardware(nodeID string, gpuCount int, gpuModel string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %q not found", nodeID)
	}
	node.GPUCount = gpuCount
	node.GPUModel = gpuModel
	node.UpdatedAt = c.clockNow()
	return nil
}

// SetNodeSerial sets the datacenter node ID a node answers to besides its ID.
func (c *ClusterState) SetNodeSerial(nodeID, serial string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %q not found", nodeID)
	}
	other, ok := c.serialNodes[serial]
	if _, isID := c.nodes[serial]; isID {
		other, ok = serial, true
	}
	if ok && other != nodeID {
		return fmt.Errorf("serial %q of node %q is already used by node %q", serial, nodeID, other)
	}
	delete(c.serialNodes, node.Serial)
	node.Serial = serial
	c.serialNodes[serial] = nodeID
	return nil
}

// ResolveNodeID returns the ID of the node whose ID or serial is target.
func (c *ClusterState) ResolveNodeID(target string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, ok := c.nodes[target]; ok {
		return target, true
	}
	nodeID, ok := c.serialNodes[target]
	return nodeID, ok
}

func (c *ClusterState) SetNodePartitions(nodeID string, partitions []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %q not found", nodeID)
	}
	node.Partitions = append([]string{}, partitions...)
	node.UpdatedAt = c.clockNow()
	return nil
}

// SetNodeSlurmState pins a node's Slurm base state and flags, for states no
// command in the simulator mints (DOWN, PLANNED, NOT_RESPONDING, an unknown
// token). Flags a reservation derives (RESERVED, MAINT) are re-derived from
// membership afterwards, as slurmctld reports them
func (c *ClusterState) SetNodeSlurmState(nodeID string, state SlurmState, flags []SlurmFlag) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %q not found", nodeID)
	}
	node.SlurmState = state
	node.SlurmFlags = make(map[SlurmFlag]bool, len(flags))
	for _, flag := range flags {
		node.SlurmFlags[flag] = true
	}
	node.UpdatedAt = c.clockNow()
	c.reconcileReservationsLocked()
	return nil
}

func (c *ClusterState) GetNode(nodeID string) (NodeState, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	node, ok := c.nodes[nodeID]
	if !ok {
		return NodeState{}, false
	}
	cloned := node.Clone()
	cloned.Domain = c.nodeDomains[nodeID]
	return cloned, true
}

func (c *ClusterState) ListNodes() []NodeState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.nodesSnapshotLocked()
}

func (c *ClusterState) ListNodesPage(afterNodeID string, limit int) ([]NodeState, int) {
	// Registry entries list a node by its serial, which callers page after.
	if nodeID, ok := c.ResolveNodeID(afterNodeID); ok {
		afterNodeID = nodeID
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	nodeIDs := make([]string, 0, len(c.nodes))
	for nodeID := range c.nodes {
		nodeIDs = append(nodeIDs, nodeID)
	}
	slices.Sort(nodeIDs)

	start := 0
	if afterNodeID != "" {
		start = sort.Search(len(nodeIDs), func(i int) bool {
			return nodeIDs[i] > afterNodeID
		})
	}
	end := len(nodeIDs)
	if limit > 0 && start+limit < end {
		end = start + limit
	}

	nodes := make([]NodeState, 0, end-start)
	for _, nodeID := range nodeIDs[start:end] {
		node := c.nodes[nodeID].Clone()
		node.Domain = c.nodeDomains[nodeID]
		nodes = append(nodes, node)
	}
	return nodes, start
}

func (c *ClusterState) FirstNodeID() (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	var first string
	found := false
	for nodeID := range c.nodes {
		if !found || nodeID < first {
			first = nodeID
			found = true
		}
	}
	return first, found
}

func (c *ClusterState) GetReservation(name string) (Reservation, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	reservation, ok := c.reservations[name]
	if !ok {
		return Reservation{}, false
	}
	return reservation.Clone(), true
}

func (c *ClusterState) InjectScenario(nodeID string, scenario *Scenario) error {
	if err := scenario.Validate(); err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	node, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %q not found", nodeID)
	}
	if node.ScenarioID != "" {
		return fmt.Errorf("node %q already has active scenario %q", nodeID, node.ScenarioID)
	}

	node.ScenarioID = scenario.ID
	node.State = scenario.InitialState
	if scenario.NodeState.SlurmState != "" {
		node.SlurmState = scenario.NodeState.SlurmState
	}
	node.SlurmFlags = make(map[SlurmFlag]bool, len(scenario.NodeState.SlurmFlags))
	if node.SlurmState == SlurmDrained {
		node.SlurmFlags[SlurmFlagDrain] = true
	}
	for _, flag := range scenario.NodeState.SlurmFlags {
		node.SlurmFlags[flag] = true
	}
	node.DrainReason = scenario.NodeState.DrainReason
	if len(scenario.NodeState.Partitions) > 0 {
		node.Partitions = append([]string{}, scenario.NodeState.Partitions...)
	}
	node.GPUCount = scenario.NodeState.GPUCount
	node.GPUModel = scenario.NodeState.GPUModel
	node.FaultedGPUs = make(map[int]bool, len(scenario.NodeState.FaultedGPUs))
	for _, gpu := range scenario.NodeState.FaultedGPUs {
		node.FaultedGPUs[gpu] = true
	}
	node.Faults = make(map[string]Fault, len(scenario.NodeState.Faults))
	for _, fault := range scenario.NodeState.Faults {
		node.Faults[fault.ID] = fault
	}
	node.FailingChecks = make(map[string]bool, len(scenario.NodeState.FailingChecks))
	for _, check := range scenario.NodeState.FailingChecks {
		node.FailingChecks[check] = true
	}
	node.FailedDetails = make(map[string]HealthcheckFailure, len(scenario.NodeState.FailedDetail))
	for _, detail := range scenario.NodeState.FailedDetail {
		if detail.Name == "" {
			continue
		}
		node.FailingChecks[detail.Name] = true
		node.FailedDetails[detail.Name] = detail
	}
	node.Reservations = make(map[string]bool, len(scenario.NodeState.Reservations))
	for _, reservation := range scenario.NodeState.Reservations {
		node.Reservations[reservation] = true
	}
	node.Attempts = make(map[string]int)
	node.actionProgress = make(map[string]int)
	node.actionProgressGaps = make(map[string]int)
	node.UpdatedAt = c.clockNow()
	if node.DrainReason != "" {
		node.ReasonChangedAt = node.UpdatedAt
	}

	c.scenarios[nodeID] = scenario
	c.reconcileReservationsLocked()
	return nil
}

func newNodeState(nodeID string, now time.Time) *NodeState {
	return &NodeState{
		ID:                 nodeID,
		SlurmState:         SlurmIdle,
		Partitions:         []string{"batch"},
		UpdatedAt:          now,
		SlurmFlags:         make(map[SlurmFlag]bool),
		FaultedGPUs:        make(map[int]bool),
		Faults:             make(map[string]Fault),
		FailingChecks:      make(map[string]bool),
		FailedDetails:      make(map[string]HealthcheckFailure),
		Reservations:       make(map[string]bool),
		Attempts:           make(map[string]int),
		actionProgress:     make(map[string]int),
		actionProgressGaps: make(map[string]int),
	}
}

func cloneSlurmNodeState(input NodeState, now time.Time) *NodeState {
	node := newNodeState(input.ID, now)
	node.Rack = input.Rack
	if input.SlurmState != "" {
		node.SlurmState = input.SlurmState
	}
	node.SlurmFlags = cloneEnabledMap(input.SlurmFlags)
	node.DrainReason = input.DrainReason
	node.Partitions = slices.Clone(input.Partitions)
	if len(node.Partitions) == 0 {
		node.Partitions = []string{"batch"}
	}
	node.Stale = input.Stale
	node.UpdatedAt = input.UpdatedAt
	if node.UpdatedAt.IsZero() {
		node.UpdatedAt = now
	}
	node.LastBusyAt = input.LastBusyAt
	node.ReasonChangedAt = input.ReasonChangedAt
	if node.DrainReason != "" && node.ReasonChangedAt.IsZero() {
		node.ReasonChangedAt = node.UpdatedAt
	}
	node.Reservations = cloneEnabledMap(input.Reservations)
	return node
}

func cloneEnabledMap[K comparable](values map[K]bool) map[K]bool {
	if len(values) == 0 {
		return map[K]bool{}
	}
	out := maps.Clone(values)
	for key, enabled := range out {
		if !enabled {
			delete(out, key)
		}
	}
	return out
}
