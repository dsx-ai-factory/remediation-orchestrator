// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"reflect"
	"testing"

	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

func hostID(id string) schemav3.TargetIdentifier {
	return schemav3.TargetIdentifier{TargetID: id, TargetIDType: schemav3.TargetIDTypeHostname}
}

func TestResultHosts(t *testing.T) {
	t.Parallel()
	serial := schemav3.TargetIdentifier{TargetID: "SN1", TargetIDType: schemav3.TargetIDTypeSerialNumber}
	parent := hostID("n-01")
	tests := []struct {
		name    string
		targets []schemav3.Target
		want    []string
	}{
		{"node with hostname", []schemav3.Target{
			{TargetType: schemav3.TargetTypeNode, TargetIdentifiers: []schemav3.TargetIdentifier{serial, hostID("n-01")}},
		}, []string{"n-01"}},
		{"node with serial only", []schemav3.Target{
			{TargetType: schemav3.TargetTypeNode, TargetIdentifiers: []schemav3.TargetIdentifier{serial}},
		}, nil},
		{"gpu with hostname parent", []schemav3.Target{
			{TargetType: schemav3.TargetTypeGPU, TargetIdentifiers: []schemav3.TargetIdentifier{serial}, ParentTargetIdentifier: &parent},
		}, []string{"n-01"}},
		{"link without parent", []schemav3.Target{
			{TargetType: schemav3.TargetTypeLink, TargetIdentifiers: []schemav3.TargetIdentifier{serial}},
		}, nil},
		{"gpu with non-hostname parent", []schemav3.Target{
			{TargetType: schemav3.TargetTypeGPU, ParentTargetIdentifier: &serial},
		}, nil},
		{"cluster", []schemav3.Target{
			{TargetType: schemav3.TargetTypeCluster, TargetIdentifiers: []schemav3.TargetIdentifier{
				{TargetID: "c1", TargetIDType: schemav3.TargetIDTypeName},
			}},
		}, nil},
		{"two gpus on one parent", []schemav3.Target{
			{TargetType: schemav3.TargetTypeGPU, ParentTargetIdentifier: &parent},
			{TargetType: schemav3.TargetTypeGPU, ParentTargetIdentifier: &parent},
		}, []string{"n-01"}},
		{"first-seen order", []schemav3.Target{
			{TargetType: schemav3.TargetTypeNode, TargetIdentifiers: []schemav3.TargetIdentifier{hostID("n-02")}},
			{TargetType: schemav3.TargetTypeNode, TargetIdentifiers: []schemav3.TargetIdentifier{hostID("n-01")}},
			{TargetType: schemav3.TargetTypeNode, TargetIdentifiers: []schemav3.TargetIdentifier{hostID("n-02")}},
		}, []string{"n-02", "n-01"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resultHosts(tc.targets); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("resultHosts() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestResultNodes(t *testing.T) {
	t.Parallel()
	one := resultNodes([]string{"n-01"}, "FAILED")
	if len(one) != 1 || one[0].Hostname != "n-01" || one[0].HostStatus == nil || *one[0].HostStatus != "FAILED" {
		t.Errorf("one host: %+v", one)
	}
	two := resultNodes([]string{"n-01", "n-02"}, "FAILED")
	if len(two) != 2 {
		t.Fatalf("two hosts: len = %d", len(two))
	}
	for _, n := range two {
		if n.HostStatus != nil {
			t.Errorf("node %s HostStatus = %q, want nil", n.Hostname, *n.HostStatus)
		}
	}
	if got := resultNodes(nil, "FAILED"); len(got) != 0 {
		t.Errorf("no hosts: %+v", got)
	}
}
