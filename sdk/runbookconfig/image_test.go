// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package runbookconfig

import "testing"

// A selected image must use only the supplied values and reject incomplete inputs.
func TestImageConfigPath(t *testing.T) {
	for _, tc := range []struct {
		name            string
		image           ImageConfig
		want, wantError string
	}{
		{name: "explicit", image: ImageConfig{Host: "registry.example.com", Org: "org", Team: "team", Name: "tool", Tag: "v1"}, want: "registry.example.com/org/team/tool:v1"},
		{name: "preserve supplied spelling", image: ImageConfig{Host: "registry.example.com:5000", Org: "org/sub", Team: "team", Name: "tool", Tag: " v1 "}, want: "registry.example.com:5000/org/sub/team/tool: v1 "},
		{name: "no implicit registry", image: ImageConfig{}, wantError: "ImageConfig invalid: host is empty"},
		{name: "organization required", image: ImageConfig{Host: "registry.example.com"}, wantError: "ImageConfig invalid: org is empty"},
		{name: "team required", image: ImageConfig{Host: "registry.example.com", Org: "org"}, wantError: "ImageConfig invalid: team is empty"},
		{name: "name required", image: ImageConfig{Host: "registry.example.com", Org: "org", Team: "team"}, wantError: "ImageConfig invalid: name is empty"},
		{name: "tag required", image: ImageConfig{Host: "registry.example.com", Org: "org", Team: "team", Name: "tool"}, wantError: "ImageConfig invalid: tag is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.image.GetFullImagePath()
			if tc.wantError != "" {
				if err == nil || err.Error() != tc.wantError || got != "" {
					t.Fatalf("GetFullImagePath() = %q, %v; want empty path and %q", got, err, tc.wantError)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("GetFullImagePath() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
