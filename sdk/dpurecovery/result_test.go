// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpurecovery

import (
	"testing"
	"time"
)

func TestRecoveryEvidenceIsBoundToOwnerAndTime(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name    string
		modify  func(*Result)
		invalid bool
	}{
		{"valid", func(*Result) {}, false},
		{"unverified", func(r *Result) { r.Recovered = false }, true},
		{"foreign workflow", func(r *Result) { r.WorkflowID = "other" }, true},
		{"foreign run", func(r *Result) { r.RunID = "other" }, true},
		{"missing incident", func(r *Result) { r.IncidentKey = "" }, true},
		{"expired", func(r *Result) { r.ValidUntil = now }, true},
		{"future", func(r *Result) { r.VerifiedAt = now.Add(time.Second) }, true},
		{"accepted only", func(r *Result) { r.Reason = "accepted" }, true},
		{"unknown action", func(r *Result) { r.Action = "force_restart" }, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := &Result{Recovered: true, Reason: "stable_health", Action: "restart", DataHall: "hall", SiteID: "site", HostMachineID: "host", DpuMachineIDs: []string{"dpu"}, IncidentKey: "incident", WorkflowID: "workflow", RunID: "run", StartedAt: now.Add(-time.Minute), VerifiedAt: now.Add(-time.Second), ValidUntil: now.Add(time.Minute)}
			tt.modify(r)
			err := r.ValidateOwner("workflow", "run", now)
			if (err != nil) != tt.invalid {
				t.Fatalf("evidence validation error=%v invalid=%v", err, tt.invalid)
			}
		})
	}
	var empty *Result
	if empty.ValidateOwner("workflow", "run", now) == nil {
		t.Fatal("nil evidence accepted")
	}
}
