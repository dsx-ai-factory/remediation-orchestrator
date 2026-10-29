// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package insights

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestActivityCountNVLDomains(t *testing.T) {
	tests := []struct {
		name                  string
		setupData             func(ctx context.Context, t *testing.T, pool *pgxpool.Pool)
		expectedMinHosts      int64
		expectedTotal         int64
		expectedAvailable     int64
		expectedPartial       int64
		expectedDomainSize    int64
		expectEmptyResultsErr bool
	}{
		{
			name: "full NVL domains with mixed availability",
			setupData: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				now := time.Now()
				validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

				// Create 3 full NVL domains (16 hosts each) with different availability states:
				// - nvl001: all 16 hosts available (full domain)
				// - nvl002: all 16 hosts exist, but some are DOWN (partial available)
				// - nvl003: only 10 hosts exist (partial domain)

				// nvl001: 16 available hosts
				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("nvl001-host%02d", i)
					insertFact(ctx, t, pool, hostname, validRange, "IDLE", "")
				}

				// nvl002: 16 hosts but 4 are DOWN
				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("nvl002-host%02d", i)
					state := "IDLE"
					if i <= 4 {
						state = "DOWN"
					}
					insertFact(ctx, t, pool, hostname, validRange, state, "")
				}

				// nvl003: only 10 hosts (partial domain)
				for i := 1; i <= 10; i++ {
					hostname := fmt.Sprintf("nvl003-host%02d", i)
					insertFact(ctx, t, pool, hostname, validRange, "IDLE", "")
				}
			},
			expectedMinHosts:   16,
			expectedTotal:      2,  // nvl001 and nvl002 have >= 16 hosts
			expectedAvailable:  1,  // only nvl001 has >= 16 available hosts
			expectedPartial:    1,  // nvl003 has < 16 hosts
			expectedDomainSize: 64, // 16 hosts * 4 GPUs per host
		},
		{
			name: "hosts with oos reservation are not available",
			setupData: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				now := time.Now()
				validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

				// nvl001: 16 hosts but 8 have oos reservation
				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("nvl001-host%02d", i)
					reservation := ""
					if i <= 8 {
						reservation = "oos"
					}
					insertFact(ctx, t, pool, hostname, validRange, "IDLE", reservation)
				}
			},
			expectedMinHosts:   16,
			expectedTotal:      1, // nvl001 has >= 16 hosts
			expectedAvailable:  0, // nvl001 has only 8 available (others have oos)
			expectedPartial:    0,
			expectedDomainSize: 64,
		},
		{
			name: "hosts with cspu reservation are not available",
			setupData: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				now := time.Now()
				validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

				// nvl001: 16 hosts but some have cspu reservation
				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("nvl001-host%02d", i)
					reservation := ""
					if i <= 5 {
						reservation = "cspu_maintenance"
					}
					insertFact(ctx, t, pool, hostname, validRange, "IDLE", reservation)
				}
			},
			expectedMinHosts:   16,
			expectedTotal:      1,
			expectedAvailable:  0, // only 11 available
			expectedPartial:    0,
			expectedDomainSize: 64,
		},
		{
			name: "DRAIN and MAINT states mark hosts unavailable",
			setupData: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				now := time.Now()
				validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

				// nvl001: 16 hosts with various unavailable states
				states := []string{
					"IDLE", "IDLE", "IDLE", "IDLE", // 4 idle
					"DRAIN", "DRAIN", "DRAIN", "DRAIN", // 4 drain
					"MAINT", "MAINT", "MAINT", "MAINT", // 4 maint
					"IDLE", "IDLE", "IDLE", "IDLE", // 4 idle
				}
				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("nvl001-host%02d", i)
					insertFact(ctx, t, pool, hostname, validRange, states[i-1], "")
				}
			},
			expectedMinHosts:   16,
			expectedTotal:      1,
			expectedAvailable:  0, // only 8 available (< 16)
			expectedPartial:    0,
			expectedDomainSize: 64,
		},
		{
			name: "FUTURE state marks hosts unavailable",
			setupData: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				now := time.Now()
				validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

				// nvl001: all 16 hosts are FUTURE
				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("nvl001-host%02d", i)
					insertFact(ctx, t, pool, hostname, validRange, "FUTURE", "")
				}

				// nvl002: all 16 hosts are IDLE (available)
				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("nvl002-host%02d", i)
					insertFact(ctx, t, pool, hostname, validRange, "IDLE", "")
				}
			},
			expectedMinHosts:   16,
			expectedTotal:      2,
			expectedAvailable:  1, // only nvl002 has available hosts
			expectedPartial:    0,
			expectedDomainSize: 64,
		},
		{
			name: "no nvl hosts returns empty results",
			setupData: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				now := time.Now()
				validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("dgx001-host%02d", i)
					insertFact(ctx, t, pool, hostname, validRange, "IDLE", "")
				}
			},
			expectEmptyResultsErr: true,
		},
		{
			name: "hostname keyed default tenant facts are counted",
			setupData: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				now := time.Now()
				validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

				for i := 1; i <= 16; i++ {
					hostname := fmt.Sprintf("nvl001-host%02d", i)
					insertFact(ctx, t, pool, hostname, validRange, "IDLE", "")
				}
			},
			expectedMinHosts:   16,
			expectedTotal:      1,
			expectedAvailable:  1,
			expectedPartial:    0,
			expectedDomainSize: 64,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			logger := slogt.New(t)
			pool := dbtest.NewMaestroTestDB(t)

			// Set up test data
			tt.setupData(ctx, t, pool)

			// Create a minimal module for testing
			mod := &Module{
				pool:   pool,
				logger: logger,
				cfg: &ModuleConfig{
					NVLHostsPerDomain: 16,
					NVLGPUPerHost:     4,
					DomainPolicy:      nvlDomainPolicy,
				},
				// metricsModule is nil - the activity will still compute and return results
			}

			// Call the activity directly
			result, err := mod.activityCountNVLDomains(ctx, countNVLDomainsInputArgs{})

			if tt.expectEmptyResultsErr {
				if err == nil {
					t.Errorf("expected error for empty results, got nil")
				}
				return
			}

			if err != nil {
				t.Fatalf("activityCountNVLDomains() error = %v", err)
			}

			if result.MinHostsPerDomain != tt.expectedMinHosts {
				t.Errorf("MinHostsPerDomain = %d, want %d", result.MinHostsPerDomain, tt.expectedMinHosts)
			}

			if result.TotalDomains != tt.expectedTotal {
				t.Errorf("TotalDomains = %d, want %d", result.TotalDomains, tt.expectedTotal)
			}

			if result.AvailableDomains != tt.expectedAvailable {
				t.Errorf("AvailableDomains = %d, want %d", result.AvailableDomains, tt.expectedAvailable)
			}

			if result.PartialDomains != tt.expectedPartial {
				t.Errorf("PartialDomains = %d, want %d", result.PartialDomains, tt.expectedPartial)
			}

			if result.DomainSize != tt.expectedDomainSize {
				t.Errorf("DomainSize = %d, want %d", result.DomainSize, tt.expectedDomainSize)
			}
		})
	}
}

func TestCountNVLDomainsQuery_AllThresholds(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	const tenantUUID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	now := time.Now()
	validRange := "[" + now.Add(-time.Hour).Format(time.RFC3339) + ",)"
	for i := 1; i <= 3; i++ {
		insertScopedFact(ctx, t, pool, tenantUUID, fmt.Sprintf("nvl001-host%02d", i), validRange, "IDLE", "")
	}
	insertScopedFact(ctx, t, pool, tenantUUID, "nvl002-host01", validRange, "IDLE", "")
	insertScopedFact(ctx, t, pool, tenantUUID, "nvl002-host02", validRange, "DOWN", "")
	insertScopedFact(ctx, t, pool, tenantUUID, "nvl003-host01", validRange, "IDLE", "")

	expiredRange := "[" + now.Add(-2*time.Hour).Format(time.RFC3339) + "," + now.Add(-time.Hour).Format(time.RFC3339) + ")"
	insertScopedFact(ctx, t, pool, tenantUUID, "nvlexpired-host01", expiredRange, "IDLE", "")
	insertFact(ctx, t, pool, "nvlother-host01", validRange, "IDLE", "")
	insertScopedFact(ctx, t, pool, tenantUUID, "nvlmissing-host01", validRange, "IDLE", "")
	_, err := pool.Exec(ctx, `
		DELETE FROM knowledgegraph_properties
		WHERE prop_type = 'state' AND fact_id IN (
			SELECT fact_id FROM knowledgegraph_facts
			WHERE tenant_uuid = @tenant_uuid AND system_key = 'nvlmissing-host01'
		)
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		t.Fatal(err)
	}

	rows, err := pool.Query(ctx, countNVLDomainsQuery, pgx.NamedArgs{
		"max_hosts_per_domain":            4,
		"tenant_uuid":                     tenantUUID,
		"hostname_like":                   nvlDomainPolicy.HostnameLike,
		"group_delimiter":                 nvlDomainPolicy.GroupDelimiter,
		"group_part":                      nvlDomainPolicy.GroupPart,
		"unavailable_state_pattern":       nvlDomainPolicy.UnavailableStatePattern,
		"unavailable_reservation_pattern": nvlDomainPolicy.UnavailableReservationPattern,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[countNVLDomainsOutputArgs])
	if err != nil {
		t.Fatal(err)
	}
	want := []countNVLDomainsOutputArgs{
		{MinHostsPerDomain: 0, TotalDomains: 3, AvailableDomains: 3, PartialDomains: 0},
		{MinHostsPerDomain: 1, TotalDomains: 3, AvailableDomains: 3, PartialDomains: 0},
		{MinHostsPerDomain: 2, TotalDomains: 2, AvailableDomains: 1, PartialDomains: 1},
		{MinHostsPerDomain: 3, TotalDomains: 1, AvailableDomains: 1, PartialDomains: 2},
		{MinHostsPerDomain: 4, TotalDomains: 0, AvailableDomains: 0, PartialDomains: 3},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("domain thresholds = %+v, want %+v", got, want)
	}
}

func TestCountNVLDomainsQuery_UsesCurrentFactsIndex(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)

	// SET LOCAL keeps the planner knob inside this transaction so it
	// can't ride a pooled connection into another test.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	// The empty tables are too small for the planner to prefer an index on
	// cost; this asserts eligibility, not choice. Without nested loops the
	// planner cannot reach facts by primary key from the hostname side, so it
	// must pick an index that serves the current-facts filter.
	for _, setting := range []string{"enable_seqscan", "enable_nestloop"} {
		if _, err = tx.Exec(ctx, "SET LOCAL "+setting+" = off"); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := tx.Query(ctx, "EXPLAIN "+countNVLDomainsQuery, pgx.NamedArgs{
		"max_hosts_per_domain":            4,
		"tenant_uuid":                     "00000000-0000-0000-0000-000000000001",
		"hostname_like":                   nvlDomainPolicy.HostnameLike,
		"group_delimiter":                 nvlDomainPolicy.GroupDelimiter,
		"group_part":                      nvlDomainPolicy.GroupPart,
		"unavailable_state_pattern":       nvlDomainPolicy.UnavailableStatePattern,
		"unavailable_reservation_pattern": nvlDomainPolicy.UnavailableReservationPattern,
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(plan, "\n"); !strings.Contains(joined, "idx_kg_facts_current_tenant_system_key") {
		t.Fatalf("plan does not use idx_kg_facts_current_tenant_system_key:\n%s", joined)
	}
}

func TestActivityCountNVLDomains_NilPool(t *testing.T) {
	logger := slogt.New(t)

	mod := &Module{
		pool:   nil,
		logger: logger,
		cfg: &ModuleConfig{
			NVLHostsPerDomain: 16,
			NVLGPUPerHost:     4,
			DomainPolicy:      nvlDomainPolicy,
		},
	}

	result, err := mod.activityCountNVLDomains(t.Context(), countNVLDomainsInputArgs{})
	if err != nil {
		t.Fatalf("expected no error when pool is nil, got %v", err)
	}

	if result.TotalDomains != 0 || result.AvailableDomains != 0 || result.PartialDomains != 0 {
		t.Errorf("expected zero values when pool is nil, got %+v", result)
	}
}

func TestActivityCountNVLDomains_SkipsWithoutParams(t *testing.T) {
	logger := slogt.New(t)

	tests := []struct {
		name string
		cfg  *ModuleConfig
	}{
		{
			name: "nil config",
			cfg:  nil,
		},
		{
			name: "zero NVLHostsPerDomain",
			cfg: &ModuleConfig{
				NVLHostsPerDomain: 0,
				NVLGPUPerHost:     8,
			},
		},
		{
			name: "zero NVLGPUPerHost",
			cfg: &ModuleConfig{
				NVLHostsPerDomain: 16,
				NVLGPUPerHost:     0,
			},
		},
		{
			name: "both params zero",
			cfg: &ModuleConfig{
				NVLHostsPerDomain: 0,
				NVLGPUPerHost:     0,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mod := &Module{
				pool:   nil, // pool doesn't matter since we should skip before using it
				logger: logger,
				cfg:    tt.cfg,
			}

			result, err := mod.activityCountNVLDomains(t.Context(), countNVLDomainsInputArgs{})
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			if result.TotalDomains != 0 || result.AvailableDomains != 0 || result.PartialDomains != 0 || result.DomainSize != 0 {
				t.Errorf("expected zero values when params not configured, got %+v", result)
			}
		})
	}
}

func TestActivityCountNVLDomains_NVL128(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	pool := dbtest.NewMaestroTestDB(t)

	now := time.Now()
	validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

	// Create a full NVL128 domain (16 hosts * 8 GPUs = 128)
	for i := 1; i <= 16; i++ {
		hostname := fmt.Sprintf("nvl001-host%02d", i)
		insertFact(ctx, t, pool, hostname, validRange, "IDLE", "")
	}

	mod := &Module{
		pool:   pool,
		logger: logger,
		cfg: &ModuleConfig{
			NVLHostsPerDomain: 16,
			NVLGPUPerHost:     8,
			DomainPolicy:      nvlDomainPolicy,
		},
	}

	result, err := mod.activityCountNVLDomains(ctx, countNVLDomainsInputArgs{})
	if err != nil {
		t.Fatalf("activityCountNVLDomains() error = %v", err)
	}

	if result.DomainSize != 128 {
		t.Errorf("DomainSize = %d, want 128 (NVL128)", result.DomainSize)
	}

	if result.TotalDomains != 1 {
		t.Errorf("TotalDomains = %d, want 1", result.TotalDomains)
	}

	if result.AvailableDomains != 1 {
		t.Errorf("AvailableDomains = %d, want 1", result.AvailableDomains)
	}
}

func TestActivityCountNVLDomains_NVL512(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	pool := dbtest.NewMaestroTestDB(t)

	now := time.Now()
	validRange := "[" + now.Add(-1*time.Hour).Format(time.RFC3339) + ",)"

	// Create a full NVL512 domain (64 hosts * 8 GPUs = 512)
	for i := 1; i <= 64; i++ {
		hostname := fmt.Sprintf("nvl001-host%02d", i)
		insertFact(ctx, t, pool, hostname, validRange, "IDLE", "")
	}

	// Create a partial domain with only 32 hosts
	for i := 1; i <= 32; i++ {
		hostname := fmt.Sprintf("nvl002-host%02d", i)
		insertFact(ctx, t, pool, hostname, validRange, "IDLE", "")
	}

	mod := &Module{
		pool:   pool,
		logger: logger,
		cfg: &ModuleConfig{
			NVLHostsPerDomain: 64,
			NVLGPUPerHost:     8,
			DomainPolicy:      nvlDomainPolicy,
		},
	}

	result, err := mod.activityCountNVLDomains(ctx, countNVLDomainsInputArgs{})
	if err != nil {
		t.Fatalf("activityCountNVLDomains() error = %v", err)
	}

	if result.DomainSize != 512 {
		t.Errorf("DomainSize = %d, want 512 (NVL512)", result.DomainSize)
	}

	if result.TotalDomains != 1 {
		t.Errorf("TotalDomains = %d, want 1 (only nvl001 has 64 hosts)", result.TotalDomains)
	}

	if result.AvailableDomains != 1 {
		t.Errorf("AvailableDomains = %d, want 1", result.AvailableDomains)
	}

	if result.PartialDomains != 1 {
		t.Errorf("PartialDomains = %d, want 1 (nvl002 has only 32 hosts)", result.PartialDomains)
	}
}

// nvlDomainPolicy matches the domain_policy written to deployments that collect NVL domain metrics.
var nvlDomainPolicy = DomainPolicy{
	HostnameLike:                  "nvl%",
	GroupDelimiter:                "-",
	GroupPart:                     1,
	UnavailableStatePattern:       "(DOWN|DRAIN|MAINT|FUTURE)",
	UnavailableReservationPattern: "(oos|cspu)",
}

func TestActivityCountNVLDomains_DomainPolicyFromConfig(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	validRange := "[" + time.Now().Add(-time.Hour).Format(time.RFC3339) + ",)"

	for i := 1; i <= 4; i++ {
		insertFact(ctx, t, pool, fmt.Sprintf("rack.a.%02d", i), validRange, "IDLE", "")
		state := "IDLE"
		if i == 1 {
			state = "DOWN"
		}
		insertFact(ctx, t, pool, fmt.Sprintf("rack.b.%02d", i), validRange, state, "")
		// The matching reservation sorts second, so an anchored pattern must see each value on its own.
		insertFact(ctx, t, pool, fmt.Sprintf("rack.c.%02d", i), validRange, "IDLE", "aaa_prod")
		addReservation(ctx, t, pool, fmt.Sprintf("rack.c.%02d", i), "hold_repair")
	}
	insertFact(ctx, t, pool, "other-01", validRange, "IDLE", "")

	for _, tt := range []struct {
		name          string
		policy        DomainPolicy
		wantTotal     int64
		wantAvailable int64
	}{
		{
			name:          "configured selection, grouping and exclusions",
			policy:        DomainPolicy{HostnameLike: "rack.%", GroupDelimiter: ".", GroupPart: 2, UnavailableStatePattern: "down", UnavailableReservationPattern: "^hold_"},
			wantTotal:     3,
			wantAvailable: 1,
		},
		{
			name:          "empty patterns mark nothing unavailable",
			policy:        DomainPolicy{HostnameLike: "rack.%", GroupDelimiter: ".", GroupPart: 2},
			wantTotal:     3,
			wantAvailable: 3,
		},
		{
			name:   "missing delimiter skips the metric",
			policy: DomainPolicy{HostnameLike: "rack.%", GroupPart: 2},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mod := &Module{pool: pool, logger: slogt.New(t), cfg: &ModuleConfig{NVLHostsPerDomain: 4, NVLGPUPerHost: 1, DomainPolicy: tt.policy}}
			result, err := mod.activityCountNVLDomains(ctx, countNVLDomainsInputArgs{})
			if err != nil {
				t.Fatalf("activityCountNVLDomains() error = %v", err)
			}
			if result.TotalDomains != tt.wantTotal || result.AvailableDomains != tt.wantAvailable {
				t.Errorf("total/available = %d/%d, want %d/%d", result.TotalDomains, result.AvailableDomains, tt.wantTotal, tt.wantAvailable)
			}
		})
	}
}

func addReservation(ctx context.Context, t *testing.T, pool *pgxpool.Pool, hostname, reservation string) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO knowledgegraph_properties (fact_id, prop_type, prop_value)
		SELECT fact_id, 'reservation', @reservation FROM knowledgegraph_facts WHERE system_key = @hostname
	`, pgx.NamedArgs{"hostname": hostname, "reservation": reservation})
	if err != nil {
		t.Fatalf("failed to add reservation for %s: %v", hostname, err)
	}
}

func insertFact(ctx context.Context, t *testing.T, pool *pgxpool.Pool, hostname, validRange, state, reservation string) {
	t.Helper()

	const tenantUUID = "00000000-0000-0000-0000-000000000001"

	insertScopedFact(ctx, t, pool, tenantUUID, hostname, validRange, state, reservation)
}

func insertScopedFact(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tenantUUID, hostname, validRange, state, reservation string) {
	t.Helper()

	var factID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO knowledgegraph_facts (tenant_uuid, system, system_key, valid_at)
		VALUES (@tenant_uuid, 'slurm', @system_key, @valid_at::tstzrange)
		RETURNING fact_id
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"system_key":  hostname,
		"valid_at":    validRange,
	}).Scan(&factID)
	if err != nil {
		t.Fatalf("failed to insert fact for %s: %v", hostname, err)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO knowledgegraph_properties (fact_id, prop_type, prop_value)
		VALUES
			(@fact_id, 'hostname', @hostname),
			(@fact_id, 'state', @state)
	`, pgx.NamedArgs{
		"fact_id":  factID,
		"hostname": hostname,
		"state":    state,
	})
	if err != nil {
		t.Fatalf("failed to insert fact properties for %s: %v", hostname, err)
	}

	if reservation != "" {
		_, err = pool.Exec(ctx, `
			INSERT INTO knowledgegraph_properties (fact_id, prop_type, prop_value)
			VALUES (@fact_id, 'reservation', @reservation)
		`, pgx.NamedArgs{
			"fact_id":     factID,
			"reservation": reservation,
		})
		if err != nil {
			t.Fatalf("failed to insert reservation property for %s: %v", hostname, err)
		}
	}
}
