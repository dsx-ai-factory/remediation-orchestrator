// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package atlassian

import (
	"encoding/json"
	"testing"
)

// TestWorkItemCommentSchemeJSDPublicTristate locks in that the *bool override
// distinguishes "field absent", "explicitly true", and "explicitly false" on
// jsdPublic. Without this, a non-JSM Jira response (no field) and a JSM
// internal note (field=false) would deserialize identically.
func TestWorkItemCommentSchemeJSDPublicTristate(t *testing.T) {
	tests := []struct {
		name string
		json string
		want func(*bool) bool
	}{
		{
			name: "absent",
			json: `{"id":"1"}`,
			want: func(p *bool) bool { return p == nil },
		},
		{
			name: "explicitly true",
			json: `{"id":"1","jsdPublic":true}`,
			want: func(p *bool) bool { return p != nil && *p },
		},
		{
			name: "explicitly false",
			json: `{"id":"1","jsdPublic":false}`,
			want: func(p *bool) bool { return p != nil && !*p },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c WorkItemCommentScheme
			if err := json.Unmarshal([]byte(tt.json), &c); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !tt.want(c.JSDPublic) {
				t.Fatalf("JSDPublic=%v did not match expectation", c.JSDPublic)
			}

			out, err := json.Marshal(&c)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			var round WorkItemCommentScheme
			if err := json.Unmarshal(out, &round); err != nil {
				t.Fatalf("re-unmarshal: %v", err)
			}
			if !tt.want(round.JSDPublic) {
				t.Fatalf("JSDPublic=%v after round-trip; raw=%s", round.JSDPublic, out)
			}
		})
	}
}

// TestWorkItemCommentPageSchemeCarriesTristate verifies the override survives
// through the page-level wrapper, which is how Jira actually returns the data.
func TestWorkItemCommentPageSchemeCarriesTristate(t *testing.T) {
	raw := `{"comments":[
		{"id":"1"},
		{"id":"2","jsdPublic":true},
		{"id":"3","jsdPublic":false}
	],"total":3}`

	var page WorkItemCommentPageScheme
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(page.Comments) != 3 {
		t.Fatalf("got %d comments, want 3", len(page.Comments))
	}
	if page.Comments[0].JSDPublic != nil {
		t.Fatalf("comment 1 JSDPublic should be nil, got %v", *page.Comments[0].JSDPublic)
	}
	if p := page.Comments[1].JSDPublic; p == nil || !*p {
		t.Fatalf("comment 2 JSDPublic should be &true, got %v", p)
	}
	if p := page.Comments[2].JSDPublic; p == nil || *p {
		t.Fatalf("comment 3 JSDPublic should be &false, got %v", p)
	}
}
