// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"reflect"
	"testing"
)

func TestParseDrainReason(t *testing.T) {
	tests := []struct {
		name         string
		reason       string
		expectedTags DrainReasonTagMap
	}{
		{
			name:         "empty reason",
			reason:       "",
			expectedTags: DrainReasonTagMap{},
		},
		{
			name:         "single tag at beginning",
			reason:       "[J] OPS-911; node unexpectedly quit",
			expectedTags: DrainReasonTagMap{"J": true},
		},
		{
			name:         "multiple tags",
			reason:       "[J] OPS-911; [A] In DCA Triage; [HC] NONE hw_sys_stor_nvme_dev_speed",
			expectedTags: DrainReasonTagMap{"J": true, "A": true, "HC": true},
		},
		{
			name:         "tag with underscores and numbers",
			reason:       "[CSPU_RMA] automated tagging; [T] Testing mode",
			expectedTags: DrainReasonTagMap{"CSPU_RMA": true, "T": true},
		},
		{
			name:         "no tags",
			reason:       "node unexpectedly quit",
			expectedTags: DrainReasonTagMap{},
		},
		{
			name:         "tag at end",
			reason:       "node unexpectedly quit [RMA]",
			expectedTags: DrainReasonTagMap{"RMA": true},
		},
		{
			name:         "duplicate tags",
			reason:       "[A] first occurrence; [A] second occurrence",
			expectedTags: DrainReasonTagMap{"A": true},
		},
		{
			name:         "whitespace cleanup",
			reason:       "[T]   ; ; extra whitespace  ;  ",
			expectedTags: DrainReasonTagMap{"T": true},
		},
		{
			name:         "complex real-world example",
			reason:       "[J] SDO-5554; [A] In DCA Triage; [HC] NONE hw_sys_stor_nvme_dev_speed: found 'speed:16; hw_sys_stor_nvme_dev_width: found 'width:4'; : Not responding",
			expectedTags: DrainReasonTagMap{"J": true, "A": true, "HC": true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ParseDrainReason(tt.reason)

			if !reflect.DeepEqual(result.Tags, tt.expectedTags) {
				t.Errorf("ParseDrainReason().Tags = %v, want %v", result.Tags, tt.expectedTags)
			}
		})
	}
}

func TestParsedDrainReason_HasTag(t *testing.T) {
	parsed := ParseDrainReason("[J] OPS-911; [A] In DCA Triage; [HC] NONE")

	tests := []struct {
		tag      string
		expected bool
	}{
		{"J", true},
		{"A", true},
		{"HC", true},
		{"T", false},
		{"RMA", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run("tag_"+tt.tag, func(t *testing.T) {
			result := parsed.HasTag(tt.tag)
			if result != tt.expected {
				t.Errorf("HasTag(%q) = %v, want %v", tt.tag, result, tt.expected)
			}
		})
	}
}

func TestParsedDrainReason_HasAnyTag(t *testing.T) {
	parsed := ParseDrainReason("[J] OPS-911; [A] In DCA Triage; [HC] NONE")

	tests := []struct {
		name     string
		tags     []string
		expected bool
	}{
		{"has one", []string{"J"}, true},
		{"has multiple", []string{"J", "A"}, true},
		{"has some", []string{"J", "T"}, true},
		{"has none", []string{"T", "RMA"}, false},
		{"empty list", []string{}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := parsed.HasAnyTag(tt.tags...)
			if result != tt.expected {
				t.Errorf("HasAnyTag(%v) = %v, want %v", tt.tags, result, tt.expected)
			}
		})
	}
}

func TestParsedDrainReason_HasAllTags(t *testing.T) {
	parsed := ParseDrainReason("[J] OPS-911; [A] In DCA Triage; [HC] NONE")

	tests := []struct {
		name     string
		tags     []string
		expected bool
	}{
		{"has one", []string{"J"}, true},
		{"has all", []string{"J", "A", "HC"}, true},
		{"missing one", []string{"J", "A", "T"}, false},
		{"has none", []string{"T", "RMA"}, false},
		{"empty list", []string{}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := parsed.HasAllTags(tt.tags...)
			if result != tt.expected {
				t.Errorf("HasAllTags(%v) = %v, want %v", tt.tags, result, tt.expected)
			}
		})
	}
}

func TestParsedDrainReason_GetTags(t *testing.T) {
	tests := []struct {
		name     string
		reason   string
		expected []string
	}{
		{
			name:     "multiple tags",
			reason:   "[J] OPS-911; [A] In DCA Triage; [HC] NONE",
			expected: []string{"J", "A", "HC"},
		},
		{
			name:     "single tag",
			reason:   "[T] Testing",
			expected: []string{"T"},
		},
		{
			name:     "no tags",
			reason:   "no tags here",
			expected: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed := ParseDrainReason(tt.reason)
			result := parsed.GetTags()

			// Sort both slices for comparison since map iteration order is not guaranteed
			if len(result) != len(tt.expected) {
				t.Errorf("GetTags() returned %d tags, want %d", len(result), len(tt.expected))
				return
			}

			// Check that all expected tags are present
			for _, expectedTag := range tt.expected {
				found := false
				for _, actualTag := range result {
					if actualTag == expectedTag {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("GetTags() missing expected tag %q, got %v", expectedTag, result)
				}
			}
		})
	}
}

func TestParsedDrainReason_HasOnlyTagsFrom(t *testing.T) {
	tests := []struct {
		name        string
		reason      string
		allowedTags []string
		expected    bool
	}{
		{
			name:        "no tags - should return true",
			reason:      "no tags here",
			allowedTags: []string{"A", "AF", "HC"},
			expected:    true,
		},
		{
			name:        "single allowed tag",
			reason:      "[A] In DCA Triage",
			allowedTags: []string{"A", "AF", "HC", "J", "RTM"},
			expected:    true,
		},
		{
			name:        "single disallowed tag",
			reason:      "[RMA] needs replacement",
			allowedTags: []string{"A", "AF", "HC", "J", "RTM"},
			expected:    false,
		},
		{
			name:        "multiple allowed tags",
			reason:      "[J] OPS-911; [A] In DCA Triage; [HC] NONE",
			allowedTags: []string{"A", "AF", "HC", "J", "RTM"},
			expected:    true,
		},
		{
			name:        "mixed allowed and disallowed tags",
			reason:      "[A] In DCA Triage; [RMA] needs replacement",
			allowedTags: []string{"A", "AF", "HC", "J", "RTM"},
			expected:    false,
		},
		{
			name:        "all disallowed tags",
			reason:      "[RMA] needs replacement; [T] testing",
			allowedTags: []string{"A", "AF", "HC", "J", "RTM"},
			expected:    false,
		},
		{
			name:        "empty allowed list - all tags disallowed",
			reason:      "[A] In DCA Triage",
			allowedTags: []string{},
			expected:    false,
		},
		{
			name:        "empty allowed list with no tags - should return true",
			reason:      "no tags here",
			allowedTags: []string{},
			expected:    true,
		},
		{
			name:        "tag at end of reason",
			reason:      "node unexpectedly quit [RMA]",
			allowedTags: []string{"A", "AF", "HC", "J", "RTM"},
			expected:    false,
		},
		{
			name:        "example-dc allowed tags including FACT",
			reason:      "[FACT] factory test mode",
			allowedTags: []string{"A", "AF", "FACT", "HC", "J", "RTM"},
			expected:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed := ParseDrainReason(tt.reason)
			result := parsed.HasOnlyTagsFrom(tt.allowedTags)
			if result != tt.expected {
				t.Errorf("HasOnlyTagsFrom(%v) = %v, want %v (reason: %q, tags: %v)",
					tt.allowedTags, result, tt.expected, tt.reason, parsed.GetTags())
			}
		})
	}
}
