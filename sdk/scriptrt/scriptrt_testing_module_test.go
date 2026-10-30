// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"slices"
	"testing"

	"github.com/neilotoole/slogt"
)

// The activity-backed bindings dispatch bare, multi-argument Temporal
// activities that only the static loader can serve. Without a worker they
// must be absent, so a call to one fails as an undefined attribute when it
// runs instead of dispatching to nothing. create_file needs no activity and
// stays either way.
func TestTestingModuleBindingsFollowTheWorker(t *testing.T) {
	t.Parallel()

	activityBacked := []string{"read_file", "read_file_content", "create_large_file"}
	logger := slogt.New(t)
	cfg := &TestingModuleConfig{RegisterMemoryFileSource: true}

	dict := NewTestingModuleWithConfig(nil, cfg).ToStarDict(nil, logger)
	for _, name := range activityBacked {
		if _, ok := dict[name]; ok {
			t.Errorf("%s is bound without a worker; it would fail at dispatch", name)
		}
	}
	if _, ok := dict["create_file"]; !ok {
		t.Error("create_file needs no activity and must stay bound without a worker")
	}
}

// The loaders register a module's file sources from FileSourceSpecs, so each
// configured source must be declared there and none may reach the process
// registry from the constructor, where a tenant build would leak it.
func TestTestingModuleDeclaresItsFileSources(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		cfg  *TestingModuleConfig
		want []string
	}{
		{name: "memory", cfg: &TestingModuleConfig{RegisterMemoryFileSource: true}, want: []string{"test_files", "test_files_pattern"}},
		{name: "disk", cfg: &TestingModuleConfig{RegisterDiskFileSource: true}, want: []string{"test_files_disk"}},
		{name: "none", cfg: &TestingModuleConfig{}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mod, ok := NewTestingModuleWithConfig(nil, tc.cfg).(interface{ FileSourceSpecs() []FileSourceSpec })
			if !ok {
				t.Fatal("testing module does not declare FileSourceSpecs")
			}
			var got []string
			for _, spec := range mod.FileSourceSpecs() {
				if spec.Source == nil {
					t.Errorf("file source %q has no source", spec.Name)
				}
				got = append(got, spec.Name)
				if getFileSource(spec.Name) != nil {
					t.Errorf("constructing the module registered %q in the process registry", spec.Name)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("FileSourceSpecs names = %v, want %v", got, tc.want)
			}
		})
	}
}
