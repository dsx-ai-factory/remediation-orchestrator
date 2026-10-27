// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
)

const (
	// domainInfrastructureSummaryFeatureFlag gates the capacity and node inventory
	// strip on the domain detail page. Off by default: the strip is only meaningful
	// once topology facts or cloud inventory exist for the tenant.
	domainInfrastructureSummaryFeatureFlag = "screentest_domain_infrastructure_summary"
	domainInfrastructureSlurmSystem        = "slurm"
	topologyCSPProperty                    = "csp"
	topologyFabricIDProperty               = "fabric_id"
	topologyCapacityBlockProperty          = "capacity_block_id"
	topologyReservationProperty            = "capacity_reservation_id"
	topologyCapacitySubblockProperty       = "capacity_subblock_id"
	topologyNScaleBlockProperty            = "block_id"
)

const nscaleTopologyProvider cspdiscovereddomainsstore.Provider = "nscale"

type domainInfrastructureStat struct {
	Key   string
	Label string
	Value int
}

type domainInfrastructureSummary struct {
	Stats         []domainInfrastructureStat
	ResourceID    string
	ResourceLabel string
	ObservedAt    time.Time
	ObservedLabel string
	Note          string
}

func (m *Module) domainInfrastructureView(ctx context.Context, domain string, hostnames []string) (*domainInfrastructureSummary, error) {
	show, err := m.mainStore.GetFeatureFlag(ctx, domainInfrastructureSummaryFeatureFlag)
	if err != nil {
		return nil, fmt.Errorf("get Domain infrastructure feature flag: %w", err)
	}
	if !show {
		return nil, nil
	}
	summary, err := m.getDomainInfrastructureSummary(ctx, hostnames)
	if err != nil {
		m.logger.Error("failed to get domain infrastructure summary", "error", err, "domain", domain)
		summary = domainInfrastructureSummary{Note: "Capacity and node inventory could not be loaded."}
	}
	return &summary, nil
}

type domainProviderResource struct {
	Provider   cspdiscovereddomainsstore.Provider
	ResourceID string
}

type domainInfrastructureLabels struct {
	CapacityStat  string
	MappedStat    string
	Resource      string
	Observed      string
	InventoryName string
}

func (m *Module) getDomainInfrastructureSummary(ctx context.Context, hostnames []string) (domainInfrastructureSummary, error) {
	var summary domainInfrastructureSummary
	if m.kg == nil {
		summary.Note = "Infrastructure inventory is unavailable."
		return summary, nil
	}

	topologyFacts, _, err := m.kg.Query(ctx, &knowledge.Query{
		System:     knowledge.TopologySystemName,
		SystemKeys: hostnames,
	})
	if err != nil {
		return summary, fmt.Errorf("querying domain topology facts: %w", err)
	}

	mappedDomainNodes := make(map[domainProviderResource]map[string]struct{})
	resources := make(map[domainProviderResource]struct{})
	for fact, factErr := range topologyFacts {
		if factErr != nil {
			return summary, fmt.Errorf("reading domain topology facts: %w", factErr)
		}
		for _, resource := range domainProviderResourcesFromFact(fact) {
			resources[resource] = struct{}{}
			if mappedDomainNodes[resource] == nil {
				mappedDomainNodes[resource] = make(map[string]struct{})
			}
			mappedDomainNodes[resource][fact.SystemKey] = struct{}{}
		}
	}

	schedulerNodes := make(map[string]struct{})
	if m.slurmProvider != nil {
		schedulerFacts, _, schedulerErr := m.kg.Query(ctx, &knowledge.Query{
			System:     domainInfrastructureSlurmSystem,
			SystemKeys: hostnames,
		})
		if schedulerErr != nil {
			return summary, fmt.Errorf("querying domain scheduler facts: %w", schedulerErr)
		}
		for fact, factErr := range schedulerFacts {
			if factErr != nil {
				return summary, fmt.Errorf("reading domain scheduler facts: %w", factErr)
			}
			schedulerNodes[fact.SystemKey] = struct{}{}
		}
	}

	appendSchedulerStat := func() {
		if m.slurmProvider != nil {
			summary.Stats = append(summary.Stats, domainInfrastructureStat{Key: "scheduler", Label: "Domain nodes present in Slurm", Value: len(schedulerNodes)})
		}
	}

	var resource domainProviderResource
	switch len(resources) {
	case 0:
		summary.Note = "No cloud resource mapping was found for this domain."
		appendSchedulerStat()
		return summary, nil
	case 1:
		for candidate := range resources {
			resource = candidate
		}
	default:
		ids := make([]string, 0, len(resources))
		for candidate := range resources {
			ids = append(ids, string(candidate.Provider)+" "+candidate.ResourceID)
		}
		slices.Sort(ids)
		summary.Note = "Multiple cloud resources are mapped to this domain: " + strings.Join(ids, ", ") + "."
		appendSchedulerStat()
		return summary, nil
	}
	labels, err := resource.infrastructureLabels()
	if err != nil {
		return summary, fmt.Errorf("selecting infrastructure labels: %w", err)
	}
	summary.ResourceID = resource.ResourceID
	summary.ResourceLabel = labels.Resource
	summary.ObservedLabel = labels.Observed

	if len(mappedDomainNodes[resource]) != len(hostnames) {
		summary.Note = fmt.Sprintf("Cloud mapping covers %d of %d domain nodes.", len(mappedDomainNodes[resource]), len(hostnames))
	}

	anchor, ok := resource.topologyAnchor()
	if !ok {
		summary.Note = appendDomainInfrastructureNote(summary.Note, "Mapped-node inventory is unavailable for this cloud resource.")
		appendSchedulerStat()
		return summary, nil
	}
	resourceFacts, _, err := m.kg.Query(ctx, &knowledge.Query{
		System:     knowledge.TopologySystemName,
		Properties: []knowledge.Property{anchor},
	})
	if err != nil {
		return summary, fmt.Errorf("querying nodes for provider resource: %w", err)
	}

	mappedNodes := make(map[string]struct{})
	for fact, factErr := range resourceFacts {
		if factErr != nil {
			return summary, fmt.Errorf("reading nodes for provider resource: %w", factErr)
		}
		if resource.matchesFact(fact) {
			mappedNodes[fact.SystemKey] = struct{}{}
		}
	}
	if resource.Provider == nscaleTopologyProvider {
		summary.Stats = append(summary.Stats, domainInfrastructureStat{Key: "mapped", Label: labels.MappedStat, Value: len(mappedNodes)})
		summary.Note = appendDomainInfrastructureNote(summary.Note, "Nscale block capacity is unavailable from topology data.")
		appendSchedulerStat()
		return summary, nil
	}

	var providerCapacity *int
	if m.pool == nil {
		summary.Note = appendDomainInfrastructureNote(summary.Note, labels.InventoryName+" is unavailable.")
	} else {
		domains, queryErr := cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(m.pool).GetActiveCSPDiscoveredDomains(
			ctx,
			resource.Provider,
			cspdiscovereddomainsstore.ActiveDomainFilter{},
		)
		if queryErr != nil {
			return summary, fmt.Errorf("querying cloud resource inventory: %w", queryErr)
		}
		for _, domain := range domains {
			if domain.ResourceID != resource.ResourceID {
				continue
			}
			providerCapacity = &domain.HostCount
			summary.ObservedAt = domain.LastSeenAt
			break
		}
		if providerCapacity == nil {
			summary.Note = appendDomainInfrastructureNote(summary.Note, "No current "+labels.InventoryName+" was found for the mapped resource.")
		}
	}

	if providerCapacity != nil {
		summary.Stats = append(summary.Stats, domainInfrastructureStat{Key: "cloud", Label: labels.CapacityStat, Value: *providerCapacity})
	}
	summary.Stats = append(summary.Stats, domainInfrastructureStat{Key: "mapped", Label: labels.MappedStat, Value: len(mappedNodes)})
	appendSchedulerStat()
	return summary, nil
}

func (r domainProviderResource) infrastructureLabels() (domainInfrastructureLabels, error) {
	switch r.Provider {
	case cspdiscovereddomainsstore.ProviderOCI:
		return domainInfrastructureLabels{
			CapacityStat:  "Compute hosts in OCI GPU Memory Fabric",
			MappedStat:    "BCM nodes linked to this fabric",
			Resource:      "OCI GPU Memory Fabric OCID",
			Observed:      "OCI inventory last checked",
			InventoryName: "OCI GPU Memory Fabric inventory",
		}, nil
	case cspdiscovereddomainsstore.ProviderAWS:
		return domainInfrastructureLabels{
			CapacityStat:  "Instance capacity in AWS Capacity Block",
			MappedStat:    "BCM nodes linked to this Capacity Block",
			Resource:      "AWS Capacity Block ID",
			Observed:      "AWS inventory last checked",
			InventoryName: "AWS Capacity Block inventory",
		}, nil
	case cspdiscovereddomainsstore.ProviderGCP:
		return domainInfrastructureLabels{
			CapacityStat:  "Hosts in GCP reservation sub-block",
			MappedStat:    "BCM nodes linked to this sub-block",
			Resource:      "GCP reservation sub-block",
			Observed:      "GCP inventory last checked",
			InventoryName: "GCP reservation sub-block inventory",
		}, nil
	case nscaleTopologyProvider:
		return domainInfrastructureLabels{
			MappedStat: "Tenant hosts observed in Nscale NVLink block",
			Resource:   "Nscale NVLink block ID",
		}, nil
	default:
		return domainInfrastructureLabels{}, fmt.Errorf("unsupported cloud provider %q", r.Provider)
	}
}

func domainProviderResourcesFromFact(fact *knowledge.Fact) []domainProviderResource {
	if fact == nil {
		return nil
	}
	propertyValues := make(map[string][]string)
	for _, property := range fact.Properties {
		if property.Value != "" {
			propertyValues[property.Type] = append(propertyValues[property.Type], property.Value)
		}
	}

	var resources []domainProviderResource
	for _, providerValue := range propertyValues[topologyCSPProperty] {
		provider := cspdiscovereddomainsstore.Provider(providerValue)
		switch provider {
		case cspdiscovereddomainsstore.ProviderOCI:
			for _, fabricID := range propertyValues[topologyFabricIDProperty] {
				resources = append(resources, domainProviderResource{Provider: provider, ResourceID: fabricID})
			}
		case cspdiscovereddomainsstore.ProviderAWS:
			for _, blockID := range propertyValues[topologyCapacityBlockProperty] {
				resources = append(resources, domainProviderResource{Provider: provider, ResourceID: blockID})
			}
		case nscaleTopologyProvider:
			for _, blockID := range propertyValues[topologyNScaleBlockProperty] {
				resources = append(resources, domainProviderResource{Provider: provider, ResourceID: blockID})
			}
		case cspdiscovereddomainsstore.ProviderGCP:
			reservations := propertyValues[topologyReservationProperty]
			blocks := propertyValues[topologyCapacityBlockProperty]
			subblocks := propertyValues[topologyCapacitySubblockProperty]
			if len(reservations) == 1 && len(blocks) == 1 && len(subblocks) == 1 {
				resources = append(resources, domainProviderResource{
					Provider:   provider,
					ResourceID: strings.Join([]string{reservations[0], blocks[0], subblocks[0]}, "/"),
				})
			}
		}
	}
	return resources
}

func (r domainProviderResource) topologyAnchor() (knowledge.Property, bool) {
	switch r.Provider {
	case cspdiscovereddomainsstore.ProviderOCI:
		return knowledge.Property{Type: topologyFabricIDProperty, Value: r.ResourceID}, true
	case cspdiscovereddomainsstore.ProviderAWS:
		return knowledge.Property{Type: topologyCapacityBlockProperty, Value: r.ResourceID}, true
	case nscaleTopologyProvider:
		return knowledge.Property{Type: topologyNScaleBlockProperty, Value: r.ResourceID}, true
	case cspdiscovereddomainsstore.ProviderGCP:
		parts := strings.Split(r.ResourceID, "/")
		if len(parts) == 3 {
			return knowledge.Property{Type: topologyCapacitySubblockProperty, Value: parts[2]}, true
		}
	}
	return knowledge.Property{}, false
}

func (r domainProviderResource) matchesFact(fact *knowledge.Fact) bool {
	if fact == nil || fact.System != knowledge.TopologySystemName || !factHasProperty(fact, topologyCSPProperty, string(r.Provider)) {
		return false
	}
	switch r.Provider {
	case cspdiscovereddomainsstore.ProviderOCI:
		return factHasProperty(fact, topologyFabricIDProperty, r.ResourceID)
	case cspdiscovereddomainsstore.ProviderAWS:
		return factHasProperty(fact, topologyCapacityBlockProperty, r.ResourceID)
	case nscaleTopologyProvider:
		return factHasProperty(fact, topologyNScaleBlockProperty, r.ResourceID)
	case cspdiscovereddomainsstore.ProviderGCP:
		parts := strings.Split(r.ResourceID, "/")
		return len(parts) == 3 &&
			factHasProperty(fact, topologyReservationProperty, parts[0]) &&
			factHasProperty(fact, topologyCapacityBlockProperty, parts[1]) &&
			factHasProperty(fact, topologyCapacitySubblockProperty, parts[2])
	}
	return false
}

func factHasProperty(fact *knowledge.Fact, propertyType, value string) bool {
	for _, property := range fact.Properties {
		if property.Type == propertyType && property.Value == value {
			return true
		}
	}
	return false
}

func appendDomainInfrastructureNote(current, note string) string {
	if current == "" {
		return note
	}
	return strings.TrimSpace(current) + " " + note
}
