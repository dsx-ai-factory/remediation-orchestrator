// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package knowledge

import (
	"context"
	"slices"
	"strings"
)

const (
	// TopologySystemName is intentionally shared by all CSP topology records.
	// The provider-specific identity stays in properties instead of separate systems.
	TopologySystemName = "topology"
)

// TopologyRecord is the hostname-keyed shape CSP modules emit before the data
// is written to KG. It keeps provider code focused on raw fields while this
// package owns the shared "topology" fact shape.
type TopologyRecord struct {
	// Hostname is the canonical key for topology facts.
	// TopologyFactsFromRecords writes this to Fact.SystemKey and to a hostname property.
	Hostname string `json:"hostname"`
	// Properties are raw provider fields already available to the caller.
	// They are dynamic by design so adding a CSP field does not require a schema list here.
	Properties []Property `json:"properties"`
}

// InsertTopologyRecords writes topology facts keyed by hostname. A full snapshot
func InsertTopologyRecords(ctx context.Context, kg Graph, records []*TopologyRecord) (*InsertStats, error) {
	// A nil graph lets modules keep topology optional in tests and deployments
	// where KG wiring is not loaded yet.
	if kg == nil {
		return &InsertStats{}, nil
	}

	facts := TopologyFactsFromRecords(records)
	return kg.Insert(ctx, facts, WithFullSnapshotSystem(TopologySystemName))
}

// TopologyFactsFromRecords converts provider records into one KG fact per
// hostname. Dynamic properties are preserved so new CSP fields can be captured
// without adding a central property registry.
func TopologyFactsFromRecords(records []*TopologyRecord) []*Fact {
	type propSet map[Property]struct{}

	propertiesByHostname := make(map[string]propSet)
	for _, record := range records {
		if record == nil {
			continue
		}

		// Empty hostname means the record cannot be keyed or joined in KG.
		hostname := strings.TrimSpace(record.Hostname)
		if hostname == "" {
			continue
		}

		// Multiple payloads may add properties for the same host. Merge them into
		// one fact so Graph.Insert receives one current record per topology key.
		props := propertiesByHostname[hostname]
		if props == nil {
			props = propSet{}
			propertiesByHostname[hostname] = props
		}
		props[Property{Type: "hostname", Value: hostname}] = struct{}{}

		for _, prop := range record.Properties {
			prop.Type = strings.TrimSpace(prop.Type)
			prop.Value = strings.TrimSpace(prop.Value)
			// Skip empty fields at the boundary so providers can pass raw optional
			// values without pre-filtering each one.
			if prop.Type != "" && prop.Value != "" {
				props[prop] = struct{}{}
			}
		}
	}

	hostnames := make([]string, 0, len(propertiesByHostname))
	for hostname := range propertiesByHostname {
		hostnames = append(hostnames, hostname)
	}
	slices.Sort(hostnames)

	facts := make([]*Fact, 0, len(hostnames))
	for _, hostname := range hostnames {
		facts = append(facts, &Fact{
			System:     TopologySystemName,
			SystemKey:  hostname,
			Properties: sortedTopologyProperties(propertiesByHostname[hostname]),
		})
	}
	return facts
}

// sortedTopologyProperties gives the graph a deterministic property order.
// Stable ordering prevents identical records from looking different only
// because providers iterated maps differently.
func sortedTopologyProperties(props map[Property]struct{}) []Property {
	out := make([]Property, 0, len(props))
	for prop := range props {
		out = append(out, prop)
	}
	slices.SortFunc(out, func(a, b Property) int {
		if a.Type != b.Type {
			return strings.Compare(a.Type, b.Type)
		}
		return strings.Compare(a.Value, b.Value)
	})
	return out
}
