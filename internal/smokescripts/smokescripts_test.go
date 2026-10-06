// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package smokescripts

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

// stubStore satisfies store.Store via the embedded nil interface; only the two
// script-read methods the overlay can delegate to are implemented, returning a
// sentinel so the test can tell a delegated call from an embedded hit.
type stubStore struct {
	store.Store
	latestName string
	getID      uuid.UUID
}

const sentinelName = "FROM-BASE-STORE"

func (s *stubStore) GetLatestVersionOfScript(_ context.Context, name string) (*scriptrt.Script, error) {
	s.latestName = name
	return &scriptrt.Script{Name: sentinelName}, nil
}

func (s *stubStore) GetScript(_ context.Context, id uuid.UUID) (*scriptrt.Script, error) {
	s.getID = id
	return &scriptrt.Script{Name: sentinelName}, nil
}

func TestID_DeterministicAndDistinct(t *testing.T) {
	first := ID("smoketest.star")
	second := ID("smoketest.star")
	if first != second {
		t.Error("ID is not deterministic for the same name")
	}
	if first == ID("other.star") {
		t.Error("ID collides across distinct names")
	}
	if first == uuid.Nil {
		t.Error("ID returned the nil UUID")
	}
}

func TestNewStore_ServesEmbeddedAndDelegates(t *testing.T) {
	const body = "def smoke():\n    return True\n"
	base := &stubStore{}
	s, err := newStore(base, []modules.RegisteredSmokeTestScripts{{
		ModuleName: "smokescripts_test",
		Files:      fstest.MapFS{"test_smoke.star": &fstest.MapFile{Data: []byte(body)}},
	}})
	if err != nil {
		t.Fatalf("newStore() error = %v", err)
	}
	ctx := context.Background()

	// Scripts are addressed by their module-scoped name.
	scoped := ScopedName("smokescripts_test", "test_smoke.star")

	// By name: served from embed, not delegated.
	got, err := s.GetLatestVersionOfScript(ctx, scoped)
	if err != nil {
		t.Fatalf("GetLatestVersionOfScript() error = %v", err)
	}
	if got.Contents != body {
		t.Errorf("Contents = %q, want embedded body", got.Contents)
	}
	if got.ID != ID(scoped) {
		t.Errorf("ID = %s, want %s", got.ID, ID(scoped))
	}
	if base.latestName != "" {
		t.Errorf("base store was consulted for an embedded name (%q); want served from embed", base.latestName)
	}

	// By ID: served from embed.
	gotByID, err := s.GetScript(ctx, ID(scoped))
	if err != nil {
		t.Fatalf("GetScript() error = %v", err)
	}
	if gotByID.Contents != body {
		t.Errorf("GetScript Contents = %q, want embedded body", gotByID.Contents)
	}
	if base.getID != uuid.Nil {
		t.Error("base store was consulted for an embedded ID; want served from embed")
	}

	// Unknown name/ID: delegated to the base store.
	delegated, err := s.GetLatestVersionOfScript(ctx, "not_a_smoke_script.star")
	if err != nil {
		t.Fatalf("GetLatestVersionOfScript(unknown) error = %v", err)
	}
	if delegated.Name != sentinelName {
		t.Errorf("unknown name was not delegated: got %q", delegated.Name)
	}
	if base.latestName != "not_a_smoke_script.star" {
		t.Errorf("base store latestName = %q, want the unknown name", base.latestName)
	}
	if _, err := s.GetScript(ctx, uuid.New()); err != nil {
		t.Fatalf("GetScript(unknown) error = %v", err)
	}
	if base.getID == uuid.Nil {
		t.Error("unknown ID was not delegated to base store")
	}
}

// TestNewStore_AllowsSameBasenameAcrossModules guards the module-scoping fix:
// two modules each registering a file named "smoketest.star" (as every module
// smoke test does) must not collide. Before scoping, NewStore keyed by basename
// and returned a duplicate-name error here, which failed Remediation Orchestrator at startup.
func TestNewStore_AllowsSameBasenameAcrossModules(t *testing.T) {
	s, err := newStore(&stubStore{}, []modules.RegisteredSmokeTestScripts{
		{ModuleName: "dup_mod_a", Files: fstest.MapFS{"smoketest.star": &fstest.MapFile{Data: []byte("def smoke():\n    return True\n")}}},
		{ModuleName: "dup_mod_b", Files: fstest.MapFS{"smoketest.star": &fstest.MapFile{Data: []byte("def smoke():\n    return False\n")}}},
	})
	if err != nil {
		t.Fatalf("newStore() with two modules sharing basename smoketest.star: %v", err)
	}
	ctx := context.Background()

	nameA := ScopedName("dup_mod_a", "smoketest.star")
	nameB := ScopedName("dup_mod_b", "smoketest.star")

	a, err := s.GetLatestVersionOfScript(ctx, nameA)
	if err != nil {
		t.Fatalf("resolve dup_mod_a script: %v", err)
	}
	b, err := s.GetLatestVersionOfScript(ctx, nameB)
	if err != nil {
		t.Fatalf("resolve dup_mod_b script: %v", err)
	}

	// Assert each is served from the overlay (its deterministic scoped ID), not
	// the base store's success sentinel: a miss would fall through to stubStore,
	// which returns a nil-ID sentinel, and this would catch it.
	if a.ID != ID(nameA) {
		t.Errorf("dup_mod_a served ID %s, want overlay ID %s (fell through to base store?)", a.ID, ID(nameA))
	}
	if b.ID != ID(nameB) {
		t.Errorf("dup_mod_b served ID %s, want overlay ID %s (fell through to base store?)", b.ID, ID(nameB))
	}
	if a.ID == b.ID {
		t.Errorf("scoped scripts share ID %s; module scoping did not disambiguate", a.ID)
	}
	if !strings.Contains(a.Contents, "True") || !strings.Contains(b.Contents, "False") {
		t.Errorf("scripts not served from overlay: a=%q b=%q", a.Contents, b.Contents)
	}
}

// TestIsReservedScriptName verifies the overlay reports its embedded scoped
// names as reserved (so the script-server rejects user uploads that would be
// shadowed) while leaving ordinary user names uploadable. ScopedName also joins
// with "." so the reserved name carries two periods and is already impossible to
// create under the one-period upload rule.
func TestIsReservedScriptName(t *testing.T) {
	s, err := newStore(&stubStore{}, []modules.RegisteredSmokeTestScripts{{
		ModuleName: "resv_mod",
		Files:      fstest.MapFS{"smoketest.star": &fstest.MapFile{Data: []byte("def smoke():\n    return True\n")}},
	}})
	if err != nil {
		t.Fatalf("newStore(): %v", err)
	}
	rc, ok := s.(interface{ IsReservedScriptName(string) bool })
	if !ok {
		t.Fatal("overlay store does not implement IsReservedScriptName")
	}

	reserved := ScopedName("resv_mod", "smoketest.star")
	if !rc.IsReservedScriptName(reserved) {
		t.Errorf("IsReservedScriptName(%q) = false, want reserved", reserved)
	}
	if strings.Count(reserved, ".") < 2 {
		t.Errorf("reserved name %q has fewer than two periods; user-uploadable under the one-period rule", reserved)
	}
	if rc.IsReservedScriptName("smoketest.star") {
		t.Error("bare user name smoketest.star must not be reserved")
	}
}

func TestNewStore_RejectsLoadStatements(t *testing.T) {
	_, err := newStore(&stubStore{}, []modules.RegisteredSmokeTestScripts{{
		ModuleName: "smokescripts_load_test",
		Files:      fstest.MapFS{"loady_smoke.star": &fstest.MapFile{Data: []byte("load(\"helper.star\", \"h\")\n\ndef smoke():\n    return h()\n")}},
	}})
	if err == nil {
		t.Fatal("newStore() error = nil, want rejection of a load()-using embedded script")
	}
	if !strings.Contains(err.Error(), "load") || !strings.Contains(err.Error(), "loady_smoke.star") {
		t.Errorf("error = %v, want it to name the offending script and load()", err)
	}
}
