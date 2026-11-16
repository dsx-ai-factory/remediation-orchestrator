// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const registryTenant = "00000000-0000-0000-0000-000000000001"

type registryFixture struct {
	pool *pgxpool.Pool
	ctx  context.Context
}

func newRegistryFixture(t *testing.T) *registryFixture {
	t.Helper()
	return &registryFixture{
		pool: dbtest.NewMaestroTestDB(t),
		ctx:  tenantcontext.WithTenantUUIDInContext(t.Context(), registryTenant),
	}
}

// script stores a script version, the row a tick's spec is recorded under
func (f *registryFixture) script(t *testing.T, name string) uuid.UUID {
	t.Helper()
	rows, err := f.pool.Query(f.ctx, `
		INSERT INTO scripts (tenant_uuid, name, contents) VALUES (@tenant_uuid, @name, @contents) RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": registryTenant, "name": name, "contents": "# " + uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	id, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// tick is one live tick's registration of a spec whose one knob is knob
func tick(t *testing.T, scriptID uuid.UUID, scope PipelineScope, name, knob string) RegisterPipelineArgs {
	t.Helper()
	encoded, err := EncodeSpec(map[string]any{"name": name, "knob": knob})
	if err != nil {
		t.Fatal(err)
	}
	return RegisterPipelineArgs{
		Scope: scope, ScriptID: scriptID, Name: name, RunSelectionTag: "tag-" + name,
		Spec: encoded,
	}
}

type registeredRow struct {
	Name      string    `db:"name"`
	Tag       string    `db:"run_selection_tag"`
	UpdatedAt time.Time `db:"updated_at"`
}

func (f *registryFixture) pipeline(t *testing.T, scope PipelineScope) registeredRow {
	t.Helper()
	rows, err := f.pool.Query(f.ctx, `
		SELECT name, run_selection_tag, updated_at FROM screentest_pipelines
		WHERE tenant_uuid = @tenant_uuid AND script_name = @script_name AND entrypoint_name = @entrypoint_name`,
		pgx.NamedArgs{"tenant_uuid": registryTenant, "script_name": scope.ScriptName, "entrypoint_name": scope.EntrypointName})
	if err != nil {
		t.Fatal(err)
	}
	row, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[registeredRow])
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// specKnobs reads every recorded spec as script_id:knob
func (f *registryFixture) specKnobs(t *testing.T) []string {
	t.Helper()
	rows, err := f.pool.Query(f.ctx, `
		SELECT script_id::text || ':' || (spec ->> 'knob') FROM screentest_pipeline_specs
		WHERE tenant_uuid = @tenant_uuid ORDER BY 1`,
		pgx.NamedArgs{"tenant_uuid": registryTenant})
	if err != nil {
		t.Fatal(err)
	}
	knobs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return knobs
}

func (f *registryFixture) register(t *testing.T, args RegisterPipelineArgs) {
	t.Helper()
	if err := RegisterPipeline(f.ctx, f.pool, args); err != nil {
		t.Fatal(err)
	}
}

var registryScope = PipelineScope{ScriptName: "a.star", EntrypointName: "run"}

func TestRegisterPipelineFirstTickRecordsBothRows(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	script := f.script(t, registryScope.ScriptName)
	f.register(t, tick(t, script, registryScope, "nightly", "weekday"))
	if got := f.pipeline(t, registryScope); got.Name != "nightly" || got.Tag != "tag-nightly" {
		t.Fatalf("pipeline = %+v, want nightly tagged tag-nightly", got)
	}
	if knobs := f.specKnobs(t); !slices.Equal(knobs, []string{script.String() + ":weekday"}) {
		t.Fatalf("specs = %v, want the one spec under the running script", knobs)
	}
}

// every tick registers, so an unchanged one must write nothing
func TestRegisterPipelineUnchangedRetickIsANoOp(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	script := f.script(t, registryScope.ScriptName)
	args := tick(t, script, registryScope, "nightly", "weekday")
	f.register(t, args)
	before, knobsBefore := f.pipeline(t, registryScope), f.specKnobs(t)
	f.register(t, args)
	after, knobsAfter := f.pipeline(t, registryScope), f.specKnobs(t)
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("updated_at moved from %v to %v on an unchanged tick", before.UpdatedAt, after.UpdatedAt)
	}
	if !slices.Equal(knobsBefore, knobsAfter) {
		t.Errorf("specs changed on an unchanged tick: %v, then %v", knobsBefore, knobsAfter)
	}
}

// a changed spec is a new spec row, under the same script version or a new one
func TestRegisterPipelineRecordsEachSpecItTicksWith(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	first := f.script(t, registryScope.ScriptName)
	second := f.script(t, registryScope.ScriptName)
	f.register(t, tick(t, first, registryScope, "nightly", "weekday"))
	f.register(t, tick(t, first, registryScope, "nightly", "weekend"))
	f.register(t, tick(t, second, registryScope, "nightly", "weekday"))
	want := []string{first.String() + ":weekday", first.String() + ":weekend", second.String() + ":weekday"}
	slices.Sort(want)
	if knobs := f.specKnobs(t); !slices.Equal(knobs, want) {
		t.Fatalf("specs = %v, want %v", knobs, want)
	}
}

// renaming or retagging a pipeline updates its one row
func TestRegisterPipelineUpdatesARenamedPipeline(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	script := f.script(t, registryScope.ScriptName)
	f.register(t, tick(t, script, registryScope, "nightly", "x"))
	before := f.pipeline(t, registryScope)
	f.register(t, tick(t, script, registryScope, "daily", "x"))
	if got := f.pipeline(t, registryScope); got.Name != "daily" || got.Tag != "tag-daily" || !got.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("pipeline = %+v, want it renamed daily with updated_at moved past %v", got, before.UpdatedAt)
	}
}

// a pipeline re-registering the tag it already holds is not a collision
func TestRegisterPipelineKeepsItsOwnTag(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	script := f.script(t, registryScope.ScriptName)
	f.register(t, tick(t, script, registryScope, "nightly", "x"))
	renamed := tick(t, script, registryScope, "daily", "x")
	renamed.RunSelectionTag = "tag-nightly"
	f.register(t, renamed)
	if got := f.pipeline(t, registryScope); got.Name != "daily" || got.Tag != "tag-nightly" {
		t.Fatalf("pipeline = %+v, want daily still tagged tag-nightly", got)
	}
}

// evidence reads select by the tag alone, so a second pipeline holding it
// would read the first one's runs as its own
func TestRegisterPipelineRefusesATagAnotherPipelineHolds(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	holder := PipelineScope{ScriptName: "b.star", EntrypointName: "main"}
	f.register(t, tick(t, f.script(t, holder.ScriptName), holder, "nightly", "x"))
	claimant := tick(t, f.script(t, registryScope.ScriptName), registryScope, "daily", "x")
	claimant.RunSelectionTag = "tag-nightly"
	err := RegisterPipeline(f.ctx, f.pool, claimant)
	var taken *RunSelectionTagTakenError
	if !errors.As(err, &taken) {
		t.Fatalf("error = %v, want RunSelectionTagTakenError", err)
	}
	want := `pipeline a.star/run: run selection tag "tag-nightly" is already registered by b.star/main; give each pipeline its own`
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if knobs := f.specKnobs(t); len(knobs) != 1 {
		t.Errorf("specs = %v, want only the holder's", knobs)
	}

	// the activity fails the tick at once: retrying cannot free the tag
	_, err = NewActivities(f.pool, nil, nil).RegisterPipeline(f.ctx, claimant)
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() || !strings.Contains(err.Error(), "already registered by b.star/main") {
		t.Errorf("activity error = %v, want a non-retryable refusal naming the holder", err)
	}
}

func TestRegisterPipelineRefusesANameAnotherPipelineHolds(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	holder := PipelineScope{ScriptName: "b.star", EntrypointName: "main"}
	f.register(t, tick(t, f.script(t, holder.ScriptName), holder, "nightly", "x"))
	err := RegisterPipeline(f.ctx, f.pool, tick(t, f.script(t, registryScope.ScriptName), registryScope, "nightly", "x"))
	var taken *PipelineNameTakenError
	if !errors.As(err, &taken) {
		t.Fatalf("error = %v, want PipelineNameTakenError", err)
	}
	want := `pipeline a.star/run: pipeline name "nightly" is already registered by b.star/main; rename one`
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if knobs := f.specKnobs(t); len(knobs) != 1 {
		t.Errorf("specs = %v, want only the holder's", knobs)
	}

	// the activity fails the tick at once: retrying cannot free the name
	_, err = NewActivities(f.pool, nil, nil).RegisterPipeline(f.ctx, tick(t, f.script(t, registryScope.ScriptName), registryScope, "nightly", "x"))
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() || !strings.Contains(err.Error(), "already registered by b.star/main") {
		t.Errorf("activity error = %v, want a non-retryable refusal naming the holder", err)
	}
}

// a database fault fails the registration, and with it the tick
func TestRegisterPipelineFailsOnADatabaseFault(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	unstored := uuid.New()
	err := RegisterPipeline(f.ctx, f.pool, tick(t, unstored, registryScope, "nightly", "x"))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Fatalf("error = %v, want the spec row's script foreign key refused", err)
	}
	// one transaction: the pipeline row went with the spec row
	rows, err := f.pool.Query(f.ctx, `SELECT count(*) FROM screentest_pipelines WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": registryTenant})
	if err != nil {
		t.Fatal(err)
	}
	pipelines, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		t.Fatal(err)
	}
	if pipelines != 0 {
		t.Errorf("pipelines = %d, want the failed registration rolled back whole", pipelines)
	}
}

// the schema itself refuses a second pipeline by one name, whatever writes it
func TestPipelineNameIndexRefusesASecondPipeline(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	insert := func(script string) error {
		_, err := f.pool.Exec(f.ctx, `
			INSERT INTO screentest_pipelines (tenant_uuid, script_name, entrypoint_name, name, run_selection_tag)
			VALUES (@tenant_uuid, @script_name, 'run', 'nightly', @script_name)`,
			pgx.NamedArgs{"tenant_uuid": registryTenant, "script_name": script})
		return err
	}
	if err := insert("a.star"); err != nil {
		t.Fatal(err)
	}
	var pgErr *pgconn.PgError
	if err := insert("b.star"); !errors.As(err, &pgErr) || pgErr.ConstraintName != "uq_screentest_pipelines_name" {
		t.Fatalf("error = %v, want uq_screentest_pipelines_name to refuse it", err)
	}
}

// the schema itself refuses a second pipeline by one tag, whatever writes it
func TestPipelineTagIndexRefusesASecondPipeline(t *testing.T) {
	t.Parallel()
	f := newRegistryFixture(t)
	insert := func(script string) error {
		_, err := f.pool.Exec(f.ctx, `
			INSERT INTO screentest_pipelines (tenant_uuid, script_name, entrypoint_name, name, run_selection_tag)
			VALUES (@tenant_uuid, @script_name, 'run', @script_name, 'nightly')`,
			pgx.NamedArgs{"tenant_uuid": registryTenant, "script_name": script})
		return err
	}
	if err := insert("a.star"); err != nil {
		t.Fatal(err)
	}
	var pgErr *pgconn.PgError
	if err := insert("b.star"); !errors.As(err, &pgErr) || pgErr.ConstraintName != "uq_screentest_pipelines_run_selection_tag" {
		t.Fatalf("error = %v, want uq_screentest_pipelines_run_selection_tag to refuse it", err)
	}
}
