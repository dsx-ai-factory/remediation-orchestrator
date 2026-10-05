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
)

func TestCallbackWorkflowIDsIncludeNodeUID(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{
			name: "cordon uid truncated",
			got:  GetOnCordonWorkflowID("script.star", "entrypoint", "node-1", "1234567890"),
			want: "on_cordon_node_script.star-entrypoint-node-1-12345678",
		},
		{
			name: "cordon short uid",
			got:  GetOnCordonWorkflowID("script.star", "entrypoint", "node-1", "1234"),
			want: "on_cordon_node_script.star-entrypoint-node-1-1234",
		},
		{
			name: "taint all taints uid truncated",
			got:  GetOnTaintWorkflowID("script.star", "entrypoint", "node-1", "1234567890", ""),
			want: "on_taint_node_script.star-entrypoint-node-1-12345678",
		},
		{
			name: "taint key uid truncated",
			got:  GetOnTaintWorkflowID("script.star", "entrypoint", "node-1", "1234567890", "taint-key"),
			want: "on_taint_node_script.star-entrypoint-node-1-12345678-taint-key",
		},
		{
			name: "cr uid truncated",
			got:  GetOnCRCreatedWorkflowID("script.star", "entrypoint", "cluster-1", "cr-1", "1234567890"),
			want: "on_cr_created_script.star-entrypoint-cluster-1-cr-1-12345678",
		},
		{
			name: "cr short uid",
			got:  GetOnCRCreatedWorkflowID("script.star", "entrypoint", "cluster-1", "cr-1", "1234"),
			want: "on_cr_created_script.star-entrypoint-cluster-1-cr-1-1234",
		},
		{
			name: "external remediation uid truncated",
			got:  GetOnExternalRemediationWorkflowID("script.star", "entrypoint", "cluster-1", "extrr-1", "1234567890"),
			want: "on_external_remediation_script.star-entrypoint-cluster-1-extrr-1-12345678",
		},
		{
			name: "external remediation short uid",
			got:  GetOnExternalRemediationWorkflowID("script.star", "entrypoint", "cluster-1", "extrr-1", "1234"),
			want: "on_external_remediation_script.star-entrypoint-cluster-1-extrr-1-1234",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Fatalf("workflow ID = %q, want %q", tt.got, tt.want)
			}
		})
	}
}
