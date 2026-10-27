// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"errors"
	"strings"
	"testing"
)

func TestExtractTestIdentifier(t *testing.T) {
	tests := []struct {
		name  string
		entry *ResultEntry
		want  string
	}{
		{
			name: "healthcheck from wrappers command",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "/opt/bin/wrappers/healthcheck --from-host",
				},
			},
			want: "healthcheck",
		},
		{
			name: "single_node_nccl from screen.py --test",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "/opt/screen_test/screen.py snst --test single_node_nccl --config /opt/screen_test_framework/config.cluster-c.yaml",
				},
			},
			want: "single_node_nccl",
		},
		{
			name: "nvssvt from command with --debug flag (matched by known test name)",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "/opt/screen_test/screen.py --debug nvssvt --test dgemm --profile cluster_c_gb200 --test-name-as-log-dir",
				},
			},
			want: "nvssvt", // Matched by known test name, not by --debug parsing
		},
		{
			name: "dcgmi from dcgmi diag command",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "dcgmi diag -r 4 -p \"nvbandwidth.is_allowed=false;eud.passthrough_args='run_tests=compute,high_vf,memory,misc'\" -j -v > /logs/dcgmi.json",
				},
			},
			want: "dcgmi",
		},
		{
			name: "nccl_loopback from screen.py --test",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "/opt/screen_test/screen.py snst --test single_node_nccl_loopback --config /opt/screen_test_framework/config.cluster-c.yaml",
				},
			},
			want: "single_node_nccl_loopback",
		},
		{
			name: "known test name found in custom command",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "/some/custom/path/to/nccl test execution",
				},
			},
			want: "nccl", // Matched by simple pattern (Strategy 1)
		},
		{
			name: "multinccl not matched as nccl (ordering guard)",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "multinccl \t--env-var='SLURM_CONF=/path/slurm.conf' --json",
				},
			},
			want: "multinccl",
		},
		{
			name: "multiperf from bare binary invocation",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "multiperf \t--targets='node1,node2' --json",
				},
			},
			want: "multiperf",
		},
		{
			name: "no wfrun returns unknown",
			entry: &ResultEntry{
				Message: "some failure",
			},
			want: "unknown",
		},
		{
			name: "empty command returns unknown",
			entry: &ResultEntry{
				Wfrun: &WfrunReport{
					Command: "",
				},
			},
			want: "unknown",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractTestIdentifier(tt.entry)
			if got != tt.want {
				t.Errorf("extractTestIdentifier() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractNodesFromFailedPairs_ExceedsMaxTestSuites(t *testing.T) {
	// Create a slice that exceeds maxTestSuites
	excessiveTestSuites := make([]TestSuite, maxTestSuites+1)
	for i := range excessiveTestSuites {
		excessiveTestSuites[i] = TestSuite{
			Nodes:  []string{"host1", "host2"},
			Passed: false,
		}
	}

	_, err := extractNodesFromFailedPairs(excessiveTestSuites)
	if err == nil {
		t.Fatal("Expected exceeded max test suites error, got nil")
	}

	if !errors.Is(err, ErrExceededMaxTestSuites) {
		t.Errorf("Expected ErrExceededMaxTestSuites, got: %v", err)
	}

	if !strings.Contains(err.Error(), "exceeds maximum") {
		t.Errorf("Expected error to mention exceeding maximum, got: %v", err)
	}
}
