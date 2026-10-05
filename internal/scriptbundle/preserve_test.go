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
	"reflect"
	"strings"
	"testing"
)

func TestPreserveOmittedUsesUploadedNamesAndExactRetainedContents(t *testing.T) {
	upload, err := Validate(t.Context(), validPayload(ScriptBundleFile{
		Path: "scripts/nested/library.star", Content: "value = 2\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	retained := "load(\"library.star\", \"value\")\nresult = value\n\n"
	current := []CurrentScript{
		{Name: "manual.star", Content: retained},
		{Name: "library.star", Content: "value = 1\n"},
	}
	combined, err := PreserveOmitted(t.Context(), upload, current)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Validate(t.Context(), validPayload(
		ScriptBundleFile{Path: "scripts/nested/library.star", Content: "value = 2\n"},
		ScriptBundleFile{Path: "scripts/manual.star", Content: retained},
	))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(combined, want) {
		t.Fatalf("combined bundle = %+v, want %+v", combined, want)
	}
	if len(upload.Payload.Files) != 1 || len(upload.Scripts) != 1 {
		t.Fatal("preservation mutated the uploaded bundle")
	}
	current[0], current[1] = current[1], current[0]
	reordered, err := PreserveOmitted(t.Context(), upload, current)
	if err != nil || !reflect.DeepEqual(reordered, combined) {
		t.Fatalf("snapshot order changed the bundle: %+v, %v", reordered, err)
	}
	if combined.Digest == upload.Digest {
		t.Fatal("retained content was omitted from the bundle digest")
	}
}

func TestPreserveOmittedRejectsInvalidRetainedScripts(t *testing.T) {
	upload, err := Validate(t.Context(), validPayload(ScriptBundleFile{
		Path: "scripts/upload.star", Content: "value = 1\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		script  CurrentScript
		wantErr string
	}{
		{"nested name", CurrentScript{Name: "nested/manual.star", Content: "value = 1\n"}, "path separators"},
		{"empty content", CurrentScript{Name: "manual.star"}, "non-empty"},
		{"missing dependency", CurrentScript{Name: "manual.star", Content: "load(\"missing.star\", \"value\")\n"}, "missing script"},
		{"oversized content", CurrentScript{Name: "manual.star", Content: strings.Repeat("x", MaxScriptBytes+1)}, "exceeds"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := PreserveOmitted(t.Context(), upload, []CurrentScript{test.script})
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("PreserveOmitted() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}
