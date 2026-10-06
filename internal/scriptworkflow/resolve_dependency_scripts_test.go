// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/mockstore"
)

func TestResolveDependencyScripts_TransitiveClosure(t *testing.T) {
	ctx := context.Background()
	st := mockstore.NewMockStore(mockstore.MockStoreData{})

	root, err := st.AddNewScript(ctx, "root.star", "load(\"b.star\", \"B\")\n", "test-user")
	if err != nil {
		t.Fatalf("failed to add root: %v", err)
	}
	b, err := st.AddNewScript(ctx, "b.star", "load(\"c.star\", \"C\")\n", "test-user")
	if err != nil {
		t.Fatalf("failed to add b: %v", err)
	}
	c, err := st.AddNewScript(ctx, "c.star", "C = 1\n", "test-user")
	if err != nil {
		t.Fatalf("failed to add c: %v", err)
	}

	err = st.InsertScriptDependencies(ctx, root.ID,
		[]scriptrt.DependencyEdge{{Name: "b.star", DependencyScriptID: b.ID}}, "test-user")
	if err != nil {
		t.Fatalf("failed to insert deps for root: %v", err)
	}
	err = st.InsertScriptDependencies(ctx, b.ID,
		[]scriptrt.DependencyEdge{{Name: "c.star", DependencyScriptID: c.ID}}, "test-user")
	if err != nil {
		t.Fatalf("failed to insert deps for b: %v", err)
	}

	swa := &scriptWorkflowActivities{store: st}
	res, err := swa.resolveDependencyScripts(ctx, resolveDependencyScriptsArgs{RootScriptID: root.ID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res == nil {
		t.Fatalf("nil result")
	}
	if res.DependencyScripts == nil {
		t.Fatalf("nil dependency scripts map")
	}

	if _, ok := res.DependencyScripts["root.star"]; ok {
		t.Fatalf("root.star should not be in dependency set")
	}
	gotB, ok := res.DependencyScripts["b.star"]
	if !ok || gotB == nil {
		t.Fatalf("expected b.star dependency script")
	}
	gotC, ok := res.DependencyScripts["c.star"]
	if !ok || gotC == nil {
		t.Fatalf("expected c.star dependency script")
	}
	if gotB.ID != b.ID {
		t.Fatalf("b.star id mismatch: got %s, want %s", gotB.ID, b.ID)
	}
	if gotC.ID != c.ID {
		t.Fatalf("c.star id mismatch: got %s, want %s", gotC.ID, c.ID)
	}

	if len(res.Resolutions) != 2 {
		t.Fatalf("expected 2 dependency resolutions, got %v", res.Resolutions)
	}
	resolvedIDs := make(map[string]uuid.UUID, len(res.Resolutions))
	for _, resolution := range res.Resolutions {
		if resolution.Resolution != scriptrt.DependencyResolutionPinned {
			t.Fatalf("expected pinned resolution, got %v", resolution)
		}
		resolvedIDs[resolution.DependentScriptName+"->"+resolution.DependencyName] = resolution.DependencyScriptID
	}
	if resolvedIDs["root.star->b.star"] != b.ID {
		t.Fatalf("root.star->b.star id mismatch: got %s, want %s", resolvedIDs["root.star->b.star"], b.ID)
	}
	if resolvedIDs["b.star->c.star"] != c.ID {
		t.Fatalf("b.star->c.star id mismatch: got %s, want %s", resolvedIDs["b.star->c.star"], c.ID)
	}
}

func TestResolveDependencyScripts_MissingDependencyErrors(t *testing.T) {
	ctx := context.Background()
	root := &scriptrt.Script{
		ID:   uuid.New(),
		Name: "root.star",
	}
	missingID := uuid.New()
	resolver := fakeLoadDependencyResolver{
		deps: map[uuid.UUID][]scriptrt.DependencyEdge{
			root.ID: {{Name: "missing.star", DependencyScriptID: missingID}},
		},
		scripts: map[uuid.UUID]*scriptrt.Script{},
	}

	_, err := scriptrt.ResolveLoadDependencyScripts(ctx, resolver, root)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "failed to get pinned version") {
		t.Fatalf("expected pinned-fetch error, got %v", err)
	}
	if !strings.Contains(err.Error(), "missing.star") {
		t.Fatalf("expected error to mention missing.star, got %v", err)
	}
}

type fakeLoadDependencyResolver struct {
	deps    map[uuid.UUID][]scriptrt.DependencyEdge
	scripts map[uuid.UUID]*scriptrt.Script
}

func (f fakeLoadDependencyResolver) GetScriptDependencies(ctx context.Context, scriptID uuid.UUID) ([]scriptrt.DependencyEdge, error) {
	return f.deps[scriptID], nil
}

func (f fakeLoadDependencyResolver) GetScript(ctx context.Context, id uuid.UUID) (*scriptrt.Script, error) {
	script, ok := f.scripts[id]
	if !ok {
		return nil, store.ErrRowNotFound
	}
	return script, nil
}

func TestResolveDependencyScripts_DetectsCycle(t *testing.T) {
	ctx := context.Background()
	st := mockstore.NewMockStore(mockstore.MockStoreData{})

	root, err := st.AddNewScript(ctx, "a.star", "load(\"b.star\", \"B\")\n", "test-user")
	if err != nil {
		t.Fatalf("failed to add a: %v", err)
	}
	b, err := st.AddNewScript(ctx, "b.star", "load(\"a.star\", \"A\")\n", "test-user")
	if err != nil {
		t.Fatalf("failed to add b: %v", err)
	}

	err = st.InsertScriptDependencies(ctx, root.ID,
		[]scriptrt.DependencyEdge{{Name: "b.star", DependencyScriptID: b.ID}}, "test-user")
	if err != nil {
		t.Fatalf("failed to insert deps for a: %v", err)
	}
	err = st.InsertScriptDependencies(ctx, b.ID,
		[]scriptrt.DependencyEdge{{Name: "a.star", DependencyScriptID: root.ID}}, "test-user")
	if err != nil {
		t.Fatalf("failed to insert deps for b: %v", err)
	}

	swa := &scriptWorkflowActivities{store: st}
	_, err = swa.resolveDependencyScripts(ctx, resolveDependencyScriptsArgs{RootScriptID: root.ID})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "circular dependency detected") {
		t.Fatalf("expected cycle error, got %v", err)
	}
}

func TestResolveDependencyScripts_SelfDependencyErrors(t *testing.T) {
	ctx := context.Background()
	st := mockstore.NewMockStore(mockstore.MockStoreData{})

	root, err := st.AddNewScript(ctx, "a.star", "load(\"a.star\", \"A\")\n", "test-user")
	if err != nil {
		t.Fatalf("failed to add a: %v", err)
	}
	err = st.InsertScriptDependencies(ctx, root.ID,
		[]scriptrt.DependencyEdge{{Name: "a.star", DependencyScriptID: root.ID}}, "test-user")
	if err != nil {
		t.Fatalf("failed to insert deps for a: %v", err)
	}

	swa := &scriptWorkflowActivities{store: st}
	_, err = swa.resolveDependencyScripts(ctx, resolveDependencyScriptsArgs{RootScriptID: root.ID})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "cannot load itself") {
		t.Fatalf("expected self-dep error, got %v", err)
	}
}
