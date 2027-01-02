// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/breakfix/episode"
	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
)

// CurrentOwnershipEvent preserves the legacy event type and pointer identity for callers.
func CurrentOwnershipEvent(events []*NodeHistory) *NodeHistory {
	records := make([]*historysdk.Record, len(events))
	for i, event := range events {
		records[i] = (*historysdk.Record)(event)
	}
	return (*NodeHistory)(episode.CurrentOwnershipEvent(records))
}
