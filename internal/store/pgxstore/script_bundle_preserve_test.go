// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package pgxstore_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestBundleUploadRejectsStaleRetainedSource(t *testing.T) {
	for _, change := range []string{"add omitted script", "edit omitted script", "configuration", "different caller token"} {
		t.Run(change, func(t *testing.T) {
			db := newTestStore(t)
			tenantUUID := uuid.New()
			insertTestTenant(t, db, tenantUUID)
			setActiveTestConfig(t, db, tenantUUID, "")
			tenantCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
			if _, err := db.AddNewScript(tenantCtx, "manual.star", "value = 1\n", "operator"); err != nil {
				t.Fatal(err)
			}
			payload := scriptbundle.ScriptBundlePayload{
				SchemaVersion: scriptbundle.PayloadSchemaVersion,
				Manifest:      scriptbundle.ScriptBundleManifest{SchemaVersion: scriptbundle.ManifestSchemaVersion},
				Files:         []scriptbundle.ScriptBundleFile{{Path: "scripts/upload.star", Content: "value = 2\n"}},
			}
			runtimeBuilder := func(context.Context, uuid.UUID, string) (*scriptrt.Runtime, error) {
				return scriptrt.NewRuntime(slogt.New(t)), nil
			}
			plan, err := scriptbundleplan.New(db, runtimeBuilder).PlanUpload(t.Context(), scriptbundleplan.Target{TenantUUID: tenantUUID}, payload)
			if err != nil || !plan.Valid {
				t.Fatalf("plan = %+v, error = %v", plan, err)
			}
			base := plan.BaseGeneration
			if change == "different caller token" {
				base++
			}
			var afterOtherWrite scriptbundle.Snapshot
			engine := scriptbundlerelease.New(db, func(ctx context.Context, id uuid.UUID, config string) (*scriptrt.Runtime, error) {
				// Interleave a committed write after the engine reads retained source.
				switch change {
				case "configuration":
					setActiveTestConfig(t, db, tenantUUID, "# changed\n")
				default:
					name := "manual.star"
					if change == "add omitted script" {
						name = "new-manual.star"
					}
					if _, writeErr := db.AddNewScript(tenantCtx, name, "value = 3\n", "operator"); writeErr != nil {
						t.Fatal(writeErr)
					}
				}
				var snapshotErr error
				afterOtherWrite, snapshotErr = db.ReadBundleSnapshot(t.Context(), tenantUUID)
				if snapshotErr != nil {
					t.Fatal(snapshotErr)
				}
				return runtimeBuilder(ctx, id, config)
			})
			_, err = engine.Deploy(t.Context(), tenantUUID, payload, base, scriptbundlerelease.Actor{Issuer: "test", Subject: "operator"})
			if !errors.Is(err, scriptbundlerelease.ErrStaleGeneration) {
				t.Fatalf("Deploy() error = %v, want stale generation", err)
			}
			after, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
			if err != nil || !reflect.DeepEqual(after, afterOtherWrite) {
				t.Fatalf("rejected deploy changed the other write: before %+v, after %+v, error %v", afterOtherWrite, after, err)
			}
			assertRowCount(t, db, `SELECT count(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 0)
		})
	}
}

func TestBundleUploadInvalidRetainedDependentLeavesActiveReleaseUnchanged(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	setActiveTestConfig(t, db, tenantUUID, "")
	runtimeBuilder := func(context.Context, uuid.UUID, string) (*scriptrt.Runtime, error) {
		return scriptrt.NewRuntime(slogt.New(t)), nil
	}
	payload := scriptbundle.ScriptBundlePayload{
		SchemaVersion: scriptbundle.PayloadSchemaVersion,
		Manifest:      scriptbundle.ScriptBundleManifest{SchemaVersion: scriptbundle.ManifestSchemaVersion},
		Files: []scriptbundle.ScriptBundleFile{
			{Path: "scripts/library.star", Content: "value = 1\n"},
			{Path: "scripts/manual.star", Content: "load(\"library.star\", \"value\")\nresult = value\n"},
		},
	}
	engine := scriptbundlerelease.New(db, runtimeBuilder)
	first, err := engine.Deploy(t.Context(), tenantUUID, payload, 0, scriptbundlerelease.Actor{Issuer: "test", Subject: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	payload.Files = []scriptbundle.ScriptBundleFile{{Path: "scripts/library.star", Content: "other_value = 2\n"}}
	plan, err := scriptbundleplan.New(db, runtimeBuilder).PlanUpload(t.Context(), scriptbundleplan.Target{TenantUUID: tenantUUID}, payload)
	if err != nil || plan.Valid {
		t.Fatalf("invalid retained dependent plan = %+v, error = %v", plan, err)
	}
	_, err = engine.Deploy(t.Context(), tenantUUID, payload, first.Generation, scriptbundlerelease.Actor{Issuer: "test", Subject: "operator"})
	if !errors.Is(err, scriptbundlerelease.ErrInvalidBundle) {
		t.Fatalf("Deploy() error = %v, want invalid bundle", err)
	}
	after, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("invalid deploy changed active source or dependencies: before %+v, after %+v, error %v", before, after, err)
	}
	assertRowCount(t, db, `SELECT count(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 1)
}
