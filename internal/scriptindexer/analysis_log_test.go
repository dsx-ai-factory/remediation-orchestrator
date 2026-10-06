// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptindexer

import (
	"encoding/json"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptworkflow"
)

func analysisLogForEvents(t *testing.T, events []scriptworkflow.Event) *scriptworkflow.AnalysisLog {
	t.Helper()
	payload, err := json.Marshal(struct {
		Events []scriptworkflow.Event `json:"events"`
	}{Events: events})
	if err != nil {
		t.Fatalf("marshal analysis events: %v", err)
	}
	log := scriptworkflow.NewAnalysisLog()
	if err := json.Unmarshal(payload, log); err != nil {
		t.Fatalf("create spooled analysis log: %v", err)
	}
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Errorf("close analysis log: %v", err)
		}
	})
	return log
}
