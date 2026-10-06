// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package telemetry

import (
	"reflect"
	"testing"

	semconv "go.opentelemetry.io/otel/semconv/v1.27.0"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/version"
)

func TestBuildResourceAttributes(t *testing.T) {
	t.Setenv("HOSTNAME", "")

	tests := []struct {
		name          string
		environmentID string
		datacenter    string
		csp           string
		want          map[string]string
	}{
		{
			name:          "all configured",
			environmentID: "environment-a",
			datacenter:    "datacenter-a",
			csp:           "csp-a",
			want: map[string]string{
				"deployment.name": "environment-a",
				"datacenter_name": "datacenter-a",
				"csp":             "csp-a",
			},
		},
		{
			name: "all empty",
			want: map[string]string{},
		},
		{
			name:          "environment only",
			environmentID: "environment-a",
			want: map[string]string{
				"deployment.name": "environment-a",
			},
		},
		{
			name:       "datacenter only",
			datacenter: "datacenter-a",
			want: map[string]string{
				"datacenter_name": "datacenter-a",
			},
		},
		{
			name: "csp only",
			csp:  "csp-a",
			want: map[string]string{
				"csp": "csp-a",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := map[string]string{
				string(semconv.ServiceNameKey):    "maestro",
				string(semconv.ServiceVersionKey): version.Version,
			}
			for key, value := range tt.want {
				want[key] = value
			}

			got := make(map[string]string)
			for _, attr := range buildResourceAttributes(tt.environmentID, tt.datacenter, tt.csp).Attributes() {
				got[string(attr.Key)] = attr.Value.AsString()
			}

			if !reflect.DeepEqual(got, want) {
				t.Errorf("buildResourceAttributes(%q, %q, %q) attributes = %v, want %v", tt.environmentID, tt.datacenter, tt.csp, got, want)
			}
		})
	}
}
