// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

const (
	dispatchTestRunID      = "99999999-9999-4999-8999-999999999999"
	dispatchTestResetRunID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

func TestDispatchLaunchNamespaceIdentity(t *testing.T) {
	first, err := dispatchLaunchNamespace(dispatchTestRunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		runID    string
		sequence uint64
		wantSame bool
	}{
		{"same launch", dispatchTestRunID, 1, true},
		{"later launch in same run", dispatchTestRunID, 2, false},
		{"another workflow run", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := dispatchLaunchNamespace(tt.runID, tt.sequence)
			if err != nil {
				t.Fatal(err)
			}
			if (got == first) != tt.wantSame {
				t.Errorf("namespace = %s, first = %s, want same = %t", got, first, tt.wantSame)
			}
			if got.Version() != 5 {
				t.Errorf("namespace %s is not UUIDv5", got)
			}
		})
	}
}

func TestDispatchLaunchNamespaceRejectsMissingIdentity(t *testing.T) {
	tests := []struct {
		name     string
		runID    string
		sequence uint64
		want     string
	}{
		{"missing run", "", 1, "workflow run UUID"},
		{"invalid run", "not-a-uuid", 1, "workflow run UUID"},
		{"zero run", uuid.Nil.String(), 1, "workflow run UUID"},
		{"missing sequence", dispatchTestRunID, 0, "launch sequence"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := dispatchLaunchNamespace(tt.runID, tt.sequence)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("dispatchLaunchNamespace error = %v, want %q", err, tt.want)
			}
		})
	}
}
