// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcpsim

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/protobuf/proto"
)

// Seed is the versioned fixture configuration. Protobuf fields use Compute
// JSON in both seeds and provider responses. Operation failures are injected
// through fixture controls so reset always restores the declared resource seed.
type Seed struct {
	Version      int               `json:"version"`
	Instances    []InstanceSeed    `json:"instances"`
	Reservations []ReservationSeed `json:"reservations"`
	Blocks       []BlockSeed       `json:"blocks"`
	SubBlocks    []SubBlockSeed    `json:"subblocks"`
}

// InstanceTransition advances only when the affected instance is described.
// A nil maintenance entry explicitly clears maintenance.
type InstanceTransition struct {
	Statuses    []string                         `json:"statuses,omitempty"`
	Maintenance []*computepb.UpcomingMaintenance `json:"maintenance,omitempty"`
}

type InstanceSeed struct {
	Project  string                        `json:"project"`
	Zone     string                        `json:"zone"`
	Resource *computepb.Instance           `json:"resource"`
	Initial  InstanceTransition            `json:"initial,omitempty"`
	Actions  map[string]InstanceTransition `json:"actions,omitempty"`
}

type ReservationSeed struct {
	Project  string                 `json:"project"`
	Zone     string                 `json:"zone"`
	Resource *computepb.Reservation `json:"resource"`
}

type BlockSeed struct {
	Project     string                      `json:"project"`
	Zone        string                      `json:"zone"`
	Reservation string                      `json:"reservation"`
	Resource    *computepb.ReservationBlock `json:"resource"`
}

// SubBlockState changes maintenance and health together, keeping resource
// identity and capacity fixed throughout a simulated maintenance operation.
type SubBlockState struct {
	Health      *computepb.ReservationSubBlockHealthInfo `json:"health,omitempty"`
	Maintenance *computepb.GroupMaintenanceInfo          `json:"maintenance,omitempty"`
}

type SubBlockSeed struct {
	Project     string                         `json:"project"`
	Zone        string                         `json:"zone"`
	Reservation string                         `json:"reservation"`
	Block       string                         `json:"block"`
	Resource    *computepb.ReservationSubBlock `json:"resource"`
	Actions     map[string][]SubBlockState     `json:"actions,omitempty"`
}

func cloneSeed(seed Seed) Seed {
	seed.Instances = slices.Clone(seed.Instances)
	for i := range seed.Instances {
		entry := &seed.Instances[i]
		entry.Resource = proto.CloneOf(entry.Resource)
		entry.Initial = cloneTransition(entry.Initial)
		entry.Actions = maps.Clone(entry.Actions)
		for action, transition := range entry.Actions {
			entry.Actions[action] = cloneTransition(transition)
		}
	}
	seed.Reservations = slices.Clone(seed.Reservations)
	for i := range seed.Reservations {
		seed.Reservations[i].Resource = proto.CloneOf(seed.Reservations[i].Resource)
	}
	seed.Blocks = slices.Clone(seed.Blocks)
	for i := range seed.Blocks {
		seed.Blocks[i].Resource = proto.CloneOf(seed.Blocks[i].Resource)
	}
	seed.SubBlocks = slices.Clone(seed.SubBlocks)
	for i := range seed.SubBlocks {
		entry := &seed.SubBlocks[i]
		entry.Resource = proto.CloneOf(entry.Resource)
		entry.Actions = maps.Clone(entry.Actions)
		for action, states := range entry.Actions {
			states = slices.Clone(states)
			for j := range states {
				states[j].Health = proto.CloneOf(states[j].Health)
				states[j].Maintenance = proto.CloneOf(states[j].Maintenance)
			}
			entry.Actions[action] = states
		}
	}
	return seed
}

func cloneTransition(transition InstanceTransition) InstanceTransition {
	transition.Statuses = slices.Clone(transition.Statuses)
	transition.Maintenance = slices.Clone(transition.Maintenance)
	for i := range transition.Maintenance {
		transition.Maintenance[i] = proto.CloneOf(transition.Maintenance[i])
	}
	return transition
}

func resourceKey(parts ...string) (string, error) {
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "/\\ \t\r\n") {
			return "", fmt.Errorf("invalid resource identity %q", part)
		}
	}
	return strings.Join(parts, "/"), nil
}

func validateTransition(transition InstanceTransition) error {
	for _, status := range transition.Statuses {
		value, ok := computepb.Instance_Status_value[status]
		if !ok || value == int32(computepb.Instance_UNDEFINED_STATUS) {
			return fmt.Errorf("invalid instance status %q", status)
		}
	}
	return nil
}

// Reset validates and clones the entire seed before replacing live state.
// Requests finish before reset takes effect; callers must drain workflows
// before reset because their later requests cannot be tied to a generation.
func (s *GCPSimulator) Reset(seed Seed) error {
	seed = cloneSeed(seed)
	if seed.Version != 1 {
		return fmt.Errorf("unsupported seed version %d", seed.Version)
	}
	instances := make(map[string]*GCPSimulatorInstance)
	reservations := make(map[string]*computepb.Reservation)
	blocks := make(map[string]*computepb.ReservationBlock)
	subblocks := make(map[string]*computepb.ReservationSubBlock)
	for _, entry := range seed.Instances {
		key, err := resourceKey(entry.Project, entry.Zone, entry.Resource.GetName())
		if err != nil {
			return err
		}
		if instances[key] != nil {
			return fmt.Errorf("duplicate instance %s", key)
		}
		if err := validateTransition(InstanceTransition{Statuses: []string{entry.Resource.GetStatus()}}); err != nil {
			return err
		}
		if err := validateTransition(entry.Initial); err != nil {
			return err
		}
		for action, transition := range entry.Actions {
			if !slices.Contains([]string{"start", "reset", "reportHostAsFaulty", "performMaintenance"}, action) {
				return fmt.Errorf("unsupported instance action %q", action)
			}
			if len(transition.Statuses)+len(transition.Maintenance) == 0 {
				return fmt.Errorf("empty transition for %s", action)
			}
			if err := validateTransition(transition); err != nil {
				return err
			}
		}
		base := proto.Clone(entry.Resource).(*computepb.Instance)
		base.Zone = proto.String("https://www.googleapis.com/compute/v1/projects/" + entry.Project + "/zones/" + entry.Zone)
		base.SelfLink = proto.String(base.GetZone() + "/instances/" + base.GetName())
		if base.GetMachineType() != "" && !strings.Contains(base.GetMachineType(), "/") {
			base.MachineType = proto.String(base.GetZone() + "/machineTypes/" + base.GetMachineType())
		}
		inst := &GCPSimulatorInstance{base: base, id: base.GetId(), name: base.GetName(), statusHistory: []computepb.Instance_Status{computepb.Instance_Status(computepb.Instance_Status_value[base.GetStatus()])}}
		inst.arm(entry.Initial)
		instances[key] = inst
	}
	for _, entry := range seed.Reservations {
		key, err := resourceKey(entry.Project, entry.Zone, entry.Resource.GetName())
		if err != nil {
			return err
		}
		if reservations[key] != nil {
			return fmt.Errorf("duplicate reservation %s", key)
		}
		reservations[key] = entry.Resource
	}
	for _, entry := range seed.Blocks {
		key, err := resourceKey(entry.Project, entry.Zone, entry.Reservation, entry.Resource.GetName())
		if err != nil {
			return err
		}
		if blocks[key] != nil {
			return fmt.Errorf("duplicate block %s", key)
		}
		if reservations[reservationKey(entry.Project, entry.Zone, entry.Reservation)] == nil {
			return fmt.Errorf("missing reservation for %s", key)
		}
		blocks[key] = entry.Resource
	}
	for _, entry := range seed.SubBlocks {
		key, err := resourceKey(entry.Project, entry.Zone, entry.Reservation, entry.Block, entry.Resource.GetName())
		if err != nil {
			return err
		}
		if subblocks[key] != nil {
			return fmt.Errorf("duplicate subblock %s", key)
		}
		if blocks[blockKey(entry.Project, entry.Zone, entry.Reservation, entry.Block)] == nil {
			return fmt.Errorf("missing block for %s", key)
		}
		for action, states := range entry.Actions {
			if !slices.Contains([]string{"performMaintenance", "reportFaulty"}, action) || len(states) == 0 {
				return fmt.Errorf("invalid subblock action %q", action)
			}
		}
		subblocks[key] = entry.Resource
	}
	s.requestMu.Lock()
	defer s.requestMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seed = seed
	s.seeded = true
	s.instances = instances
	s.reservations = reservations
	s.blocks = blocks
	s.subBlocks = subblocks
	s.subBlockTransitions = make(map[string][]SubBlockState)
	s.operations = make(map[string]*computepb.Operation)
	s.deduplicated = make(map[string]deduplicatedOperation)
	s.appliedActions = make(map[string]uint64)
	s.generation++
	s.operationCount = 0
	s.lastReportHostAsFaultyRequest = nil
	s.lastReportHostAsFaultyRequestID = ""
	return nil
}

func (i *GCPSimulatorInstance) arm(transition InstanceTransition) {
	if len(transition.Statuses) > 0 {
		i.statusHistory = make([]computepb.Instance_Status, len(transition.Statuses))
		for n, status := range transition.Statuses {
			i.statusHistory[n] = computepb.Instance_Status(computepb.Instance_Status_value[status])
		}
		i.currentStatusIndex = 0
	}
	if len(transition.Maintenance) > 0 {
		i.maintenanceHistory = make([]*computepb.UpcomingMaintenance, len(transition.Maintenance))
		for n, m := range transition.Maintenance {
			if m != nil {
				i.maintenanceHistory[n] = proto.Clone(m).(*computepb.UpcomingMaintenance)
			}
		}
		i.currentMaintenanceIndex = 0
	}
}

// Snapshot is an isolated, deterministically ordered view; observing it never
// consumes scripted provider transitions.
func (s *GCPSimulator) Snapshot() Seed {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

func (s *GCPSimulator) snapshotLocked() Seed {
	seed := Seed{Version: 1}
	for _, key := range sortedKeys(s.instances) {
		p := strings.Split(key, "/")
		seed.Instances = append(seed.Instances, InstanceSeed{Project: p[0], Zone: p[1], Resource: s.instances[key].GetInstance()})
	}
	for _, key := range sortedKeys(s.reservations) {
		p := strings.Split(key, "/")
		seed.Reservations = append(seed.Reservations, ReservationSeed{Project: p[0], Zone: p[1], Resource: proto.Clone(s.reservations[key]).(*computepb.Reservation)})
	}
	for _, key := range sortedKeys(s.blocks) {
		p := strings.Split(key, "/")
		seed.Blocks = append(seed.Blocks, BlockSeed{Project: p[0], Zone: p[1], Reservation: p[2], Resource: proto.Clone(s.blocks[key]).(*computepb.ReservationBlock)})
	}
	for _, key := range sortedKeys(s.subBlocks) {
		p := strings.Split(key, "/")
		seed.SubBlocks = append(seed.SubBlocks, SubBlockSeed{Project: p[0], Zone: p[1], Reservation: p[2], Block: p[3], Resource: proto.Clone(s.subBlocks[key]).(*computepb.ReservationSubBlock)})
	}
	return seed
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
