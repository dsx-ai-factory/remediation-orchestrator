// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestExtractLoadScriptNames(t *testing.T) {
	t.Run("no loads", func(t *testing.T) {
		got, err := ExtractLoadScriptNames("a.star", "x = 1\n")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected no deps, got %v", got)
		}
	})

	t.Run("dedupes and sorts deterministically", func(t *testing.T) {
		contents := strings.Join([]string{
			`load("b.star", "x")`,
			`load("a.star", "y")`,
			`load("b.star", "z")`,
			`load("c.star", "w")`,
			"",
		}, "\n")

		got, err := ExtractLoadScriptNames("root.star", contents)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"a.star", "b.star", "c.star"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("ignores nested loads (only top-level statements)", func(t *testing.T) {
		contents := strings.Join([]string{
			`def f():`,
			`    load("ignored.star", "x")`,
			`load("used.star", "y")`,
			"",
		}, "\n")

		got, err := ExtractLoadScriptNames("root.star", contents)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"used.star"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("rejects invalid script names", func(t *testing.T) {
		contents := `load("../bad.star", "x")` + "\n"
		_, err := ExtractLoadScriptNames("root.star", contents)
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
		if !errors.Is(err, ErrInvalidLoadScriptName) {
			t.Fatalf("expected ErrInvalidLoadScriptName, got %v", err)
		}
	})
}

func TestValidateLoadScriptName(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		if err := validateLoadScriptName("tool.star"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	cases := []struct {
		name       string
		scriptName string
		wantSubstr string
	}{
		{name: "empty", scriptName: "", wantSubstr: "non-empty"},
		{name: "missing extension", scriptName: "tool", wantSubstr: ".star"},
		{name: "wrong extension", scriptName: "tool.txt", wantSubstr: ".star"},
		{name: "contains slash", scriptName: "dir/tool.star", wantSubstr: "path separators"},
		{name: "contains backslash", scriptName: `dir\tool.star`, wantSubstr: "path separators"},
		{name: "contains dotdot", scriptName: "tool..star", wantSubstr: "exactly one period"},
		{name: "multiple periods", scriptName: "a.b.star", wantSubstr: "exactly one period"},
		// validateLoadScriptName checks path separators before the period count, so this hits that error first.
		{name: "contains dotdot path", scriptName: "../tool.star", wantSubstr: "path separators"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateLoadScriptName(tc.scriptName)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantSubstr, err)
			}
		})
	}
}

func TestResolveLoadDependencyScriptsSkipsAlreadyResolvedDeps(t *testing.T) {
	root := &Script{ID: uuid.New(), Name: "a.star"}
	b := &Script{ID: uuid.New(), Name: "b.star"}
	c := &Script{ID: uuid.New(), Name: "c.star"}
	d := &Script{ID: uuid.New(), Name: "d.star"}
	e := &Script{ID: uuid.New(), Name: "e.star"}

	resolver := &countingLoadDependencyResolver{
		scriptsByID: map[uuid.UUID]*Script{
			b.ID: b,
			c.ID: c,
			d.ID: d,
			e.ID: e,
		},
		depsByID: map[uuid.UUID][]DependencyEdge{
			root.ID: {
				{Name: b.Name, DependencyScriptID: b.ID},
				{Name: c.Name, DependencyScriptID: c.ID},
			},
			b.ID: {{Name: d.Name, DependencyScriptID: d.ID}},
			c.ID: {{Name: d.Name, DependencyScriptID: d.ID}},
			d.ID: {{Name: e.Name, DependencyScriptID: e.ID}},
			e.ID: nil,
		},
		dependencyCalls: make(map[uuid.UUID]int),
	}

	got, err := ResolveLoadDependencyScripts(context.Background(), resolver, root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, script := range []*Script{b, c, d, e} {
		if got[script.Name] != script {
			t.Fatalf("expected dependency %q to resolve to its script", script.Name)
		}
		if resolver.dependencyCalls[script.ID] != 1 {
			t.Fatalf("expected dependency names for %q to be fetched once, got %d", script.Name, resolver.dependencyCalls[script.ID])
		}
	}
}

type countingLoadDependencyResolver struct {
	scriptsByID     map[uuid.UUID]*Script
	depsByID        map[uuid.UUID][]DependencyEdge
	dependencyCalls map[uuid.UUID]int
}

func (r *countingLoadDependencyResolver) GetScriptDependencies(_ context.Context, scriptID uuid.UUID) ([]DependencyEdge, error) {
	r.dependencyCalls[scriptID]++
	return r.depsByID[scriptID], nil
}

func (r *countingLoadDependencyResolver) GetScript(_ context.Context, id uuid.UUID) (*Script, error) {
	script, ok := r.scriptsByID[id]
	if !ok {
		return nil, errors.New("missing script")
	}
	return script, nil
}
