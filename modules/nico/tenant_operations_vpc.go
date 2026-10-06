// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

const (
	tenantOperationsVPCIDNamespaceName = "maestro-tenant-operations-vpc"
	tenantOperationsVPCName            = "maestro-tenant-operations"
)

var tenantOperationsVPCIDNamespace = uuid.NewSHA1(uuid.Nil, []byte(tenantOperationsVPCIDNamespaceName))

func deriveTenantOperationsVPCID(siteID string) (string, error) {
	parsedSiteID, err := uuid.Parse(siteID)
	if err != nil {
		return "", fmt.Errorf("site_id must be a UUID: %w", err)
	}

	vpcID := uuid.NewSHA1(tenantOperationsVPCIDNamespace, parsedSiteID[:])
	return vpcID.String(), nil
}

func ensureTenantOperationsVPC(ctx context.Context, nicoClient *client, siteID string) (*VPC, bool, error) {
	vpcID, err := deriveTenantOperationsVPCID(siteID)
	if err != nil {
		return nil, false, err
	}

	vpc, err := nicoClient.GetVPC(ctx, vpcID)
	if err == nil {
		return checkedTenantOperationsVPC(vpc, vpcID, siteID, false)
	}
	if !errors.As(err, new(*notFoundError)) {
		return nil, false, fmt.Errorf("get tenant-operations VPC %q: %w", vpcID, err)
	}

	_, err = nicoClient.CreateVPC(ctx, VPCCreateRequest{
		ID:     vpcID,
		Name:   tenantOperationsVPCName,
		SiteID: siteID,
		Labels: tenantOperationsVPCLabels(),
	})
	if err == nil {
		vpc, err = nicoClient.GetVPC(ctx, vpcID)
		if err != nil {
			return nil, false, fmt.Errorf("get tenant-operations VPC %q after create: %w", vpcID, err)
		}
		return checkedTenantOperationsVPC(vpc, vpcID, siteID, true)
	}
	if !errors.As(err, new(*conflictError)) {
		return nil, false, fmt.Errorf("create tenant-operations VPC %q: %w", vpcID, err)
	}

	// Another Remediation Orchestrator replica may have created the deterministic VPC concurrently.
	vpc, err = nicoClient.GetVPC(ctx, vpcID)
	if err != nil {
		return nil, false, fmt.Errorf("get tenant-operations VPC %q after create conflict: %w", vpcID, err)
	}
	return checkedTenantOperationsVPC(vpc, vpcID, siteID, false)
}

func checkedTenantOperationsVPC(vpc *VPC, expectedVPCID, expectedSiteID string, created bool) (*VPC, bool, error) {
	validated, err := validateTenantOperationsVPC(vpc, expectedVPCID, expectedSiteID)
	if err != nil {
		return nil, false, err
	}
	return validated, created, nil
}

func validateTenantOperationsVPC(vpc *VPC, expectedVPCID, expectedSiteID string) (*VPC, error) {
	if vpc == nil {
		return nil, fmt.Errorf("NICo returned an empty tenant-operations VPC")
	}
	if vpc.ID != expectedVPCID {
		return nil, fmt.Errorf("NICo returned tenant-operations VPC %q, want %q", vpc.ID, expectedVPCID)
	}

	expectedSite, err := uuid.Parse(expectedSiteID)
	if err != nil {
		return nil, fmt.Errorf("site_id must be a UUID: %w", err)
	}
	actualSite, err := uuid.Parse(vpc.SiteID)
	if err != nil || actualSite != expectedSite {
		return nil, fmt.Errorf("NICo returned tenant-operations VPC %q for site %q, want %q", vpc.ID, vpc.SiteID, expectedSite.String())
	}
	return vpc, nil
}

func tenantOperationsVPCLabels() map[string]string {
	return map[string]string{
		"managed-by": "maestro",
		"purpose":    "tenant-operations",
	}
}
