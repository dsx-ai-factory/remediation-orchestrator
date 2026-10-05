// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package signalstore

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/pgxutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func createSignal(t *testing.T, c *PGClient, ctx context.Context, kind, workflowID, runID string) string {
	t.Helper()
	id, err := c.Create(ctx, kind, workflowID, runID, map[string]any{"key": workflowID})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func assertSignalIDs(t *testing.T, got []Signal, want ...string) {
	t.Helper()
	gotIDs := make([]string, 0, len(got))
	for _, signal := range got {
		gotIDs = append(gotIDs, signal.ID.String())
	}
	slices.Sort(gotIDs)
	slices.Sort(want)
	if !slices.Equal(gotIDs, want) {
		t.Fatalf("signal IDs = %v, want %v", gotIDs, want)
	}
}

func TestPGClientTenantScopedReads(t *testing.T) {
	c := New(dbtest.NewMaestroTestDB(t))
	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())
	ctxDefault := t.Context()

	idA1 := createSignal(t, c, ctxA, "shared_kind", "workflow-a", "run-a")
	idA2 := createSignal(t, c, ctxA, "shared_kind", "workflow-a-attempted", "run-a-attempted")
	idB := createSignal(t, c, ctxB, "tenant_b_kind", "workflow-b", "run-b")
	idDefault := createSignal(t, c, ctxDefault, "default_kind", "workflow-default", "run-default")

	if err := c.Mark(ctxA, idA2); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		ctx  context.Context
		want int
	}{
		{name: "tenant A", ctx: ctxA, want: 2},
		{name: "tenant B", ctx: ctxB, want: 1},
		{name: "default tenant", ctx: ctxDefault, want: 1},
	} {
		t.Run(tc.name+" Count", func(t *testing.T) {
			got, err := c.Count(tc.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("Count() = %d, want %d", got, tc.want)
			}
		})
	}

	signalsA, err := c.Get(ctxA, WithKind("shared_kind"))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signalsA, idA1, idA2)
	for _, signal := range signalsA {
		if signal.TenantUUID != tenantA {
			t.Fatalf("signal tenant_uuid = %s, want %s", signal.TenantUUID, tenantA)
		}
	}

	signalsB, err := c.Get(ctxB, WithName(idA1))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signalsB)

	signalsAByName, err := c.Get(ctxA, WithName(idA1))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signalsAByName, idA1)

	signalsAByWorkflow, err := c.Get(ctxA, WithWorkflowIDFilter(pgxutil.MatchAnyExact("workflow-a")), WithRunID("run-a"))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signalsAByWorkflow, idA1)

	signalsBAttemptLimit, err := c.Get(ctxB, WithKind("tenant_b_kind"), WithAttemptLimit(1))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signalsBAttemptLimit, idB)

	signalsAAttemptLimit, err := c.Get(ctxA, WithKind("shared_kind"), WithAttemptLimit(1))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signalsAAttemptLimit, idA1)

	signalsDefault, err := c.Get(ctxDefault, WithKind("default_kind"))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signalsDefault, idDefault)

	kinds, err := c.Kinds(ctxA)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(kinds, []string{"shared_kind"}) {
		t.Fatalf("Kinds() = %v, want [shared_kind]", kinds)
	}
}

func TestPGClientCreateWritesTenantUUID(t *testing.T) {
	c := New(dbtest.NewMaestroTestDB(t))
	tenantA := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())

	id := createSignal(t, c, ctxA, "kind", "workflow", "run")
	parsedID, err := uuid.Parse(id)
	if err != nil {
		t.Fatal(err)
	}

	var got uuid.UUID
	if scanErr := c.pool.QueryRow(t.Context(), "SELECT tenant_uuid FROM workflow_signals WHERE id = $1", parsedID).Scan(&got); scanErr != nil {
		t.Fatal(scanErr)
	}
	if got != tenantA {
		t.Fatalf("tenant_uuid = %s, want %s", got, tenantA)
	}

	defaultID := createSignal(t, c, t.Context(), "kind", "workflow-default", "run-default")
	parsedDefaultID, err := uuid.Parse(defaultID)
	if err != nil {
		t.Fatal(err)
	}
	if scanErr := c.pool.QueryRow(t.Context(), "SELECT tenant_uuid FROM workflow_signals WHERE id = $1", parsedDefaultID).Scan(&got); scanErr != nil {
		t.Fatal(scanErr)
	}
	if got != tenant.DefaultTenantUUID {
		t.Fatalf("default tenant_uuid = %s, want %s", got, tenant.DefaultTenantUUID)
	}
}

func TestPGClientCreateNamedIsIdempotentAndTenantScoped(t *testing.T) {
	c := New(dbtest.NewMaestroTestDB(t))
	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())
	name := uuid.NewString()
	metadata := map[string]any{"key": "value"}

	for range 2 {
		got, err := c.CreateNamed(ctxA, name, "kind", "workflow", "run", metadata)
		if err != nil {
			t.Fatalf("CreateNamed() error = %v", err)
		}
		if got != name {
			t.Fatalf("CreateNamed() = %q, want %q", got, name)
		}
	}
	count, err := c.Count(ctxA, WithName(name))
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("named row count = %d, want 1", count)
	}
	if _, err := c.CreateNamed(ctxA, name, "different-kind", "workflow", "run", metadata); err == nil {
		t.Fatal("CreateNamed() accepted conflicting registration data")
	}
	if _, err := c.CreateNamed(ctxB, name, "kind", "workflow", "run", metadata); err == nil {
		t.Fatal("CreateNamed() accepted an ID owned by another tenant")
	}
}

func TestPGClientBoundedReadsAreStable(t *testing.T) {
	c := New(dbtest.NewMaestroTestDB(t))
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.NewString())
	first := createSignal(t, c, ctx, "kind", "workflow-1", "run-1")
	second := createSignal(t, c, ctx, "kind", "workflow-2", "run-2")
	third := createSignal(t, c, ctx, "kind", "workflow-3", "run-3")
	for i, id := range []string{first, second, third} {
		if _, err := c.pool.Exec(ctx,
			"UPDATE workflow_signals SET created_at = @created_at WHERE id = @id",
			pgx.NamedArgs{
				"created_at": time.Date(2026, time.August, 24, 12, i, 0, 0, time.UTC),
				"id":         uuid.MustParse(id),
			},
		); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := c.Get(ctx, WithKind("kind"), Paginated(1, 2))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID.String() != first || rows[1].ID.String() != second {
		t.Fatalf("first page = %+v, want %s then %s", rows, first, second)
	}
	rows, err = c.Get(ctx, WithKind("kind"), Paginated(2, 2))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID.String() != third {
		t.Fatalf("second page = %+v, want %s", rows, third)
	}
}

func TestPGClientTenantScopedMutations(t *testing.T) {
	c := New(dbtest.NewMaestroTestDB(t))
	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())

	idB := createSignal(t, c, ctxB, "kind", "workflow-b", "run-b")

	if err := c.Mark(ctxA, idB); err != nil {
		t.Fatal(err)
	}
	signals, err := c.Get(ctxB, WithName(idB))
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 || signals[0].Attempts != 0 {
		t.Fatalf("tenant A Mark changed tenant B signal: %+v", signals)
	}

	if markErr := c.Mark(ctxB, idB); markErr != nil {
		t.Fatal(markErr)
	}
	signals, err = c.Get(ctxB, WithName(idB))
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 || signals[0].Attempts != 1 {
		t.Fatalf("tenant B Mark attempts = %+v, want one attempt", signals)
	}

	if resetErr := c.Reset(ctxA, idB); resetErr != nil {
		t.Fatal(resetErr)
	}
	signals, err = c.Get(ctxB, WithName(idB))
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 || signals[0].Attempts != 1 {
		t.Fatalf("tenant A Reset changed tenant B signal: %+v", signals)
	}

	if resetErr := c.Reset(ctxB, idB); resetErr != nil {
		t.Fatal(resetErr)
	}
	signals, err = c.Get(ctxB, WithName(idB))
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 || signals[0].Attempts != 0 {
		t.Fatalf("tenant B Reset attempts = %+v, want zero attempts", signals)
	}

	if removeErr := c.Remove(ctxA, idB); removeErr != nil {
		t.Fatal(removeErr)
	}
	signals, err = c.Get(ctxB, WithName(idB))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signals, idB)

	if removeErr := c.Remove(ctxB, idB); removeErr != nil {
		t.Fatal(removeErr)
	}
	signals, err = c.Get(ctxB, WithName(idB))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, signals)
}

func TestPGClientRemoveManyIsIdempotentAndTenantScoped(t *testing.T) {
	c := New(dbtest.NewMaestroTestDB(t))
	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())
	idA1 := createSignal(t, c, ctxA, "kind", "workflow-a1", "run-a1")
	idA2 := createSignal(t, c, ctxA, "kind", "workflow-a2", "run-a2")
	idB := createSignal(t, c, ctxB, "kind", "workflow-b", "run-b")

	for range 2 {
		if err := c.RemoveMany(ctxA, []string{idA1, idA2, idB}); err != nil {
			t.Fatal(err)
		}
	}
	rowsA, err := c.Get(ctxA, WithKind("kind"))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, rowsA)
	rowsB, err := c.Get(ctxB, WithKind("kind"))
	if err != nil {
		t.Fatal(err)
	}
	assertSignalIDs(t, rowsB, idB)
}
