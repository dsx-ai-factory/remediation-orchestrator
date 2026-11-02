// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The NICo classification wrapper: maps a claimed instance's status onto the
// engine's launchability vocabulary. Classification reads the status only,
// never labels or free text
package touchless

import (
	"errors"
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// inventoryLocation is where the site inventory places a node
type inventoryLocation struct {
	Domain string
	Rack   string
}

// inventoryGrouping answers which domain and rack a node sits in, keyed by
// hardware serial. NICo carries no topology, so the answer comes from the
// site's inventory source; a serial the source cannot place is absent from
// the answer
type inventoryGrouping interface {
	Locations(ctx workflow.Context, serials []string) (map[string]inventoryLocation, error)
}

// unwiredInventoryGrouping refuses every lookup until the inventory source is wired
type unwiredInventoryGrouping struct{}

func (unwiredInventoryGrouping) Locations(workflow.Context, []string) (map[string]inventoryLocation, error) {
	return nil, errors.New("inventory grouping source not wired yet")
}

// nicoStatusLaunchability is the complete status vocabulary the wrapper
// judges. Ready is launchable; the converging statuses resolve on their own,
// so they hold the group; Error and Terminating are not coming back for the
// pipeline to wait on. A status outside this table is a NICo change nobody
// has ruled on, and the classifier refuses it instead of guessing
var nicoStatusLaunchability = map[string]Launchability{
	nico.InstanceStatusReady:        Launchable,
	nico.InstanceStatusPending:      Resolving,
	nico.InstanceStatusProvisioning: Resolving,
	nico.InstanceStatusConfiguring:  Resolving,
	nico.InstanceStatusUpdating:     Resolving,
	nico.InstanceStatusRebooting:    Resolving,
	nico.InstanceStatusRepairing:    Resolving,
	nico.InstanceStatusError:        NonLaunchable,
	nico.InstanceStatusTerminating:  NonLaunchable,
}

// nicoClassifier implements NodeClassifierCapability over the tick's read
type nicoClassifier struct {
	population *nicoPopulation
	grouping   inventoryGrouping
	// located holds every serial the source was asked this tick, placed or
	// not, since the engine classifies per phase and a node's place cannot
	// change within a tick
	located map[string]inventoryLocation
}

var _ NodeClassifierCapability = (*nicoClassifier)(nil)

func newNicoClassifier(population *nicoPopulation, grouping inventoryGrouping) *nicoClassifier {
	return &nicoClassifier{population: population, grouping: grouping, located: map[string]inventoryLocation{}}
}

// ClassifyNodes classifies from the tick's population read, so no status is
// read twice within a tick. A hostname the read no longer holds left the hall
// since discovery; its state is unknown, so it comes back non-launchable with
// a blank Group
func (c *nicoClassifier) ClassifyNodes(ctx workflow.Context, hostnames []string, unit groupingUnit) ([]NodeClassification, error) {
	if !slices.Contains(unitsFineToCoarse, unit) {
		return nil, fmt.Errorf("grouping unit %q has no label source in this wrapper", unit)
	}
	if err := c.population.load(ctx); err != nil {
		return nil, err
	}
	var unasked []string
	for _, hostname := range hostnames {
		member, found := c.population.byHost[hostname]
		if _, asked := c.located[member.Serial]; found && !asked {
			unasked = append(unasked, member.Serial)
		}
	}
	if len(unasked) > 0 {
		locations, err := c.grouping.Locations(ctx, unasked)
		if err != nil {
			return nil, fmt.Errorf("locate %d nodes: %w", len(unasked), err)
		}
		for _, serial := range unasked {
			c.located[serial] = locations[serial]
		}
	}
	out := make([]NodeClassification, 0, len(hostnames))
	for _, hostname := range hostnames {
		member, found := c.population.byHost[hostname]
		if !found {
			out = append(out, NodeClassification{
				NodeRef:       NodeRef{Hostname: hostname},
				Launchability: NonLaunchable,
				Reason:        "no claimed instance",
			})
			continue
		}
		class, known := nicoStatusLaunchability[member.Status]
		if !known {
			return nil, fmt.Errorf("claimed instance %s (hostname %s, serial %s) reports status %q, which the nico wrapper has no ruling for",
				member.InstanceID, hostname, member.Serial, member.Status)
		}
		location := c.located[member.Serial]
		ref := NodeRef{Hostname: hostname, Domain: location.Domain, Rack: location.Rack}
		group := groupOf(ref, unit)
		if group == "" {
			return nil, fmt.Errorf("node %s (serial %s) has no %s label; the grouping source gave the unit nothing to group it by", hostname, member.Serial, unit)
		}
		classification := NodeClassification{NodeRef: ref, Group: group, Launchability: class, PlatformState: member.Status}
		if class == NonLaunchable {
			classification.Reason = "instance status " + member.Status
			classification.ReasonCode = pipeline.ReasonCodeNodeNotEligible
		}
		out = append(out, classification)
	}
	return out, nil
}

// locate names a node from its hostname alone, for members known only from
// their runs. NICo and the grouping source are both keyed by claim, so a
// node that left the hall has no place to read; its labels stay blank, which
// the row accepts
func (c *nicoClassifier) locate(hostname string) (NodeRef, error) {
	return NodeRef{Hostname: hostname}, nil
}
