// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundle

import (
	"context"
	"strings"
	"testing"
)

func TestValidate_Origin(t *testing.T) {
	valid := validPayload(
		ScriptBundleFile{Path: "scripts/example.star", Content: "value = 1\n"},
	)
	valid.Origin = &ScriptBundleOrigin{
		DeliveryKind:  "push",
		Repository:    "https://code.example/operator/workflows.git",
		CommitSHA:     strings.Repeat("a", 40),
		Ref:           "refs/heads/main",
		CIRunID:       "build-123",
		CIRunURL:      "https://ci.example/runs/build-123",
		DirtyWorktree: true,
	}
	bundle, err := Validate(context.Background(), valid)
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if bundle.Payload.Origin == valid.Origin {
		t.Fatal("Validate() retained caller-owned origin pointer")
	}
	if !bundle.Payload.Origin.DirtyWorktree {
		t.Fatal("DirtyWorktree = false, want true")
	}

	tests := []struct {
		name       string
		origin     ScriptBundleOrigin
		wantErrSub string
	}{
		{
			name:       "missing delivery kind",
			origin:     ScriptBundleOrigin{},
			wantErrSub: `delivery_kind must be "push"`,
		},
		{
			name:       "unsupported delivery kind",
			origin:     ScriptBundleOrigin{DeliveryKind: "pull"},
			wantErrSub: `delivery_kind must be "push"`,
		},
		{
			name: "control character",
			origin: ScriptBundleOrigin{
				DeliveryKind: "push",
				Ref:          "main\nsecret",
			},
			wantErrSub: "control characters",
		},
		{
			name: "bounded repository",
			origin: ScriptBundleOrigin{
				DeliveryKind: "push",
				Repository:   strings.Repeat("x", maxRepositoryLength+1),
			},
			wantErrSub: "exceeds 2048 bytes",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			payload := validPayload(
				ScriptBundleFile{Path: "scripts/example.star", Content: "value = 1\n"},
			)
			payload.Origin = &test.origin
			_, err := Validate(context.Background(), payload)
			if err == nil || !strings.Contains(err.Error(), test.wantErrSub) {
				t.Fatalf("Validate() error = %v, want containing %q", err, test.wantErrSub)
			}
		})
	}
}

func TestParseDigest_RejectsNonCanonicalValues(t *testing.T) {
	values := []string{
		"",
		"sha256:" + strings.Repeat("a", 64),
		strings.Repeat("A", 64),
		strings.Repeat("a", 63),
		strings.Repeat("g", 64),
	}
	for _, value := range values {
		if _, err := ParseDigest(value); err == nil {
			t.Fatalf("ParseDigest(%q) error = nil, want error", value)
		}
	}
}
