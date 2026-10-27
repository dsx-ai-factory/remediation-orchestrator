// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sniff

import (
	"strings"
	"testing"
	"time"
)

func TestBuildRecordCoverageArgs(t *testing.T) {
	const at = "2026-09-08T12:00:00Z"

	t.Run("ConvertsEveryField", func(t *testing.T) {
		args, err := BuildRecordCoverageArgs("sniff_nccl", at,
			[]map[string]any{{
				"hostname":           "node-1",
				"disposition":        "eligible",
				"bucket":             "fresh_pass",
				"datacenter_node_id": "S1",
				"eligibility_reason": nil,
				"latest_verdict":     "PASSED",
				"latest_verdict_at":  "2026-09-08T06:00:00Z",
			}},
			[]map[string]any{{"hostname": "node-1", "workflow_id": "wf", "run_id": "run", "dry_run": true}},
		)
		if err != nil {
			t.Fatalf("BuildRecordCoverageArgs: %v", err)
		}
		if args.TestName != "sniff_nccl" || !args.OccurredAt.Equal(time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC)) {
			t.Errorf("header = %s %v", args.TestName, args.OccurredAt)
		}
		row := args.Rows[0]
		if row.Hostname != "node-1" || row.Disposition != DispositionEligible || row.Bucket != "fresh_pass" ||
			row.DatacenterNodeID != "S1" || row.EligibilityReason != "" || row.LatestVerdict != VerdictPassed ||
			row.LatestVerdictAt == nil || !row.LatestVerdictAt.Equal(time.Date(2026, 9, 8, 6, 0, 0, 0, time.UTC)) {
			t.Errorf("row = %+v", row)
		}
		launch := args.Launches[0]
		if launch.Hostname != "node-1" || launch.WorkflowID != "wf" || launch.RunID != "run" || !launch.DryRun || launch.Error != "" {
			t.Errorf("launch = %+v", launch)
		}
	})

	valid := []map[string]any{{"hostname": "node-1", "disposition": "eligible", "bucket": "fresh_pass"}}
	cases := map[string]struct {
		occurredAt string
		rows       []map[string]any
		launches   []map[string]any
		want       string
	}{
		"bad occurred_at": {occurredAt: "yesterday", rows: valid, want: "not RFC3339"},
		"unknown row key": {occurredAt: at, rows: []map[string]any{{
			"hostname": "node-1", "disposition": "eligible", "bucket": "fresh_pass", "buckets": "x",
		}}, want: "unknown key(s) buckets"},
		"non-string value": {occurredAt: at, rows: []map[string]any{{
			"hostname": 7, "disposition": "eligible", "bucket": "fresh_pass",
		}}, want: "hostname must be a string"},
		"bad verdict time": {occurredAt: at, rows: []map[string]any{{
			"hostname": "node-1", "disposition": "eligible", "bucket": "fresh_pass",
			"latest_verdict": "PASSED", "latest_verdict_at": "noon",
		}}, want: "latest_verdict_at"},
		"missing bucket": {occurredAt: at, rows: []map[string]any{{
			"hostname": "node-1", "disposition": "eligible",
		}}, want: "bucket is required"},
		"unknown launch key": {
			occurredAt: at, rows: valid,
			launches: []map[string]any{{"hostname": "node-1", "workflow_id": "wf", "runid": "x"}}, want: "unknown key(s) runid",
		},
		"dry_run not bool": {
			occurredAt: at, rows: valid,
			launches: []map[string]any{{"hostname": "node-1", "workflow_id": "wf", "dry_run": "yes"}}, want: "dry_run must be a bool",
		},
		"launch without outcome": {
			occurredAt: at, rows: valid,
			launches: []map[string]any{{"hostname": "node-1"}}, want: "needs a workflow_id or an error",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := BuildRecordCoverageArgs("sniff_nccl", tc.occurredAt, tc.rows, tc.launches)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}
