// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package rocs_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs"
)

func TestNodeStateCloneCopiesNestedMutableFields(t *testing.T) {
	original := rocs.NodeState{
		Faults: map[string]rocs.Fault{
			"fault": {ID: "fault", Metadata: map[string]string{"severity": "initial"}},
			"empty": {ID: "empty"},
		},
		FailedDetails: map[string]rocs.HealthcheckFailure{
			"check": {Name: "check", Errors: []string{"initial"}},
			"empty": {Name: "empty"},
		},
	}
	cloned := original.Clone()
	cloned.Faults["fault"].Metadata["severity"] = "clone change"
	cloned.FailedDetails["check"].Errors[0] = "clone change"
	if original.Faults["fault"].Metadata["severity"] != "initial" || original.FailedDetails["check"].Errors[0] != "initial" {
		t.Fatalf("clone mutation changed original: %+v", original)
	}
	original.Faults["fault"].Metadata["severity"] = "original change"
	original.FailedDetails["check"].Errors[0] = "original change"
	if cloned.Faults["fault"].Metadata["severity"] != "clone change" || cloned.FailedDetails["check"].Errors[0] != "clone change" {
		t.Fatalf("original mutation changed clone: %+v", cloned)
	}
	if cloned.Faults["empty"].Metadata != nil || cloned.FailedDetails["empty"].Errors != nil {
		t.Fatal("clone changed nil nested fields to non-nil fields")
	}
	empty := (rocs.NodeState{}).Clone()
	if empty.Faults != nil || empty.FailedDetails != nil {
		t.Fatal("clone changed nil maps to non-nil maps")
	}
}
