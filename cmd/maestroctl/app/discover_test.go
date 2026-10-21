// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverMapsChangedFilesToTenants(t *testing.T) {
	root := writeTestRepository(t, map[string]string{
		"site-a": teleportDeployment("maestro-a"),
		"site-b": teleportDeployment("maestro-b"),
		"site-c": teleportDeployment("maestro-c"),
	}, "site-a/one", "site-a/two", "site-b/three", "site-c/four")
	const (
		one   = "deployments/site-a/tenants/one/maestro.yaml"
		two   = "deployments/site-a/tenants/two/maestro.yaml"
		three = "deployments/site-b/tenants/three/maestro.yaml"
	)
	tests := []struct {
		name    string
		changed []string
		base    string
		skip    []string
		want    []string
		skipped []string
	}{
		{name: "every tenant without changed files", want: []string{one, two, three}},
		{name: "tenant file", changed: []string{"deployments/site-a/tenants/two/scripts/example.star"}, want: []string{two}},
		{name: "deployment file", changed: []string{"deployments/site-a/deployment.yaml"}, want: []string{one, two}},
		{name: "repository manifest", changed: []string{"maestro-repository.yaml"}, want: []string{one, two, three}},
		{name: "unloaded shared script", changed: []string{"_shared/shared_value.star"}},
		{name: "unregistered template", changed: []string{"_templates/value.template.star"}},
		{name: "unread config", changed: []string{"_configs/value-default.config.star"}},
		{name: "registry without base", changed: []string{"template_registry.bzl"}, want: []string{one, two, three}},
		{
			name:    "registry with base",
			changed: []string{"template_registry.bzl"},
			base:    "TEMPLATE_NAMES = [\"value\"]\nVARIANTS_DEFAULT = [\"one\"]\nTEMPLATE_VARIANTS = {}\nVARIANT_SCRIPT_DIRS = {\"one\": \"deployments/site-a/tenants/one/scripts\"}\n",
			want:    []string{one},
		},
		{name: "unmatched deployment", changed: []string{"deployments/site-c/tenants/four/scripts/example.star"}},
		{name: "removed tenant", changed: []string{"deployments/site-a/tenants/gone/maestro.yaml"}},
		{name: "other file", changed: []string{"README.md", "ci/with-teleport-app.sh"}},
		{name: "tenant name prefix", changed: []string{"deployments/site-a/tenants/one-more/maestro.yaml"}},
		{name: "skipped deployment", skip: []string{"site-a"}, want: []string{three}, skipped: []string{one, two}},
		{name: "skipped tenant", skip: []string{"site-a/one"}, want: []string{two, three}, skipped: []string{one}},
		{name: "skipped tenant and deployment", skip: []string{"site-a/one", "site-b"}, want: []string{two}, skipped: []string{one, three}},
		{name: "skipped tenant the change reaches", changed: []string{"deployments/site-a/deployment.yaml"}, skip: []string{"site-a/one"}, want: []string{two}, skipped: []string{one}},
		{name: "skipped deployment the change does not reach", changed: []string{"deployments/site-a/tenants/two/scripts/example.star"}, skip: []string{"site-b"}, want: []string{two}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := []string{"scripts", "discover", "-repository", root, "-deployments", "deployments/site-[ab]/deployment.yaml"}
			if test.changed != nil {
				changedFiles := filepath.Join(t.TempDir(), "changed")
				if err := os.WriteFile(changedFiles, []byte(strings.Join(test.changed, "\x00")+"\x00"), 0o644); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-changed-files", changedFiles)
			}
			if test.base != "" {
				baseRegistry := filepath.Join(t.TempDir(), "base-registry")
				if err := os.WriteFile(baseRegistry, []byte(test.base), 0o644); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-base-registry", baseRegistry)
			}
			for _, entry := range test.skip {
				args = append(args, "-skip", entry)
			}
			var stdout, stderr bytes.Buffer
			if err := run(t.Context(), args, &stdout, &stderr); err != nil {
				t.Fatal(err)
			}
			want := ""
			if len(test.want) > 0 {
				want = strings.Join(test.want, "\n") + "\n"
			}
			if stdout.String() != want {
				t.Fatalf("discover output = %q, want %q", stdout.String(), want)
			}
			wantSkipped := ""
			for _, manifest := range test.skipped {
				wantSkipped += "skipping " + manifest + "\n"
			}
			if stderr.String() != wantSkipped {
				t.Fatalf("discover stderr = %q, want %q", stderr.String(), wantSkipped)
			}
		})
	}
}

func TestDiscoverRejectsSkipMatchingNothing(t *testing.T) {
	root := writeTestRepository(t, map[string]string{
		"site-a": teleportDeployment("maestro-a"),
		"site-c": teleportDeployment("maestro-c"),
	}, "site-a/one", "site-c/four")
	for _, entry := range []string{"site-c", "site-a/gone", "site-a/one/scripts"} {
		err := run(t.Context(), []string{"scripts", "discover", "-repository", root, "-deployments", "deployments/site-a/deployment.yaml", "-skip", entry}, &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "matched no deployment or tenant") {
			t.Fatalf("run(discover -skip %s) error = %v", entry, err)
		}
	}
}

func TestDiscoverRejectsDeploymentsMatchingNothing(t *testing.T) {
	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	err := run(t.Context(), []string{"scripts", "discover", "-repository", root, "-deployments", "deployments/typo/deployment.yaml"}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "matched no deployment.yaml") {
		t.Fatalf("run(discover) error = %v", err)
	}
}
