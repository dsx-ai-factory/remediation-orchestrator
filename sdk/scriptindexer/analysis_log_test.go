// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptindexer

import (
	"encoding/json"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptworkflow"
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
