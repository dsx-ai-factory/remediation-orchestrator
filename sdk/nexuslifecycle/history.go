// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexuslifecycle

import (
	"fmt"
	"slices"

	"go.temporal.io/api/history/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
)

// CheckHistory is an offline deployment-compatibility check, separate from
// determinism. The proposed catalog is explicit; recorded tenant configuration
// must not silently stand in for the proposed deployment. Tenant authorization
// remains in recorded workflow configuration and is not a catalog input.
func CheckHistory(c Catalog, h *history.History) error {
	if err := c.Validate(); err != nil {
		return err
	}
	// The deployment-wide discovery workflow has no tenant business dependency.
	// Exempt only its discovery operations; business calls still require admission.
	discovery := false
	for _, ev := range h.GetEvents() {
		if start := ev.GetWorkflowExecutionStartedEventAttributes(); start != nil {
			discovery = start.GetWorkflowType().GetName() == nexusdiscovery.WorkflowID
			break
		}
	}
	dc := temporalcodec.NewHistoryDataConverter()
	seen := map[Service]bool{}
	for _, ev := range h.GetEvents() {
		a := ev.GetActivityTaskScheduledEventAttributes()
		if a == nil || a.GetActivityType().GetName() != AcquireActivity {
			continue
		}
		var in AcquireArgs
		if err := dc.FromPayloads(a.GetInput(), &in); err != nil {
			return fmt.Errorf("decode Nexus dependency at event %d: %w", ev.GetEventId(), err)
		}
		if in.Tenant == "" || !slices.Contains(c.Services, in.Service) {
			return fmt.Errorf("deployment revision %d removes recorded Nexus dependency %q for tenant %q at event %d", c.Revision, in.Service.String(), in.Tenant, ev.GetEventId())
		}
		seen[in.Service] = true
	}
	// Older histories without dependency admission cannot establish tenant scope.
	// Fail visibly rather than report a false compatibility success.
	for _, ev := range h.GetEvents() {
		if a := ev.GetNexusOperationScheduledEventAttributes(); a != nil {
			if discovery && a.GetOperation() == nexusdiscovery.Operation {
				continue
			}
			svc := Service{Endpoint: a.GetEndpoint(), Name: a.GetService()}
			if !seen[svc] {
				return fmt.Errorf("Nexus dependency %q at event %d has no recorded tenant admission; compatibility requires explicit review", svc.String(), ev.GetEventId())
			}
		}
	}
	return nil
}
