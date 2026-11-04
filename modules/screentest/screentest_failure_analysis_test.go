// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

func TestNewFailureAnalysis(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   analysisFields
		want failureAnalysisResponse
	}{
		{
			name: "an empty operator category is no correction",
			in:   analysisFields{Category: ptr("SOFTWARE"), OperatorCategory: ptr(""), CorrectionsAllowed: true},
			want: failureAnalysisResponse{Category: "SOFTWARE", PrismCategory: "SOFTWARE", CanConfirm: true, CanEdit: true},
		},
		{
			name: "an operator category on an unclassified failure classifies it",
			in: analysisFields{
				OperatorCategory: ptr("GPU"), State: ptr(results.ClassificationStateAgentRunning), CorrectionsAllowed: true,
			},
			want: failureAnalysisResponse{
				Category: "GPU", OperatorCategory: ptr("GPU"), ClassificationState: ptr(results.ClassificationStateAgentRunning),
				CanEdit: true,
			},
		},
		{
			name: "a classified row is never pending",
			in:   analysisFields{Category: ptr("GPU"), State: ptr(results.ClassificationStateAgentRunning)},
			want: failureAnalysisResponse{Category: "GPU", PrismCategory: "GPU", ClassificationState: ptr(results.ClassificationStateAgentRunning)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := newFailureAnalysis(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("newFailureAnalysis() =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}
