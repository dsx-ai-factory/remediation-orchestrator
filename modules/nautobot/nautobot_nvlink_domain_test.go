// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nautobot

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestNvlinkDomain_Attrs(t *testing.T) {
	testNvlinkDomain := &NvlinkDomain{
		Id:   "domain-1",
		Name: "test-domain",
		Members: []DcimDevice{{
			Id:   "device-1",
			Name: "test-device-1",
		}},
		Status: Status{Id: "active", Name: "Active"},
		Tags:   []Tag{{Id: "tag1", Name: "test-tag"}},
	}
	attrs := testNvlinkDomain.Attrs()
	tests := []struct {
		key    string
		expect string
	}{
		{"id", testNvlinkDomain.Id},
		{"object_type", testNvlinkDomain.ObjectType},
		{"name", testNvlinkDomain.Name},
		{"status", testNvlinkDomain.Status.Name},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			starVal, err := attrs[tt.key].ToStarValue(nil, tt.key)
			if err != nil {
				t.Fatalf("ToStarValue failed: %v", err)
			}
			str, ok := starVal.(starlark.String)
			if !ok {
				t.Fatalf("expected starlark.String for key %s, got %T", tt.key, starVal)
			}
			if string(str) != tt.expect {
				t.Errorf("%s: got %q, want %q", tt.key, str, tt.expect)
			}
		})
	}

	t.Run("tags", func(t *testing.T) {
		starVal, err := attrs["tags"].ToStarValue(nil, "tags")
		if err != nil {
			t.Fatalf("ToStarValue failed: %v", err)
		}
		lst, ok := starVal.(*starlark.List)
		if !ok {
			t.Fatalf("expected starlark.List for tags, got %T", starVal)
		}
		expectTags := make([]string, len(testNvlinkDomain.Tags))
		for i, tag := range testNvlinkDomain.Tags {
			expectTags[i] = tag.Name
		}
		if lst.Len() != len(expectTags) {
			t.Fatalf("tags: got %d, want %d", lst.Len(), len(expectTags))
		}
		for i, want := range expectTags {
			str, ok := lst.Index(i).(starlark.String)
			if !ok {
				t.Errorf("tags[%d]: expected starlark.String, got %T", i, lst.Index(i))
				continue
			}
			if string(str) != want {
				t.Errorf("tags[%d]: got %q, want %q", i, str, want)
			}
		}
	})
}
