// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The NICo classification wrapper: maps a claimed instance's status onto the
// engine's launchability vocabulary. Classification reads the status only,
// never labels or free text
package touchless

import (
	"fmt"
	"maps"
	"slices"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// locationReader is the one screentest call the classifier makes. NICo
// carries no topology, so the domain and rack come from the deployment's
// topology provider by the node's registry hostname
type locationReader interface {
	// NodeLocations answers every hostname it can place in one read; a
	// hostname the provider cannot place is absent from the answer
	NodeLocations(ctx workflow.Context, hostnames []string) (map[string]topology.NodeLocation, error)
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
	locations  locationReader
	// located holds the answer for the whole population, nil where the
	// provider could not place a node. The engine classifies per phase and a
	// node's place cannot change within a tick, so one read serves them all;
	// nil until the first classification
	located map[string]*topology.NodeLocation
}

var _ NodeClassifierCapability = (*nicoClassifier)(nil)

func newNicoClassifier(population *nicoPopulation, locations locationReader) *nicoClassifier {
	return &nicoClassifier{population: population, locations: locations}
}

// ClassifyNodes classifies from the tick's population read, so no status is
// read twice within a tick. A hostname the read no longer holds left the hall
// since discovery; its state is unknown, so it comes back non-launchable with
// a blank Group. A node the provider cannot place is unclassifiable the same way,
// so one missing record cannot stop the tick for every other node
func (c *nicoClassifier) ClassifyNodes(ctx workflow.Context, hostnames []string, unit groupingUnit) ([]NodeClassification, error) {
	if !slices.Contains(unitsFineToCoarse, unit) {
		return nil, fmt.Errorf("grouping unit %q has no label source in this wrapper", unit)
	}
	if err := c.population.load(ctx); err != nil {
		return nil, err
	}
	if c.located == nil {
		// Whole population in one read: a tick costs one lookup however many
		// phases classify or which hostnames each asks about
		population := slices.Sorted(maps.Keys(c.population.byHost))
		locations, err := c.locations.NodeLocations(ctx, population)
		if err != nil {
			return nil, fmt.Errorf("locate %d nodes: %w", len(population), err)
		}
		located := make(map[string]*topology.NodeLocation, len(population))
		// walks the asked hostnames so a miss is remembered as well as a hit
		for _, hostname := range population {
			if location, placed := locations[hostname]; placed {
				located[hostname] = &location
			} else {
				located[hostname] = nil
			}
		}
		c.located = located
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
		location := c.located[hostname]
		if location == nil {
			out = append(out, NodeClassification{
				NodeRef:       NodeRef{Hostname: hostname},
				Launchability: NonLaunchable,
				Reason:        "no inventory location",
			})
			continue
		}
		ref := NodeRef{Hostname: hostname, Domain: location.DomainName, Rack: location.RackName}
		group := groupOf(ref, unit)
		if group == "" {
			out = append(out, NodeClassification{
				NodeRef:       ref,
				Launchability: NonLaunchable,
				Reason:        fmt.Sprintf("inventory places the node in no %s", unit),
			})
			continue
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
// their runs. NICo is keyed by claim, so a node that left the hall has no
// place to read; its labels stay blank, which the row accepts
func (c *nicoClassifier) locate(hostname string) (NodeRef, error) {
	return NodeRef{Hostname: hostname}, nil
}
