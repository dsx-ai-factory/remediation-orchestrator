// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cspdiscovereddomainsstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var ErrCSPDiscoveredDomainNotFound = errors.New("not found")

// CSPDiscoveredDomainsStore is the storage interface for CSP discovered domain operations.
type CSPDiscoveredDomainsStore interface {
	InsertCSPDiscoveredDomainSnapshot(ctx context.Context, snapshot *CSPDiscoveredDomainSnapshot) error
	UpsertCSPDiscoveredDomains(ctx context.Context, provider Provider, domains []*CSPDiscoveredDomain) error
	GetActiveCSPDiscoveredDomains(ctx context.Context, provider Provider, filter ActiveDomainFilter) ([]*CSPDiscoveredDomain, error)
	GetLatestCSPDiscoveredDomainSnapshot(ctx context.Context, provider Provider) (*CSPDiscoveredDomainSnapshot, error)
}

// ActiveDomainFilter controls optional filtering for GetActiveCSPDiscoveredDomains.
type ActiveDomainFilter struct {
	// AvailableOnly restricts results to domains with host_count > 0 AND in_use_count = 0.
	AvailableOnly bool
}

// Provider identifies the cloud provider for discovered domains.
type Provider string

const (
	ProviderGCP Provider = "gcp"
	ProviderOCI Provider = "oci"
	ProviderAWS Provider = "aws"
)

func (p Provider) isValidProvider() bool {
	switch p {
	case ProviderGCP, ProviderOCI, ProviderAWS:
		return true
	}
	return false
}

// DomainHealthStatus is the normalized health status for a discovered domain.
type DomainHealthStatus string

const (
	DomainHealthStatusHealthy   DomainHealthStatus = "HEALTHY"
	DomainHealthStatusUnhealthy DomainHealthStatus = "UNHEALTHY"
	DomainHealthStatusUnknown   DomainHealthStatus = "UNKNOWN"
)

func (s DomainHealthStatus) isValidDomainHealthStatus() bool {
	switch s {
	case DomainHealthStatusHealthy, DomainHealthStatusUnhealthy, DomainHealthStatusUnknown:
		return true
	}
	return false
}

// CSPDiscoveredDomainSnapshot is a point-in-time summary written once per discovery run.
type CSPDiscoveredDomainSnapshot struct {
	ID               int64     `db:"id"`
	TenantUUID       uuid.UUID `db:"tenant_uuid"`
	Provider         Provider  `db:"provider"`
	AccountID        string    `db:"account_id"`
	SnapshotTime     time.Time `db:"snapshot_time"`
	TotalDomains     int       `db:"total_domains"`
	AvailableDomains int       `db:"available_domains"`
	InUseDomains     int       `db:"in_use_domains"`
}

// CSPDiscoveredDomain represents one domain observed during a discovery run.
type CSPDiscoveredDomain struct {
	ID            int64              `db:"id"`
	TenantUUID    uuid.UUID          `db:"tenant_uuid"`
	Provider      Provider           `db:"provider"`
	ResourceID    string             `db:"resource_id"`
	HostCount     int                `db:"host_count"`
	InUseCount    int                `db:"in_use_count"`
	HealthStatus  DomainHealthStatus `db:"health_status"`
	Metadata      map[string]any     `db:"metadata"`
	FirstSeenAt   time.Time          `db:"first_seen_at"`
	LastSeenAt    time.Time          `db:"last_seen_at"`
	DisappearedAt *time.Time         `db:"disappeared_at"`
}

// ValidateCSPDiscoveredDomainSnapshot checks that a snapshot has valid fields.
func validateCSPDiscoveredDomainSnapshot(snapshot *CSPDiscoveredDomainSnapshot) error {
	if !snapshot.Provider.isValidProvider() {
		return fmt.Errorf("invalid provider %q", snapshot.Provider)
	}
	if snapshot.AccountID == "" {
		return fmt.Errorf("account_id must not be empty")
	}
	if snapshot.TotalDomains < 0 {
		return fmt.Errorf("total_domains must be >= 0")
	}
	if snapshot.AvailableDomains < 0 {
		return fmt.Errorf("available_domains must be >= 0")
	}
	if snapshot.InUseDomains < 0 {
		return fmt.Errorf("in_use_domains must be >= 0")
	}
	if snapshot.AvailableDomains+snapshot.InUseDomains > snapshot.TotalDomains {
		return fmt.Errorf("available_domains (%d) + in_use_domains (%d) exceeds total_domains (%d)",
			snapshot.AvailableDomains, snapshot.InUseDomains, snapshot.TotalDomains)
	}
	return nil
}

// ValidateCSPDiscoveredDomains checks that all domains share the given provider and have valid fields.
func validateCSPDiscoveredDomains(provider Provider, domains []*CSPDiscoveredDomain) error {
	seen := make(map[string]struct{}, len(domains))
	for _, d := range domains {
		if d.ResourceID == "" {
			return fmt.Errorf("resource_id must not be empty")
		}
		if d.Provider != provider {
			return fmt.Errorf("all domains must have the same provider: got %q and %q", provider, d.Provider)
		}
		if !d.HealthStatus.isValidDomainHealthStatus() {
			return fmt.Errorf("invalid health status %q for resource %s", d.HealthStatus, d.ResourceID)
		}
		if d.HostCount < 0 {
			return fmt.Errorf("host_count must be >= 0 for resource %s", d.ResourceID)
		}
		if d.InUseCount < 0 {
			return fmt.Errorf("in_use_count must be >= 0 for resource %s", d.ResourceID)
		}
		if _, dup := seen[d.ResourceID]; dup {
			return fmt.Errorf("duplicate resource_id %q in batch", d.ResourceID)
		}
		seen[d.ResourceID] = struct{}{}
	}
	return nil
}
