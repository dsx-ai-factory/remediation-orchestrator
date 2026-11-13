// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kv

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestKVStoreGetSetDelete(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	if got, err := a.Get(ctx, GetArgs{Collection: "sync", Key: "absent"}); err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	} else if got.Found {
		t.Fatalf("Get() found = true, want false for absent key")
	}

	set, err := a.Set(ctx, SetArgs{Collection: "sync", Key: "k", Value: jsonValue(t, "v1")})
	if err != nil {
		t.Fatalf("Set() error = %v, want nil", err)
	}
	if !set.Success {
		t.Fatal("Set() success = false, want true")
	}
	got, err := a.Get(ctx, GetArgs{Collection: "sync", Key: "k"})
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}
	if !got.Found || got.Value != "v1" {
		t.Fatalf("Get() = (%q, %v), want (v1, true)", got.Value, got.Found)
	}

	up, err := a.Set(ctx, SetArgs{Collection: "sync", Key: "k", Value: jsonValue(t, "v2")})
	if err != nil {
		t.Fatalf("Set() upsert error = %v, want nil", err)
	}
	if !up.Success {
		t.Fatal("Set() upsert success = false, want true")
	}
	if got, _ := a.Get(ctx, GetArgs{Collection: "sync", Key: "k"}); got.Value != "v2" {
		t.Fatalf("Get() after upsert = %q, want v2", got.Value)
	}

	if got, _ := a.Get(ctx, GetArgs{Collection: "other", Key: "k"}); got.Found {
		t.Fatalf("Get() from other collection found = true, want false")
	}

	if _, err := a.Delete(ctx, DeleteArgs{Collection: "sync", Key: "k"}); err != nil {
		t.Fatalf("Delete() error = %v, want nil", err)
	}
	if got, _ := a.Get(ctx, GetArgs{Collection: "sync", Key: "k"}); got.Found {
		t.Fatalf("Get() after delete found = true, want false")
	}
	if _, err := a.Delete(ctx, DeleteArgs{Collection: "sync", Key: "k"}); err != nil {
		t.Fatalf("Delete() missing key error = %v, want nil", err)
	}
}

func TestKVStoreExists(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	if got, err := a.Exists(ctx, ExistsArgs{Collection: "c", Key: "k"}); err != nil {
		t.Fatalf("Exists() error = %v, want nil", err)
	} else if got.Exists {
		t.Fatal("Exists() = true, want false for absent key")
	}

	if _, err := a.Set(ctx, SetArgs{Collection: "c", Key: "k", Value: jsonValue(t, "v")}); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if got, err := a.Exists(ctx, ExistsArgs{Collection: "c", Key: "k"}); err != nil {
		t.Fatalf("Exists() error = %v, want nil", err)
	} else if !got.Exists {
		t.Fatal("Exists() = false, want true after set")
	}

	if _, err := a.Delete(ctx, DeleteArgs{Collection: "c", Key: "k"}); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	got, err := a.Exists(ctx, ExistsArgs{Collection: "c", Key: "k"})
	if err != nil {
		t.Fatalf("Exists() after delete error = %v", err)
	}
	if got.Exists {
		t.Fatal("Exists() = true, want false after delete")
	}
}

func TestKVStoreStructuredValue(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	value := map[string]any{"external_id": "record-1", "created_at": "2026-07-17T00:00:00Z"}
	if _, err := a.Set(ctx, SetArgs{Collection: "records", Key: "record-a", Value: jsonValue(t, value)}); err != nil {
		t.Fatalf("Set() error = %v", err)
	}

	got, err := a.Get(ctx, GetArgs{Collection: "records", Key: "record-a"})
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	m, ok := got.Value.(map[string]any)
	if !ok {
		t.Fatalf("Get() value type = %T, want map[string]any", got.Value)
	}
	if m["external_id"] != "record-1" {
		t.Fatalf("Get() value[external_id] = %v, want record-1", m["external_id"])
	}
}

func TestKVStoreGetReturnsUpdatedAt(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	if _, err := a.Set(ctx, SetArgs{Collection: "c", Key: "k", Value: jsonValue(t, "v")}); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	got, err := a.Get(ctx, GetArgs{Collection: "c", Key: "k"})
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.UpdatedAt.IsZero() {
		t.Fatal("Get() updated_at is zero, want the write time")
	}
}

func TestKVStoreValidation(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	tests := []struct {
		name   string
		invoke func() error
	}{
		{
			name: "empty collection",
			invoke: func() error {
				_, err := a.Get(ctx, GetArgs{Key: "k"})
				return err
			},
		},
		{
			name: "empty key",
			invoke: func() error {
				_, err := a.Set(ctx, SetArgs{Collection: "c", Value: jsonValue(t, "v")})
				return err
			},
		},
		{
			name: "invalid JSON",
			invoke: func() error {
				_, err := a.Set(ctx, SetArgs{Collection: "c", Key: "k", Value: json.RawMessage(`{`)})
				return err
			},
		},
		{
			name: "list empty collection",
			invoke: func() error {
				_, err := a.List(ctx, ListArgs{})
				return err
			},
		},
		{
			name: "list negative limit",
			invoke: func() error {
				_, err := a.List(ctx, ListArgs{Collection: "c", Limit: -1})
				return err
			},
		},
		{
			name: "list oversized collection",
			invoke: func() error {
				_, err := a.List(ctx, ListArgs{Collection: strings.Repeat("c", maxCollectionLen+1)})
				return err
			},
		},
		{
			name: "oversized key",
			invoke: func() error {
				_, err := a.Set(ctx, SetArgs{Collection: "c", Key: strings.Repeat("k", maxKeyLen+1), Value: jsonValue(t, "v")})
				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.invoke()
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) {
				t.Fatalf("error = %T, want *temporal.ApplicationError", err)
			}
			if !appErr.NonRetryable() {
				t.Fatal("error is retryable, want non-retryable")
			}
			if appErr.Type() != "InvalidArgument" {
				t.Fatalf("error type = %q, want InvalidArgument", appErr.Type())
			}
		})
	}
}

func TestKVStoreListLimit(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	for _, s := range []SetArgs{
		{Collection: "c", Key: "k1", Value: jsonValue(t, "1")},
		{Collection: "c", Key: "k2", Value: jsonValue(t, "2")},
		{Collection: "c", Key: "k3", Value: jsonValue(t, "3")},
	} {
		if _, err := a.Set(ctx, s); err != nil {
			t.Fatalf("Set(%v) error = %v", s, err)
		}
	}

	list, err := a.List(ctx, ListArgs{Collection: "c", Limit: 2})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if list.Count != 2 {
		t.Fatalf("List() with limit count = %d, want 2", list.Count)
	}
	// Ordered by key, so the limit keeps the lowest keys.
	if list.Items[0].Key != "k1" || list.Items[1].Key != "k2" {
		t.Fatalf("List() limited keys = %v, want [k1 k2]", list.Items)
	}
	if list.Items[0].UpdatedAt.IsZero() {
		t.Fatal("List() item updated_at is zero, want the write time")
	}
	// A full page hands back a cursor at the last returned key.
	if list.NextCursor != "k2" {
		t.Fatalf("List() next_cursor = %q, want k2", list.NextCursor)
	}
}

func TestKVStoreListPagination(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	for i := range 5 {
		key := fmt.Sprintf("k%d", i)
		if _, err := a.Set(ctx, SetArgs{Collection: "c", Key: key, Value: jsonValue(t, i)}); err != nil {
			t.Fatalf("Set(%s) error = %v", key, err)
		}
	}

	// Page through the whole collection two keys at a time.
	var seen []string
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("pagination did not terminate")
		}
		page, err := a.List(ctx, ListArgs{Collection: "c", Limit: 2, After: cursor})
		if err != nil {
			t.Fatalf("List() error = %v", err)
		}
		for _, item := range page.Items {
			seen = append(seen, item.Key)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if want := []string{"k0", "k1", "k2", "k3", "k4"}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("paged keys = %v, want %v", seen, want)
	}
}

func TestNormalizeListLimit(t *testing.T) {
	tests := []struct {
		name  string
		limit int
		want  int
	}{
		{name: "default", limit: 0, want: maxListLimit},
		{name: "requested", limit: 25, want: 25},
		{name: "above cap", limit: maxListLimit + 1, want: maxListLimit},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := normalizeListLimit(test.limit)
			if err != nil {
				t.Fatalf("normalizeListLimit(%d) error = %v", test.limit, err)
			}
			if got != test.want {
				t.Fatalf("normalizeListLimit(%d) = %d, want %d", test.limit, got, test.want)
			}
		})
	}
}

func TestKVStoreListRejectsOversizedPayload(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()
	value := strings.Repeat("x", maxListPayloadBytes*3/5)

	for _, key := range []string{"k1", "k2"} {
		if _, err := a.Set(ctx, SetArgs{Collection: "c", Key: key, Value: jsonValue(t, value)}); err != nil {
			t.Fatalf("Set(%s) error = %v", key, err)
		}
	}

	_, err := a.List(ctx, ListArgs{Collection: "c"})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) {
		t.Fatalf("error = %T, want *temporal.ApplicationError", err)
	}
	if !appErr.NonRetryable() || appErr.Type() != "ResultTooLarge" {
		t.Fatalf("error = (non-retryable %v, type %q), want (true, ResultTooLarge)", appErr.NonRetryable(), appErr.Type())
	}
	if !strings.Contains(appErr.Error(), "use a smaller limit") {
		t.Fatalf("error = %q, want guidance to use a smaller limit", appErr.Error())
	}

	page, err := a.List(ctx, ListArgs{Collection: "c", Limit: 1})
	if err != nil {
		t.Fatalf("List(limit=1) error = %v", err)
	}
	if page.Count != 1 || page.NextCursor != "k1" {
		t.Fatalf("List(limit=1) = (count %d, cursor %q), want (1, k1)", page.Count, page.NextCursor)
	}
}

func TestKVStoreListPrefix(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	seed := []SetArgs{
		{Collection: "dev", Key: "JIRA-1/hostA", Value: jsonValue(t, "g1")},
		{Collection: "dev", Key: "JIRA-1/hostB", Value: jsonValue(t, "g2")},
		{Collection: "dev", Key: "JIRA-2/hostC", Value: jsonValue(t, "g3")},
	}
	for _, s := range seed {
		if _, err := a.Set(ctx, s); err != nil {
			t.Fatalf("Set(%v) error = %v", s, err)
		}
	}

	list, err := a.List(ctx, ListArgs{Collection: "dev", Prefix: "JIRA-1/"})
	if err != nil {
		t.Fatalf("List() error = %v, want nil", err)
	}
	if list.Count != 2 {
		t.Fatalf("List() count = %d, want 2", list.Count)
	}
	// Ordered by key.
	if list.Items[0].Key != "JIRA-1/hostA" || list.Items[1].Key != "JIRA-1/hostB" {
		t.Fatalf("List() keys = %v, want [JIRA-1/hostA JIRA-1/hostB]", list.Items)
	}
	if list.Items[0].Value != "g1" {
		t.Fatalf("List() first value = %q, want g1", list.Items[0].Value)
	}

	all, err := a.List(ctx, ListArgs{Collection: "dev"})
	if err != nil {
		t.Fatalf("List() empty prefix error = %v, want nil", err)
	}
	if all.Count != 3 {
		t.Fatalf("List() empty prefix count = %d, want 3", all.Count)
	}
}

func TestKVStoreListPrefixEscapesWildcards(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()

	for _, s := range []SetArgs{
		{Collection: "c", Key: "a%b/one", Value: jsonValue(t, "1")},
		{Collection: "c", Key: "axb/two", Value: jsonValue(t, "2")},
		{Collection: "c", Key: "a_b/three", Value: jsonValue(t, "3")},
		{Collection: "c", Key: "ayb/four", Value: jsonValue(t, "4")},
		{Collection: "c", Key: `a\b/five`, Value: jsonValue(t, "5")},
	} {
		if _, err := a.Set(ctx, s); err != nil {
			t.Fatalf("Set(%v) error = %v", s, err)
		}
	}

	tests := []struct {
		prefix string
		key    string
	}{
		{prefix: "a%b/", key: "a%b/one"},
		{prefix: "a_b/", key: "a_b/three"},
		{prefix: `a\b/`, key: `a\b/five`},
	}
	for _, test := range tests {
		t.Run(test.prefix, func(t *testing.T) {
			list, err := a.List(ctx, ListArgs{Collection: "c", Prefix: test.prefix})
			if err != nil {
				t.Fatalf("List() error = %v, want nil", err)
			}
			if list.Count != 1 || list.Items[0].Key != test.key {
				t.Fatalf("List() = %v, want only %q", list.Items, test.key)
			}
		})
	}
}

func TestKVStoreTenantIsolation(t *testing.T) {
	a := NewActivities(dbtest.NewMaestroTestDB(t))
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), "00000000-0000-0000-0000-0000000000aa")
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), "00000000-0000-0000-0000-0000000000bb")

	if _, err := a.Set(ctxA, SetArgs{Collection: "dev", Key: "k", Value: jsonValue(t, "tenantA")}); err != nil {
		t.Fatalf("Set(tenantA) error = %v", err)
	}

	gotB, err := a.Get(ctxB, GetArgs{Collection: "dev", Key: "k"})
	if err != nil {
		t.Fatalf("Get(tenantB) error = %v", err)
	}
	if gotB.Found {
		t.Fatalf("Get(tenantB) found tenant A's key, want isolation")
	}
	listB, err := a.List(ctxB, ListArgs{Collection: "dev"})
	if err != nil {
		t.Fatalf("List(tenantB) error = %v", err)
	}
	if listB.Count != 0 {
		t.Fatalf("List(tenantB) count = %d, want 0", listB.Count)
	}

	// Tenant B writing the same key must not clobber tenant A's value.
	if _, err = a.Set(ctxB, SetArgs{Collection: "dev", Key: "k", Value: jsonValue(t, "tenantB")}); err != nil {
		t.Fatalf("Set(tenantB) error = %v", err)
	}
	gotA, err := a.Get(ctxA, GetArgs{Collection: "dev", Key: "k"})
	if err != nil {
		t.Fatalf("Get(tenantA) error = %v", err)
	}
	if !gotA.Found || gotA.Value != "tenantA" {
		t.Fatalf("Get(tenantA) = (%q, %v), want (tenantA, true)", gotA.Value, gotA.Found)
	}
}

// TestKVStoreListPrefixUsesIndex proves a prefix list is an index range scan,
// not a full scan of the (tenant_uuid, collection) group. Under a C collation
// the primary key btree already turns `key LIKE 'prefix%'` into a `key >=`/`key
// <` index range; under other collations the text_pattern_ops index does the
// same with the ~>=~ / ~<~ pattern operators. Either lower-bound operator
// appearing in an index condition is the guarantee we want. Seq scans are
// disabled so the tiny test table doesn't tempt the planner off the index.
func TestKVStoreListPrefixUsesIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	a := NewActivities(pool)
	ctx := t.Context()

	for i := range 200 {
		key := fmt.Sprintf("JIRA-%03d/host", i)
		if _, err := a.Set(ctx, SetArgs{Collection: "dev", Key: key, Value: jsonValue(t, "v")}); err != nil {
			t.Fatalf("Set(%s) error = %v", key, err)
		}
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET enable_seqscan = off"); err != nil {
		t.Fatalf("disable seqscan error = %v", err)
	}

	var plan string
	rows, queryErr := conn.Query(ctx,
		`EXPLAIN SELECT key FROM kv_stores
		 WHERE tenant_uuid = @tenant_uuid AND collection = @collection AND key LIKE @pattern ESCAPE '\' ORDER BY key`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "collection": "dev", "pattern": "JIRA-042/%"})
	if queryErr != nil {
		t.Fatalf("EXPLAIN error = %v", queryErr)
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan error = %v", err)
		}
		plan += line + "\n"
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan iteration error = %v", err)
	}
	if !strings.Contains(plan, "key >= ") && !strings.Contains(plan, "key ~>=~") {
		t.Fatalf("prefix list did not become an index range on key:\n%s", plan)
	}
}

func jsonValue(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	return raw
}

func TestValidateCollectionRejectsReservedPrefixAsNonRetryable(t *testing.T) {
	for _, name := range []string{"_oci-termination-observations", "_"} {
		err := validateCollection(name)
		var app *temporal.ApplicationError
		if !errors.As(err, &app) || !app.NonRetryable() || app.Type() != "InvalidArgument" {
			t.Fatalf("collection %q: error=%v", name, err)
		}
	}
	if err := validateCollection("team-notes"); err != nil {
		t.Fatalf("ordinary collection rejected: %v", err)
	}
}
