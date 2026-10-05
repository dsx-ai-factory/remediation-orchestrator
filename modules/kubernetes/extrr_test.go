// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"testing"

	nvsprotos "github.com/nvidia/nvsentinel/data-models/pkg/protos"
)

func TestParseExtRR(t *testing.T) {
	obj := map[string]any{
		"spec": map[string]any{
			"healthEvent": map[string]any{
				"nodeName":  "worker-01",
				"checkName": "nvml-xid-79",
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{"type": extRROwnershipReleasedCondition, "status": "True"},
				map[string]any{"type": extRRRemediationCompleteCondition, "status": "Unknown"},
			},
		},
	}

	extrr, err := parseExtRR(obj)
	if err != nil {
		t.Fatalf("parseExtRR() error = %v", err)
	}

	nodeName, ok := extRRNodeName(extrr)
	if !ok || nodeName != "worker-01" {
		t.Fatalf("extRRNodeName() = %q, ok = %v, want worker-01, true", nodeName, ok)
	}

	if !isPendingExtRR(extrr) {
		t.Fatal("isPendingExtRR() = false, want true")
	}
}

func TestIsPendingExtRR(t *testing.T) {
	tests := []struct {
		name  string
		extrr *nvsprotos.ExternalRemediationRequest
		want  bool
	}{
		{
			name: "ready for external remediation",
			extrr: &nvsprotos.ExternalRemediationRequest{
				Status: &nvsprotos.ExternalRemediationRequestStatus{
					Conditions: []*nvsprotos.Condition{
						{Type: extRROwnershipReleasedCondition, Status: "True"},
						{Type: extRRRemediationCompleteCondition, Status: "Unknown"},
					},
				},
			},
			want: true,
		},
		{
			name: "ownership not released",
			extrr: &nvsprotos.ExternalRemediationRequest{
				Status: &nvsprotos.ExternalRemediationRequestStatus{
					Conditions: []*nvsprotos.Condition{
						{Type: extRROwnershipReleasedCondition, Status: "Unknown"},
						{Type: extRRRemediationCompleteCondition, Status: "Unknown"},
					},
				},
			},
			want: false,
		},
		{
			name: "ownership released completion true",
			extrr: &nvsprotos.ExternalRemediationRequest{
				Status: &nvsprotos.ExternalRemediationRequestStatus{
					Conditions: []*nvsprotos.Condition{
						{Type: extRROwnershipReleasedCondition, Status: "True"},
						{Type: extRRRemediationCompleteCondition, Status: "True"},
					},
				},
			},
			want: false,
		},
		{
			name: "ownership released completion false",
			extrr: &nvsprotos.ExternalRemediationRequest{
				Status: &nvsprotos.ExternalRemediationRequestStatus{
					Conditions: []*nvsprotos.Condition{
						{Type: extRROwnershipReleasedCondition, Status: "True"},
						{Type: extRRRemediationCompleteCondition, Status: "False"},
					},
				},
			},
			want: false,
		},
		{
			name: "ownership true missing completion condition",
			extrr: &nvsprotos.ExternalRemediationRequest{
				Status: &nvsprotos.ExternalRemediationRequestStatus{
					Conditions: []*nvsprotos.Condition{
						{Type: extRROwnershipReleasedCondition, Status: "True"},
					},
				},
			},
			want: true,
		},
		{
			name:  "missing status",
			extrr: &nvsprotos.ExternalRemediationRequest{},
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPendingExtRR(tt.extrr); got != tt.want {
				t.Fatalf("isPendingExtRR() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestExtRRNodeName(t *testing.T) {
	tests := []struct {
		name   string
		extrr  *nvsprotos.ExternalRemediationRequest
		want   string
		wantOK bool
	}{
		{
			name: "nested health event node name",
			extrr: &nvsprotos.ExternalRemediationRequest{
				Spec: &nvsprotos.ExternalRemediationRequestSpec{
					HealthEvent: &nvsprotos.HealthEvent{NodeName: "worker-01"},
				},
			},
			want:   "worker-01",
			wantOK: true,
		},
		{
			name: "empty node name",
			extrr: &nvsprotos.ExternalRemediationRequest{
				Spec: &nvsprotos.ExternalRemediationRequestSpec{
					HealthEvent: &nvsprotos.HealthEvent{NodeName: ""},
				},
			},
			wantOK: false,
		},
		{
			name:   "missing spec",
			extrr:  &nvsprotos.ExternalRemediationRequest{},
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := extRRNodeName(tt.extrr)
			if ok != tt.wantOK {
				t.Fatalf("extRRNodeName() ok = %v, want %v", ok, tt.wantOK)
			}
			if got != tt.want {
				t.Fatalf("extRRNodeName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHealthEventToMap(t *testing.T) {
	he := &nvsprotos.HealthEvent{
		NodeName:  "worker-01",
		CheckName: "nvml-xid-79",
	}

	got, ok := healthEventToMap(he)
	if !ok {
		t.Fatal("healthEventToMap() ok = false, want true")
	}
	if got["checkName"] != "nvml-xid-79" {
		t.Fatalf("health event checkName = %v, want nvml-xid-79", got["checkName"])
	}
	if got["nodeName"] != "worker-01" {
		t.Fatalf("health event nodeName = %v, want worker-01", got["nodeName"])
	}
}

func TestExternalRemediationEntrypointMatchesCluster(t *testing.T) {
	tests := []struct {
		name    string
		opts    onExternalRemediationOpts
		cluster string
		want    bool
	}{
		{
			name:    "specific cluster matches",
			opts:    onExternalRemediationOpts{ClusterName: "cluster-a"},
			cluster: "cluster-a",
			want:    true,
		},
		{
			name:    "specific cluster does not match",
			opts:    onExternalRemediationOpts{ClusterName: "cluster-a"},
			cluster: "cluster-b",
			want:    false,
		},
		{
			name:    "all-configured-clusters entrypoint matches",
			opts:    onExternalRemediationOpts{AllConfiguredClusters: true},
			cluster: "cluster-b",
			want:    true,
		},
		{
			name:    "empty entrypoint does not implicitly match",
			cluster: "cluster-b",
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := externalRemediationEntrypointMatchesCluster(&tt.opts, tt.cluster); got != tt.want {
				t.Fatalf("externalRemediationEntrypointMatchesCluster(%+v, %q) = %v, want %v", tt.opts, tt.cluster, got, tt.want)
			}
		})
	}
}
