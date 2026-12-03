// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func TestAgenticWorkflowsEnabledNeedsBothFlags(t *testing.T) {
	for _, tc := range []struct{ cdc, agentic, want bool }{
		{false, false, false}, {true, false, false}, {false, true, false}, {true, true, true},
	} {
		mod := &Service{cfg: &ModuleConfig{CDCEnabled: tc.cdc, CDCAgenticWorkflowsEnabled: tc.agentic}}
		if got := mod.AgenticWorkflowsEnabled(); got != tc.want {
			t.Errorf("cdc_enabled=%v cdc_agentic_workflows_enabled=%v: AgenticWorkflowsEnabled = %v, want %v", tc.cdc, tc.agentic, got, tc.want)
		}
	}
	if (&Service{}).AgenticWorkflowsEnabled() {
		t.Error("a Service without config must not enable scripting")
	}
}

func TestStarDictExposesTheNineFunctionsOnceRegistered(t *testing.T) {
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAgenticWorkflowsEnabled: true}}
	if n := len(mod.StarDict()); n != 0 {
		t.Fatalf("without registered activities the dict must be empty, got %d entries", n)
	}
	mod.script = &cdcScriptFns{}
	d := mod.StarDict()
	want := []string{"cdc_status", "cdc_slot", "cdc_publication_diff", "cdc_freshness", "cdc_parity", "cdc_credential_status", "cdc_compaction_status", "cdc_prepare_source", "cdc_start", "cdc_resume", "cdc_stop", "cdc_repair", "cdc_drop_slot_remnant", "cdc_ensure_raw_table"}
	for _, name := range want {
		if _, ok := d[name]; !ok {
			t.Errorf("missing function %s", name)
		}
	}
	if len(d) != len(want) {
		t.Errorf("dict has %d functions, want %d", len(d), len(want))
	}
}

type fakeDescriber struct {
	statuses map[string]enumspb.WorkflowExecutionStatus
	errs     map[string]error
	pending  map[string][]*workflowpb.PendingActivityInfo
}

func (f fakeDescriber) DescribeWorkflowExecution(_ context.Context, id, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	if err, ok := f.errs[id]; ok {
		return nil, err
	}
	st, ok := f.statuses[id]
	if !ok {
		return nil, serviceerror.NewNotFound("no such workflow")
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: st}, PendingActivities: f.pending[id]}, nil
}

func withMemStore(t *testing.T) *memStore {
	t.Helper()
	ms := newMemStore()
	prev := openStateStore
	openStateStore = func(context.Context, *ModuleConfig) (cdcStore, error) { return ms, nil }
	t.Cleanup(func() { openStateStore = prev })
	return ms
}

func TestStatusSnapshotReportsWorkflowsManifestAndRecord(t *testing.T) {
	ms := withMemStore(t)
	ctx := context.Background()
	if err := writeManifest(ctx, ms, &cdcManifest{RunID: "run-1", ConsistentLSN: "0/10", SeedComplete: true, Epoch: 2}); err != nil {
		t.Fatal(err)
	}
	if err := writeStoppedRun(ctx, ms, &cdcStoppedRun{RunID: "run-0", Epoch: 1, SlotName: "slot", StoppedAt: "t0"}); err != nil {
		t.Fatal(err)
	}
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAllTables: true, CDCRepairEnabled: true, CDCAgenticWorkflowsEnabled: true, CDCSlotName: "slot", CDCPublicationName: "pub"}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle), logger: slog.Default()}
	fd := fakeDescriber{
		statuses: map[string]enumspb.WorkflowExecutionStatus{cdcManagerWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, cdcApplierWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED},
		errs:     map[string]error{cdcStagerWorkflowID: errors.New("temporal unavailable")},
	}
	snap, err := mod.statusSnapshot(ctx, fd)
	if err != nil {
		t.Fatalf("statusSnapshot: %v", err)
	}
	want := map[string]string{cdcManagerWorkflowID: "Running", cdcApplierWorkflowID: "Completed", cdcStagerWorkflowID: "Unknown(temporal unavailable)", cdcPrepareSourceWorkflowID: "NotFound", cdcCleanSourceWorkflowID: "NotFound"}
	for label, st := range want {
		if snap.Workflows[label] != st {
			t.Errorf("%s = %q, want %q", label, snap.Workflows[label], st)
		}
		if snap.WorkflowIDs[label] != label {
			t.Errorf("single-tenant id for %s = %q, want the logical id", label, snap.WorkflowIDs[label])
		}
	}
	if !snap.ManagerRunning || !snap.CDCEnabled || !snap.AllTables || !snap.RepairEnabled || !snap.AgenticWorkflowsEnabled || snap.SlotName != "slot" || snap.Publication != "pub" {
		t.Errorf("flags: %+v", snap)
	}
	if snap.Manifest == nil || snap.Manifest.RunID != "run-1" || !snap.Manifest.SeedComplete || snap.Manifest.Epoch != 2 {
		t.Errorf("manifest summary = %+v", snap.Manifest)
	}
	if snap.StoppedRun == nil || snap.StoppedRun.RunID != "run-0" || snap.StoppedRun.Epoch != 1 {
		t.Errorf("stopped-run summary = %+v", snap.StoppedRun)
	}
	if snap.StateStoreErr != "" {
		t.Errorf("unexpected state store error %q", snap.StateStoreErr)
	}
	// No dispatch context: the workflow states are left out, as the route does.
	bare, err := mod.statusSnapshot(ctx, nil)
	if err != nil || len(bare.Workflows) != 0 || bare.Manifest == nil {
		t.Errorf("nil describer: err=%v workflows=%v manifest=%v", err, bare.Workflows, bare.Manifest)
	}
}

func TestStatusSnapshotMultitenantRequiresTenant(t *testing.T) {
	withMemStore(t)
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti), logger: slog.Default()}
	if _, err := mod.statusSnapshot(context.Background(), fakeDescriber{}); err == nil {
		t.Fatal("expected an error without tenant context in multitenant mode")
	}
	snap, err := mod.statusSnapshot(tenantContext(testTenantID, testTenantUUID), fakeDescriber{})
	if err != nil {
		t.Fatalf("with tenant context: %v", err)
	}
	if got := snap.WorkflowIDs[cdcManagerWorkflowID]; got != scopedID(testTenantID, testTenantUUID, cdcManagerWorkflowID) {
		t.Errorf("manager id = %q, want the tenant-scoped id", got)
	}
}

func TestDropRemnantAllowed(t *testing.T) {
	unanswered := errors.New("describe cdc-manager: temporal unavailable")
	for _, tc := range []struct {
		name     string
		wal      string
		active   bool
		manager  bool
		stager   bool
		stateErr error
		want     bool
	}{
		{"lost, attended", "lost", false, true, true, nil, true},
		{"lost, nothing runs", "lost", false, false, false, nil, true},
		{"lost, workflow state unknown", "lost", false, false, false, unanswered, true},
		{"unattended", "reserved", false, false, false, nil, true},
		{"unattended, extended", "extended", false, false, false, nil, true},
		{"manager runs", "reserved", false, true, false, nil, false},
		{"stager runs without a manager", "reserved", false, false, true, nil, false},
		{"a walsender holds it, no workflow runs", "reserved", true, false, false, nil, false},
		{"a walsender holds it, manager and stager run", "extended", true, true, true, nil, false},
		{"workflow state unknown", "reserved", false, false, false, unanswered, false},
		{"workflow state unknown, unreserved", "unreserved", false, false, false, unanswered, false},
	} {
		got, reason := dropRemnantAllowed(tc.wal, tc.active, tc.manager, tc.stager, tc.stateErr)
		if got != tc.want || reason == "" {
			t.Errorf("%s: allowed=%v (%q), want %v", tc.name, got, reason, tc.want)
		}
	}
	// The refusal for a slot in use names no step to take first: the recovery
	// program reads "stop the pipeline first" as an ordering instruction, and a
	// streaming slot under a stopped manager is resumed, not torn down.
	if _, reason := dropRemnantAllowed("reserved", true, false, false, nil); strings.Contains(reason, "first") {
		t.Errorf("in-use refusal names a first step: %q", reason)
	}
}

// TestResumeRefusalFollowsTheManagersBranches pins cdc_resume's guard to what a
// manager started on the same state does first (the reconcile loop in
// cdc_manager.go): it is allowed only where the manager continues the run.
func TestResumeRefusalFollowsTheManagersBranches(t *testing.T) {
	seeded := &cdcManifest{RunID: "run-1", ConsistentLSN: "0/16B3748", SeedComplete: true, Epoch: 2}
	seeding := &cdcManifest{RunID: "run-1", ConsistentLSN: "0/16B3748"}
	noPoint := &cdcManifest{RunID: "run-1"}
	repairOwed := &cdcManifest{RunID: "run-1", ConsistentLSN: "0/16B3748", RepairPending: true, Epoch: 3}
	repairDone := &cdcManifest{RunID: "run-1", ConsistentLSN: "0/16B3748", RepairPending: true, SeedComplete: true, Epoch: 3}
	for _, tc := range []struct {
		name       string
		m          *cdcManifest
		slotExists bool
		slotLost   bool
		allowed    bool
		names      string
	}{
		{"seeded run, slot intact: the manager watches", seeded, true, false, true, ""},
		{"seed unfinished, consistent point, slot intact: the manager finishes the seed", seeding, true, false, true, ""},
		{"a repair whose seed completed is an ordinary seeded run", repairDone, true, false, true, ""},
		{"no manifest: a start bootstraps", nil, true, false, false, "truncates"},
		{"no manifest, no slot", nil, false, false, false, "truncates"},
		{"seeded run, slot gone: the manager stops again", seeded, false, false, false, "no slot"},
		{"seeded run, WAL lost", seeded, true, true, false, "WAL lost"},
		{"seed unfinished, slot gone: a start bootstraps", seeding, false, false, false, "no slot"},
		{"no consistent point: a start bootstraps", noPoint, true, false, false, "truncates"},
		{"a pending repair belongs to cdc_repair", repairOwed, true, false, false, "cdc_repair()"},
		{"a pending repair without its slot belongs to cdc_repair", repairOwed, false, false, false, "cdc_repair()"},
	} {
		got := resumeRefusal(tc.m, tc.slotExists, tc.slotLost)
		if (got == "") != tc.allowed {
			t.Errorf("%s: refusal %q, want allowed=%v", tc.name, got, tc.allowed)
		}
		if tc.names != "" && !strings.Contains(got, tc.names) {
			t.Errorf("%s: refusal %q does not name %q", tc.name, got, tc.names)
		}
		// The guard and the manager must agree: where the guard allows, the
		// manager's first branch is the watch loop or the seed resume, never
		// the stop on slot loss and never a bootstrap.
		if tc.m != nil && got == "" {
			p := &cdcProbeResult{ManifestExists: true, HasC: tc.m.ConsistentLSN != "", SeedComplete: tc.m.SeedComplete, SlotExists: tc.slotExists, SlotLost: tc.slotLost}
			stops := cdcSlotLostAfterSeed(p.SeedComplete, p)
			watches := p.ManifestExists && p.SlotExists && !p.SlotLost && p.SeedComplete
			resumesSeed := p.ManifestExists && p.HasC && p.SlotExists && !p.SlotLost
			if stops || (!watches && !resumesSeed) {
				t.Errorf("%s: the guard allows a state the manager does not continue (stops=%v watches=%v resumes seed=%v)", tc.name, stops, watches, resumesSeed)
			}
		}
	}
}

func TestSlotAttendantsFailsClosed(t *testing.T) {
	ctx := context.Background()
	running, completed := enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED
	// A manager that ended while its stager still streams.
	m, s, err := slotAttendants(ctx, fakeDescriber{statuses: map[string]enumspb.WorkflowExecutionStatus{cdcManagerWorkflowID: completed, cdcStagerWorkflowID: running}}, cdcManagerWorkflowID, cdcStagerWorkflowID)
	if err != nil || m || !s {
		t.Errorf("ended manager, running stager: manager=%v stager=%v err=%v", m, s, err)
	}
	// NotFound is definitively not running.
	m, s, err = slotAttendants(ctx, fakeDescriber{}, cdcManagerWorkflowID, cdcStagerWorkflowID)
	if err != nil || m || s {
		t.Errorf("no workflows: manager=%v stager=%v err=%v", m, s, err)
	}
	// Any other Describe error is returned, for either workflow: the guard must not read it as "not running".
	for _, id := range []string{cdcManagerWorkflowID, cdcStagerWorkflowID} {
		fd := fakeDescriber{
			statuses: map[string]enumspb.WorkflowExecutionStatus{cdcManagerWorkflowID: running, cdcStagerWorkflowID: running},
			errs:     map[string]error{id: errors.New("temporal unavailable")},
		}
		if _, _, err = slotAttendants(ctx, fd, cdcManagerWorkflowID, cdcStagerWorkflowID); err == nil || !strings.Contains(err.Error(), id) {
			t.Errorf("describe error on %s: err=%v, want an error naming it", id, err)
		}
		if allowed, _ := dropRemnantAllowed("reserved", false, false, false, err); allowed {
			t.Errorf("describe error on %s allowed the drop", id)
		}
	}
}

func TestMissingColumnsIsTheSortedDifference(t *testing.T) {
	plan := map[string]string{"id": "bigint", "name": "text", "_cdc_commit_lsn": "string", "updated_at": "timestamp"}
	known := map[string]bool{"id": true, "name": true}
	if got := missingColumns(plan, known); !reflect.DeepEqual(got, []string{"_cdc_commit_lsn", "updated_at"}) {
		t.Errorf("missing = %v", got)
	}
	if got := missingColumns(plan, map[string]bool{"id": true, "name": true, "_cdc_commit_lsn": true, "updated_at": true}); len(got) != 0 {
		t.Errorf("nothing missing, got %v", got)
	}
}

func TestToDictKeepsIntegersAndNesting(t *testing.T) {
	d, err := toDict(&cdcSlotResult{SlotName: "s", Present: true, RetainedBytes: 1 << 40, BudgetBytes: 10, BudgetUsedPct: 12.5})
	if err != nil {
		t.Fatal(err)
	}
	if d["retained_bytes"] != int64(1<<40) || d["budget_used_pct"] != 12.5 || d["present"] != true || d["slot_name"] != "s" {
		t.Errorf("dict = %v", d)
	}
	nested, err := toDict(&cdcPublicationDiffResult{Tables: []string{"a"}, MissingColumns: map[string][]string{"a": {"x"}}})
	if err != nil {
		t.Fatal(err)
	}
	cols, _ := nested["missing_columns"].(map[string]any)
	if list, _ := cols["a"].([]any); len(list) != 1 || list[0] != "x" {
		t.Errorf("nested = %v", nested)
	}
}

// Every activity of the surface takes one struct and returns one struct, the
// shapes the dynamic loader supports (cdc_workflow_shapes_test.go for workflows).
func TestScriptActivityShapes(t *testing.T) {
	mod := &Service{}
	ctxType := reflect.TypeFor[context.Context]()
	errType := reflect.TypeFor[error]()
	for name, act := range map[string]any{
		"cdc_script_status":            mod.cdcScriptStatusActivity,
		"cdc_script_slot":              mod.cdcScriptSlotActivity,
		"cdc_script_publication_diff":  mod.cdcScriptPublicationDiffActivity,
		"cdc_script_freshness":         mod.cdcScriptFreshnessActivity,
		"cdc_script_parity":            mod.cdcScriptParityActivity,
		"cdc_script_credential_status": mod.cdcScriptCredentialStatusActivity,
		"cdc_script_prepare_source":    mod.cdcScriptPrepareSourceActivity,
		"cdc_script_start":             mod.cdcScriptStartActivity,
		"cdc_script_resume":            mod.cdcScriptResumeActivity,
		"cdc_script_stop":              mod.cdcScriptStopActivity,
		"cdc_script_repair":            mod.cdcScriptRepairActivity,
		"cdc_script_drop_slot_remnant": mod.cdcScriptDropSlotRemnantActivity,
		"cdc_script_ensure_raw_table":  mod.cdcScriptEnsureRawTableActivity,
	} {
		fn := reflect.TypeOf(act)
		if fn.NumIn() != 2 || fn.In(0) != ctxType || fn.In(1).Kind() != reflect.Struct {
			t.Errorf("%s: want (context.Context, struct) inputs, got %v", name, fn)
		}
		if fn.NumOut() != 2 || fn.Out(0).Kind() != reflect.Ptr || fn.Out(0).Elem().Kind() != reflect.Struct || fn.Out(1) != errType {
			t.Errorf("%s: want (*struct, error) outputs, got %v", name, fn)
		}
	}
}

func TestFreshnessHelpers(t *testing.T) {
	for _, tc := range []struct {
		err  string
		auth bool
	}{
		{"SQL API request failed: HTTP 401 Unauthorized", true},
		{"Invalid access token", true},
		{"PERMISSION_DENIED: no warehouse", true},
		{"TABLE_OR_VIEW_NOT_FOUND", false},
		{"", false},
	} {
		var err error
		if tc.err != "" {
			err = errors.New(tc.err)
		}
		if got := isAuthError(err); got != tc.auth {
			t.Errorf("isAuthError(%q) = %v, want %v", tc.err, got, tc.auth)
		}
	}
	if n, ok := cellInt64("123456789012"); !ok || n != 123456789012 {
		t.Errorf("cellInt64 string = %d %v", n, ok)
	}
	if _, ok := cellInt64(nil); ok {
		t.Error("cellInt64(nil) must report no value")
	}
	if n, ok := cellInt64(float64(42)); !ok || n != 42 {
		t.Errorf("cellInt64 float = %d %v", n, ok)
	}
}

func TestIsMissingObjectError(t *testing.T) {
	if isMissingObjectError(nil) {
		t.Fatal("nil is not a missing-object error")
	}
	if !isMissingObjectError(errors.New("SQL failed: [TABLE_OR_VIEW_NOT_FOUND] The table or view `c`.`s`.`v_bg_t` cannot be found. SQLSTATE: 42P01")) {
		t.Fatal("TABLE_OR_VIEW_NOT_FOUND must be recognised")
	}
	if isMissingObjectError(errors.New("SQL failed: [INSUFFICIENT_PERMISSIONS] no SELECT on table")) {
		t.Fatal("a permission error is not a missing object")
	}
}

func TestIsFootprintRefusal(t *testing.T) {
	if !isFootprintRefusal(errors.New("a run manifest exists in the CDC state store — POST /lakehouse/cdc/stop (full teardown) before changing the source footprint")) {
		t.Fatal("the manifest refusal must be recognised")
	}
	if !isFootprintRefusal(errors.New(`replication slot "s" exists — POST /lakehouse/cdc/stop (full teardown) before changing the source footprint`)) {
		t.Fatal("the slot refusal must be recognised")
	}
	if isFootprintRefusal(errors.New("read manifest: connection refused")) || isFootprintRefusal(nil) {
		t.Fatal("a read error or nil is not a refusal")
	}
}

func TestParseExpiryAndDaysLeft(t *testing.T) {
	now := time.Date(2026, 10, 27, 22, 0, 0, 0, time.UTC)
	if d := daysLeft(now, parseExpiry("2027-02-16")); d == nil || *d != 111 {
		t.Fatalf("plain date: days left = %v, want 111", d)
	}
	if d := daysLeft(now, parseExpiry("2026-10-30T22:00:00Z")); d == nil || *d != 3 {
		t.Fatalf("rfc3339: days left = %v, want 3", d)
	}
	// Already past is a number below zero, not the absence of one.
	if d := daysLeft(now, parseExpiry("2026-10-24")); d == nil || *d != -3 {
		t.Fatalf("expired: days left = %v, want -3", d)
	}
	// Not known is nil: a reminder must not read it as expired.
	if d := daysLeft(now, parseExpiry("")); d != nil {
		t.Fatalf("empty: days left = %d, want nil", *d)
	}
	if d := daysLeft(now, parseExpiry("not a date")); d != nil {
		t.Fatalf("garbage: days left = %d, want nil", *d)
	}
}

func TestNearestExpiryKeepsAnExpiredCredentialAndSkipsAnUnknownOne(t *testing.T) {
	days := func(v int64) *int64 { return &v }
	for _, tc := range []struct {
		name     string
		pat, sp  *int64
		want     *int64
		wantName string
	}{
		{"an expired SP secret beside a valid PAT", days(30), days(-2), days(-2), "sp_secret"},
		{"an expired PAT beside a valid SP secret", days(-1), days(300), days(-1), "pat"},
		{"SP expiry not known", days(30), nil, days(30), "pat"},
		{"PAT expiry not known", nil, days(300), days(300), "sp_secret"},
		{"neither known", nil, nil, nil, ""},
		{"a tie names the PAT", days(5), days(5), days(5), "pat"},
	} {
		got, name := nearestExpiry(tc.pat, tc.sp)
		if name != tc.wantName || (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("%s: nearest=%v (%q), want %v (%q)", tc.name, got, name, tc.want, tc.wantName)
		}
	}
}

func TestParityAllMatchNeedsEveryRequestedTableCompared(t *testing.T) {
	for _, tc := range []struct {
		checked, matched, unchecked int
		want                        bool
	}{
		{3, 3, 0, true},
		{3, 2, 0, false},
		{1, 1, 1, false}, // one table matched, one could not be counted: not parity
		{30, 30, 7, false},
		{0, 0, 0, false},
		{0, 0, 2, false},
	} {
		if got := parityAllMatch(tc.checked, tc.matched, tc.unchecked); got != tc.want {
			t.Errorf("checked=%d matched=%d unchecked=%d: all_match=%v, want %v", tc.checked, tc.matched, tc.unchecked, got, tc.want)
		}
	}
}

func TestSoftReadErrorCarriesOnlyTheError(t *testing.T) {
	got := softReadError(errors.New("warehouse unreachable"))
	if len(got) != 1 || got["error"] != "warehouse unreachable" {
		t.Errorf("soft read error = %v, want only the error text", got)
	}
}
