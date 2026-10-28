// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package featureflags

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// nonSystemFlags returns only the non-system flags from the given list. Used in
// tests that set up specific user-created flags but run against a pgxstore that
// always has maintenance_mode pre-seeded by migration 176.
func nonSystemFlags(flags []*store.FeatureFlag) []*store.FeatureFlag {
	var out []*store.FeatureFlag
	for _, f := range flags {
		if !f.IsSystem {
			out = append(out, f)
		}
	}
	return out
}

// storeProvider creates a store.Store for testing
type storeProvider func(t *testing.T) store.Store

func mockStoreProvider(_ *testing.T) store.Store {
	return mockstore.NewMockStore(mockstore.MockStoreData{})
}

func pgxStoreProvider(t *testing.T) store.Store {
	logger := slogt.New(t)
	rt := scriptrt.NewRuntime(logger)

	pg := dbtest.NewTestPostgres(t)
	t.Cleanup(func() {
		pg.Close()
	})

	pgxStore, stopStore, err := pgxstore.NewPGXStore(t.Context(), pg.ConnectionURL, rt, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stopStore)

	return pgxStore
}

// runWithBothStores runs a test function against both mockstore and pgxstore
func runWithBothStores(t *testing.T, testFunc func(t *testing.T, s store.Store)) {
	t.Run("mockstore", func(t *testing.T) {
		s := mockStoreProvider(t)
		testFunc(t, s)
	})
	t.Run("pgxstore", func(t *testing.T) {
		s := pgxStoreProvider(t)
		testFunc(t, s)
	})
}

// ============================================================================
// Original table-driven tests - now run against both stores
// ============================================================================

func TestFeatureFlagExactNameFilter(t *testing.T) {
	runWithBothStores(t, func(t *testing.T, s store.Store) {
		for _, name := range []string{"literal.flag", "literalXflag", "LITERAL.FLAG", "literal.flag-extra"} {
			if err := s.SetFeatureFlag(t.Context(), name, false); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"literal.flag", "missing"} {
			result, err := s.GetAllFeatureFlagsWithDetails(t.Context(), &store.FeatureFlagsWithDetailsArgs{
				ExactFlagNameFilter: name,
				PageSize:            1,
			})
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if name == "missing" {
				want = 0
			}
			if len(result.Flags) != want || result.Total != want {
				t.Fatalf("exact filter %q: got %d flags, total %d, want %d", name, len(result.Flags), result.Total, want)
			}
			if want == 1 && result.Flags[0].FlagName != name {
				t.Errorf("exact filter returned %q, want %q", result.Flags[0].FlagName, name)
			}
		}
	})
}

func TestFeatureFlagQuery(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name        string
		setupFlags  map[string]bool
		flagName    string
		setEnabled  bool
		setDisabled bool
		wantEnabled bool
	}{
		{
			name:        "non-existent flag returns false",
			flagName:    "test_flag",
			wantEnabled: false,
		},
		{
			name: "existing disabled flag returns false",
			setupFlags: map[string]bool{
				"test_flag": false,
			},
			flagName:    "test_flag",
			wantEnabled: false,
		},
		{
			name: "existing enabled flag returns true",
			setupFlags: map[string]bool{
				"test_flag": true,
			},
			flagName:    "test_flag",
			wantEnabled: true,
		},
		{
			name:        "set non-existent flag to true",
			flagName:    "new_flag",
			setEnabled:  true,
			wantEnabled: true,
		},
		{
			name: "update existing flag from false to true",
			setupFlags: map[string]bool{
				"test_flag": false,
			},
			flagName:    "test_flag",
			setEnabled:  true,
			wantEnabled: true,
		},
		{
			name: "update existing flag from true to false",
			setupFlags: map[string]bool{
				"test_flag": true,
			},
			flagName:    "test_flag",
			setDisabled: true,
			wantEnabled: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runWithBothStores(t, func(t *testing.T, s store.Store) {
				fa := &Module{store: s}

				// Setup initial flags if any
				for flag, enabled := range tc.setupFlags {
					err := s.SetFeatureFlag(ctx, flag, enabled)
					require.NoError(t, err)
				}

				// If test includes setting a flag value
				if tc.setEnabled {
					result, setErr := fa.setFlagInStore(ctx, setFlagInStoreArgs{
						FlagName: tc.flagName,
						Enabled:  true,
					})
					require.NoError(t, setErr)
					require.NotNil(t, result)
				}

				if tc.setDisabled {
					result, setErr := fa.setFlagInStore(ctx, setFlagInStoreArgs{
						FlagName: tc.flagName,
						Enabled:  false,
					})
					require.NoError(t, setErr)
					require.NotNil(t, result)
				}

				// Check flag value
				result, checkErr := fa.isEnabledInStore(ctx, isEnabledInStoreArgs{
					FlagName: tc.flagName,
				})
				require.NoError(t, checkErr)
				require.NotNil(t, result)
				require.Equal(t, tc.wantEnabled, result.Enabled)
			})
		})
	}
}

func TestFeatureFlagsTenantIsolation(t *testing.T) {
	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantB.String())
	ctxDefault := context.Background()

	runWithBothStores(t, func(t *testing.T, s store.Store) {
		flagA, changed, err := s.SetFeatureFlagWithUser(ctxA, "shared_flag", true, "tenant-a-user")
		if err != nil {
			t.Fatalf("set tenant A flag: %v", err)
		}
		if !changed {
			t.Fatal("set tenant A flag changed = false, want true")
		}
		if flagA == nil {
			t.Fatal("set tenant A flag returned nil")
		}
		if flagA.TenantUUID != tenantA {
			t.Fatalf("tenant A flag tenant UUID = %s, want %s", flagA.TenantUUID, tenantA)
		}
		if !flagA.FlagValue {
			t.Fatal("tenant A flag value = false, want true")
		}

		flagB, changed, err := s.SetFeatureFlagWithUser(ctxB, "shared_flag", false, "tenant-b-user")
		if err != nil {
			t.Fatalf("set tenant B flag: %v", err)
		}
		if !changed {
			t.Fatal("set tenant B flag changed = false, want true")
		}
		if flagB == nil {
			t.Fatal("set tenant B flag returned nil")
		}
		if flagB.TenantUUID != tenantB {
			t.Fatalf("tenant B flag tenant UUID = %s, want %s", flagB.TenantUUID, tenantB)
		}
		if flagB.FlagValue {
			t.Fatal("tenant B flag value = true, want false")
		}
		if flagA.ID == flagB.ID {
			t.Fatalf("tenant A and tenant B flags share ID %s", flagA.ID)
		}

		enabledA, err := s.GetFeatureFlag(ctxA, "shared_flag")
		if err != nil {
			t.Fatalf("get tenant A flag: %v", err)
		}
		if !enabledA {
			t.Fatal("tenant A flag value = false, want true")
		}

		enabledB, err := s.GetFeatureFlag(ctxB, "shared_flag")
		if err != nil {
			t.Fatalf("get tenant B flag: %v", err)
		}
		if enabledB {
			t.Fatal("tenant B flag value = true, want false")
		}

		existsDefault, err := s.FeatureFlagExists(ctxDefault, "shared_flag")
		if err != nil {
			t.Fatalf("check default tenant flag exists: %v", err)
		}
		if existsDefault {
			t.Fatal("default tenant flag exists, want false")
		}

		flagsA, err := s.GetAllFeatureFlags(ctxA)
		if err != nil {
			t.Fatalf("get all tenant A flags: %v", err)
		}
		if len(flagsA) != 1 || !flagsA["shared_flag"] {
			t.Fatalf("tenant A flags = %+v, want map[shared_flag:true]", flagsA)
		}

		flagsB, err := s.GetAllFeatureFlags(ctxB)
		if err != nil {
			t.Fatalf("get all tenant B flags: %v", err)
		}
		if got, ok := flagsB["shared_flag"]; len(flagsB) != 1 || !ok || got {
			t.Fatalf("tenant B flags = %+v, want map[shared_flag:false]", flagsB)
		}

		detailsA, err := s.GetAllFeatureFlagsWithDetails(ctxA, &store.FeatureFlagsWithDetailsArgs{})
		if err != nil {
			t.Fatalf("get tenant A flag details: %v", err)
		}
		if detailsA == nil {
			t.Fatal("tenant A flag details returned nil")
		}
		if len(detailsA.Flags) != 1 {
			t.Fatalf("tenant A flag details count = %d, want 1", len(detailsA.Flags))
		}
		if detailsA.Flags[0].TenantUUID != tenantA {
			t.Fatalf("tenant A details tenant UUID = %s, want %s", detailsA.Flags[0].TenantUUID, tenantA)
		}
		if detailsA.Flags[0].UpdatedBy != "tenant-a-user" {
			t.Fatalf("tenant A details updated by = %q, want %q", detailsA.Flags[0].UpdatedBy, "tenant-a-user")
		}

		detailsB, err := s.GetAllFeatureFlagsWithDetails(ctxB, &store.FeatureFlagsWithDetailsArgs{})
		if err != nil {
			t.Fatalf("get tenant B flag details: %v", err)
		}
		if detailsB == nil {
			t.Fatal("tenant B flag details returned nil")
		}
		if len(detailsB.Flags) != 1 {
			t.Fatalf("tenant B flag details count = %d, want 1", len(detailsB.Flags))
		}
		if detailsB.Flags[0].TenantUUID != tenantB {
			t.Fatalf("tenant B details tenant UUID = %s, want %s", detailsB.Flags[0].TenantUUID, tenantB)
		}
		if detailsB.Flags[0].UpdatedBy != "tenant-b-user" {
			t.Fatalf("tenant B details updated by = %q, want %q", detailsB.Flags[0].UpdatedBy, "tenant-b-user")
		}

		defaultFlag, changed, err := s.SetFeatureFlagWithUser(ctxDefault, "shared_flag", false, "default-user")
		if err != nil {
			t.Fatalf("set default tenant flag: %v", err)
		}
		if !changed {
			t.Fatal("set default tenant flag changed = false, want true")
		}
		if defaultFlag == nil {
			t.Fatal("set default tenant flag returned nil")
		}
		if defaultFlag.TenantUUID == tenantA {
			t.Fatalf("default tenant flag unexpectedly used tenant A UUID %s", tenantA)
		}
		if defaultFlag.TenantUUID == tenantB {
			t.Fatalf("default tenant flag unexpectedly used tenant B UUID %s", tenantB)
		}

		enabledA, err = s.GetFeatureFlag(ctxA, "shared_flag")
		if err != nil {
			t.Fatalf("get tenant A flag after default flag set: %v", err)
		}
		if !enabledA {
			t.Fatal("tenant A flag value after default flag set = false, want true")
		}

		enabledDefault, err := s.GetFeatureFlag(ctxDefault, "shared_flag")
		if err != nil {
			t.Fatalf("get default tenant flag: %v", err)
		}
		if enabledDefault {
			t.Fatal("default tenant flag value = true, want false")
		}

		err = s.DeleteFeatureFlag(ctxB, "shared_flag", "tenant-b-user")
		if err != nil {
			t.Fatalf("delete tenant B flag: %v", err)
		}

		detailsB, err = s.GetAllFeatureFlagsWithDetails(ctxB, &store.FeatureFlagsWithDetailsArgs{})
		if err != nil {
			t.Fatalf("get tenant B flag details after delete: %v", err)
		}
		if detailsB == nil {
			t.Fatal("tenant B flag details after delete returned nil")
		}
		if len(detailsB.Flags) != 0 {
			t.Fatalf("tenant B flag details after delete count = %d, want 0", len(detailsB.Flags))
		}

		enabledA, err = s.GetFeatureFlag(ctxA, "shared_flag")
		if err != nil {
			t.Fatalf("get tenant A flag after tenant B delete: %v", err)
		}
		if !enabledA {
			t.Fatal("tenant A flag value after tenant B delete = false, want true")
		}
	})
}

func TestPollUntilFlagDisabled(t *testing.T) {
	ctx := context.Background()

	testCases := []struct {
		name          string
		flagEnabled   bool
		expectError   bool
		errorContains string
	}{
		{
			name:        "flag disabled",
			flagEnabled: false,
			expectError: false,
		},
		{
			name:          "flag enabled",
			flagEnabled:   true,
			expectError:   true,
			errorContains: "Feature flag test_flag is enabled. Polling until it is disabled.",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			runWithBothStores(t, func(t *testing.T, s store.Store) {
				fa := &Module{store: s}

				// Set up initial flag state
				_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName: "test_flag",
					Enabled:  tc.flagEnabled,
				})
				require.NoError(t, err)

				// Execute the function
				result, err := fa.pollUntilFlagDisabledInStore(ctx, pollUntilFlagDisabledInStoreArgs{
					FlagName: "test_flag",
				})

				// Check if we expect an error
				if tc.expectError {
					if err == nil {
						t.Errorf("Expected error but got nil")
						return
					}

					if tc.errorContains != "" && !strings.Contains(err.Error(), tc.errorContains) {
						t.Errorf("Error message doesn't contain expected text. Got: %v, Expected to contain: %v",
							err.Error(), tc.errorContains)
					}
					return
				}

				// If we don't expect an error, but got one
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
					return
				}

				// Check the result
				if result == nil {
					t.Error("Expected non-nil result")
				}
			})
		})
	}
}

// ============================================================================
// New tests for SetFeatureFlagWithUser functionality
// ============================================================================

func TestSetFeatureFlagWithUser(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name      string
		flagName  string
		enabled   bool
		updatedBy string
		wantValue bool
		wantUser  string
	}{
		{
			name:      "set new flag enabled with user",
			flagName:  "new_flag",
			enabled:   true,
			updatedBy: "test-user",
			wantValue: true,
			wantUser:  "test-user",
		},
		{
			name:      "set new flag disabled with user",
			flagName:  "disabled_flag",
			enabled:   false,
			updatedBy: "admin-user",
			wantValue: false,
			wantUser:  "admin-user",
		},
		{
			name:      "set flag with empty user defaults to empty string",
			flagName:  "empty_user_flag",
			enabled:   true,
			updatedBy: "",
			wantValue: true,
			wantUser:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runWithBothStores(t, func(t *testing.T, s store.Store) {
				fa := &Module{store: s}

				beforeSet := time.Now()
				result, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  tc.flagName,
					Enabled:   tc.enabled,
					UpdatedBy: tc.updatedBy,
				})
				afterSet := time.Now()

				require.NoError(t, err)
				require.NotNil(t, result)
				require.NotNil(t, result.flag)

				// Verify returned flag data
				require.Equal(t, tc.flagName, result.flag.FlagName)
				require.Equal(t, tc.wantValue, result.flag.FlagValue)
				require.Equal(t, tc.wantUser, result.flag.UpdatedBy)

				// Verify UUID is generated and valid
				require.NotEqual(t, uuid.Nil, result.flag.ID, "UUID should be generated")

				// Verify UpdatedAt is within expected time range
				require.True(t, !result.flag.UpdatedAt.Before(beforeSet), "UpdatedAt should be after test start")
				require.True(t, !result.flag.UpdatedAt.After(afterSet), "UpdatedAt should be before test end")
			})
		})
	}
}

func TestSetFeatureFlagWithUserUpdate(t *testing.T) {
	ctx := context.Background()

	testCases := []struct {
		name           string
		initialEnabled bool
		initialUser    string
		updatedEnabled bool
		updatedUser    string
		wantFinalValue bool
		wantFinalUser  string
	}{
		{
			name:           "update from enabled to disabled with new user",
			initialEnabled: true,
			initialUser:    "initial-user",
			updatedEnabled: false,
			updatedUser:    "second-user",
			wantFinalValue: false,
			wantFinalUser:  "second-user",
		},
		{
			name:           "update from disabled to enabled with new user",
			initialEnabled: false,
			initialUser:    "first-user",
			updatedEnabled: true,
			updatedUser:    "admin",
			wantFinalValue: true,
			wantFinalUser:  "admin",
		},
		{
			name:           "update value only same user",
			initialEnabled: true,
			initialUser:    "same-user",
			updatedEnabled: false,
			updatedUser:    "same-user",
			wantFinalValue: false,
			wantFinalUser:  "same-user",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			runWithBothStores(t, func(t *testing.T, s store.Store) {
				fa := &Module{store: s}

				// Create initial flag
				result1, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  "update_test_flag",
					Enabled:   tc.initialEnabled,
					UpdatedBy: tc.initialUser,
				})
				initialID := result1.flag.ID
				require.NoError(t, err)
				require.NotNil(t, result1)
				require.NotNil(t, result1.flag.ID)
				require.Equal(t, tc.initialUser, result1.flag.UpdatedBy)
				require.NotEqual(t, uuid.Nil, result1.flag.ID, "Initial UUID should be generated")

				// Update the flag with different user
				result2, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  "update_test_flag",
					Enabled:   tc.updatedEnabled,
					UpdatedBy: tc.updatedUser,
				})
				require.NoError(t, err)
				require.NotNil(t, result2)

				// Verify UUID remains the same after update
				require.Equal(t, result1.flag.ID, result2.flag.ID, "UUID should remain stable across updates")

				// Verify updated values
				require.Equal(t, "update_test_flag", result2.flag.FlagName)
				require.Equal(t, tc.wantFinalValue, result2.flag.FlagValue)
				require.Equal(t, tc.wantFinalUser, result2.flag.UpdatedBy)
				require.Equal(t, initialID, result2.flag.ID, "UUID should remain stable across updates")
			})
		})
	}
}

func TestSetFeatureFlagWithUserTimestamp(t *testing.T) {
	ctx := context.Background()

	t.Run("timestamp updates on flag change", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			// Create initial flag
			result1, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
				FlagName:  "timestamp_flag",
				Enabled:   true,
				UpdatedBy: "user1",
			})
			require.NoError(t, err)
			require.NotNil(t, result1)
			firstUpdateTime := result1.flag.UpdatedAt

			// Small delay to ensure timestamp difference
			time.Sleep(10 * time.Millisecond)

			// Update the flag
			result2, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
				FlagName:  "timestamp_flag",
				Enabled:   false,
				UpdatedBy: "user2",
			})
			require.NoError(t, err)
			require.NotNil(t, result2)

			// Verify timestamp was updated
			require.True(t, result2.flag.UpdatedAt.After(firstUpdateTime),
				"expected UpdatedAt to be after first update time, got %v <= %v",
				result2.flag.UpdatedAt, firstUpdateTime)
		})
	})
}

// ============================================================================
// New tests for GetAllFeatureFlagsWithDetails functionality
// ============================================================================

func TestGetAllFeatureFlagsWithDetails(t *testing.T) {
	ctx := context.Background()

	t.Run("returns all flags with correct details", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			// Create multiple flags with different users
			flagsToCreate := []struct {
				name      string
				enabled   bool
				updatedBy string
			}{
				{"flag_a", true, "user-a"},
				{"flag_b", false, "user-b"},
				{"flag_c", true, "user-c"},
			}

			for _, f := range flagsToCreate {
				_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  f.name,
					Enabled:   f.enabled,
					UpdatedBy: f.updatedBy,
				})
				require.NoError(t, err)
			}

			// Get all flags with details
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{})
			require.NoError(t, err)
			userFlags := nonSystemFlags(result.Flags)
			require.Len(t, userFlags, len(flagsToCreate))

			// Create a map for easier lookup
			flagMap := make(map[string]*store.FeatureFlag)
			for _, f := range userFlags {
				flagMap[f.FlagName] = f
			}

			// Verify each flag
			for _, expected := range flagsToCreate {
				got, ok := flagMap[expected.name]
				require.True(t, ok, "Expected flag %s not found", expected.name)
				require.Equal(t, expected.enabled, got.FlagValue, "Flag %s value mismatch", expected.name)
				require.Equal(t, expected.updatedBy, got.UpdatedBy, "Flag %s updatedBy mismatch", expected.name)
				require.False(t, got.UpdatedAt.IsZero(), "Flag %s should have UpdatedAt set", expected.name)
			}
		})
	})

	t.Run("returns empty when no flags exist", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			// Get flags when none exist. pgxstore always has maintenance_mode
			// pre-seeded by migration 176, so filter to user-created flags only.
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{})
			require.NoError(t, err)
			require.Empty(t, nonSystemFlags(result.Flags))
		})
	})

	t.Run("reflects updates after flag changes", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			// Create a flag
			_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
				FlagName:  "update_check_flag",
				Enabled:   true,
				UpdatedBy: "original-user",
			})
			require.NoError(t, err)

			// Update the flag
			_, err = fa.setFlagInStore(ctx, setFlagInStoreArgs{
				FlagName:  "update_check_flag",
				Enabled:   false,
				UpdatedBy: "new-user",
			})
			require.NoError(t, err)

			// Get all flags and verify the update is reflected
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{})
			require.NoError(t, err)
			userFlags := nonSystemFlags(result.Flags)
			require.Len(t, userFlags, 1)

			flag := userFlags[0]
			require.Equal(t, "update_check_flag", flag.FlagName)
			require.False(t, flag.FlagValue)
			require.Equal(t, "new-user", flag.UpdatedBy)
		})
	})

	t.Run("filters by partial flag name", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			// Create flags with different names
			flagsToCreate := []struct {
				name      string
				enabled   bool
				updatedBy string
			}{
				{"feature_enable_cache", true, "user-a"},
				{"feature_enable_logging", false, "user-b"},
				{"debug_mode", true, "user-c"},
			}

			for _, f := range flagsToCreate {
				_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  f.name,
					Enabled:   f.enabled,
					UpdatedBy: f.updatedBy,
				})
				require.NoError(t, err)
			}

			// Filter by partial name "enable"
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PartialFlagNameFilter: "enable",
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 2)
			require.Equal(t, 2, result.Total)

			// Verify only matching flags are returned
			for _, f := range result.Flags {
				require.Contains(t, f.FlagName, "enable")
			}
		})
	})

	t.Run("filters by partial updated_by", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			// Create flags with different updatedBy users
			flagsToCreate := []struct {
				name      string
				enabled   bool
				updatedBy string
			}{
				{"flag_one", true, "admin-alice"},
				{"flag_two", false, "admin-bob"},
				{"flag_three", true, "developer-charlie"},
			}

			for _, f := range flagsToCreate {
				_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  f.name,
					Enabled:   f.enabled,
					UpdatedBy: f.updatedBy,
				})
				require.NoError(t, err)
			}

			// Filter by partial updatedBy "admin"
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PartialUpdatedByFilter: "admin",
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 2)
			require.Equal(t, 2, result.Total)

			// Verify only matching flags are returned
			for _, f := range result.Flags {
				require.Contains(t, f.UpdatedBy, "admin")
			}
		})
	})

	t.Run("combines multiple filters", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			// Create flags
			flagsToCreate := []struct {
				name      string
				enabled   bool
				updatedBy string
			}{
				{"cache_enabled", true, "admin-alice"},
				{"cache_disabled", false, "developer-bob"},
				{"logging_enabled", true, "admin-charlie"},
			}

			for _, f := range flagsToCreate {
				_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  f.name,
					Enabled:   f.enabled,
					UpdatedBy: f.updatedBy,
				})
				require.NoError(t, err)
			}

			// Filter by both flag name and updatedBy
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PartialFlagNameFilter:  "cache",
				PartialUpdatedByFilter: "admin",
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 1)
			require.Equal(t, 1, result.Total)
			require.Equal(t, "cache_enabled", result.Flags[0].FlagName)
			require.Equal(t, "admin-alice", result.Flags[0].UpdatedBy)
		})
	})

	t.Run("pagination works correctly", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			// Create 5 flags
			for i := 0; i < 5; i++ {
				_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  "pagination_flag_" + string(rune('a'+i)),
					Enabled:   true,
					UpdatedBy: "user",
				})
				require.NoError(t, err)
			}

			// Filter to only the flags created above so maintenance_mode (always
			// present in pgxstore from migration 176) doesn't skew Total.
			const paginationPrefix = "pagination_flag_"

			// Get first page (2 items)
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PageSize: 2, Page: 1, PartialFlagNameFilter: paginationPrefix,
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 2)
			require.Equal(t, 5, result.Total)

			// Get second page (2 items)
			result, err = s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PageSize: 2, Page: 2, PartialFlagNameFilter: paginationPrefix,
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 2)
			require.Equal(t, 5, result.Total)

			// Get third page (1 item)
			result, err = s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PageSize: 2, Page: 3, PartialFlagNameFilter: paginationPrefix,
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 1)
			require.Equal(t, 5, result.Total)
		})
	})

	t.Run("pagination with filters", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			// Create 5 flags with "test" prefix and 2 without
			for i := 0; i < 5; i++ {
				_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  "test_flag_" + string(rune('a'+i)),
					Enabled:   true,
					UpdatedBy: "user",
				})
				require.NoError(t, err)
			}
			for i := 0; i < 2; i++ {
				_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
					FlagName:  "other_flag_" + string(rune('a'+i)),
					Enabled:   true,
					UpdatedBy: "user",
				})
				require.NoError(t, err)
			}

			// Get first page of filtered results
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PartialFlagNameFilter: "test",
				PageSize:              2,
				Page:                  1,
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 2)
			require.Equal(t, 5, result.Total) // Total matching the filter

			// Verify all returned flags match the filter
			for _, f := range result.Flags {
				require.Contains(t, f.FlagName, "test")
			}
		})
	})

	t.Run("filter is case insensitive", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			fa := &Module{store: s}

			_, err := fa.setFlagInStore(ctx, setFlagInStoreArgs{
				FlagName:  "MyFeatureFlag",
				Enabled:   true,
				UpdatedBy: "AdminUser",
			})
			require.NoError(t, err)

			// Filter with lowercase should match uppercase
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PartialFlagNameFilter: "myfeature",
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 1)
			require.Equal(t, "MyFeatureFlag", result.Flags[0].FlagName)

			// Filter updatedBy with different case
			result, err = s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
				PartialUpdatedByFilter: "adminuser",
			})
			require.NoError(t, err)
			require.Len(t, result.Flags, 1)
			require.Equal(t, "AdminUser", result.Flags[0].UpdatedBy)
		})
	})
}

// ============================================================================
// Tests for system flag behavior
// ============================================================================

func TestSystemFlagCannotBeDeleted(t *testing.T) {
	ctx := context.Background()

	// Only runs against pgxstore — system flags are seeded by migration 176.
	t.Run("pgxstore", func(t *testing.T) {
		s := pgxStoreProvider(t)

		err := s.DeleteFeatureFlag(ctx, "maintenance_mode", "test_user")
		if err == nil {
			t.Fatal("expected error deleting system flag, got nil")
		}
		if err != store.ErrSystemFlagNotDeletable {
			t.Fatalf("expected ErrSystemFlagNotDeletable, got %v", err)
		}
	})

	t.Run("mockstore", func(t *testing.T) {
		s := mockStoreProvider(t)

		// Seed a system flag directly into the store.
		_, _, err := s.SetFeatureFlagWithUser(ctx, "maintenance_mode", false, "system")
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
		// Mark it as a system flag via the mock's internal data.
		ms := s.(*mockstore.MockStore)
		ms.SetIsSystem(ctx, "maintenance_mode", true)

		err = s.DeleteFeatureFlag(ctx, "maintenance_mode", "test_user")
		if err == nil {
			t.Fatal("expected error deleting system flag, got nil")
		}
		if err != store.ErrSystemFlagNotDeletable {
			t.Fatalf("expected ErrSystemFlagNotDeletable, got %v", err)
		}
	})
}

func TestSystemFlagIsReturnedInDetails(t *testing.T) {
	ctx := context.Background()

	// Only pgxstore has the real migration seeding maintenance_mode.
	t.Run("pgxstore", func(t *testing.T) {
		s := pgxStoreProvider(t)

		result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{})
		if err != nil {
			t.Fatalf("GetAllFeatureFlagsWithDetails: %v", err)
		}

		var found *store.FeatureFlag
		for _, f := range result.Flags {
			if f.FlagName == "maintenance_mode" {
				found = f
				break
			}
		}
		if found == nil {
			t.Fatal("maintenance_mode flag not found")
		}
		if !found.IsSystem {
			t.Error("maintenance_mode IsSystem = false, want true")
		}
		if found.Description == "" {
			t.Error("maintenance_mode Description is empty, want non-empty")
		}
	})
}

func TestGetAllFeatureFlagsWithDetailsFiltersSystemFlagsBeforePagination(t *testing.T) {
	ctx := context.Background()

	runWithBothStores(t, func(t *testing.T, s store.Store) {
		for i := 0; i < 30; i++ {
			if err := s.SetFeatureFlag(ctx, "aaa_user_flag_"+strconv.Itoa(i), true); err != nil {
				t.Fatalf("set user feature flag: %v", err)
			}
		}

		if ms, ok := s.(*mockstore.MockStore); ok {
			if err := ms.SetFeatureFlag(ctx, "maintenance_mode", false); err != nil {
				t.Fatalf("set mock system feature flag: %v", err)
			}
			ms.SetIsSystem(ctx, "maintenance_mode", true)
		}

		isSystem := true
		result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{
			PageSize: 25,
			Page:     1,
			IsSystem: &isSystem,
		})
		if err != nil {
			t.Fatalf("GetAllFeatureFlagsWithDetails: %v", err)
		}
		if result.Total == 0 || len(result.Flags) == 0 {
			t.Fatal("system feature flags are empty")
		}
		for _, flag := range result.Flags {
			if !flag.IsSystem {
				t.Errorf("returned non-system feature flag %q", flag.FlagName)
			}
		}
	})
}

// ============================================================================
// Tests for DeleteFeatureFlag functionality
// ============================================================================

func TestDeleteFeatureFlag(t *testing.T) {
	ctx := context.Background()

	t.Run("successfully delete existing flag", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			// Create a flag (enabled)
			err := s.SetFeatureFlag(ctx, "flag_to_delete", true)
			require.NoError(t, err)

			// Verify flag exists
			enabled, err := s.GetFeatureFlag(ctx, "flag_to_delete")
			require.NoError(t, err)
			require.True(t, enabled)

			// Disable the flag before deleting (required by CHECK constraint)
			err = s.SetFeatureFlag(ctx, "flag_to_delete", false)
			require.NoError(t, err)

			// Delete the flag
			err = s.DeleteFeatureFlag(ctx, "flag_to_delete", "test_user")
			require.NoError(t, err)

			// Verify no user-created flags exist (pgxstore always has maintenance_mode)
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{})
			require.NoError(t, err)
			require.Empty(t, nonSystemFlags(result.Flags))
		})
	})

	t.Run("cannot delete enabled flag (check constraint)", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			// Create an enabled flag
			err := s.SetFeatureFlag(ctx, "enabled_flag", true)
			require.NoError(t, err)

			// Verify flag is enabled
			enabled, err := s.GetFeatureFlag(ctx, "enabled_flag")
			require.NoError(t, err)
			require.True(t, enabled)

			// Try to delete the enabled flag - should fail due to CHECK constraint
			err = s.DeleteFeatureFlag(ctx, "enabled_flag", "test_user")
			require.Error(t, err, "should not be able to delete an enabled flag")
			require.Contains(t, err.Error(), "boolean_feature_flags_deleted_only_when_disabled")

			// Verify flag still exists and is still enabled
			enabled, err = s.GetFeatureFlag(ctx, "enabled_flag")
			require.NoError(t, err)
			require.True(t, enabled, "flag should still exist and be enabled after failed delete")
		})
	})

	t.Run("deleting non-existent flag is idempotent (no error)", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			// Try to delete a flag that doesn't exist - should succeed (idempotent)
			err := s.DeleteFeatureFlag(ctx, "non_existent_flag", "test_user")
			require.NoError(t, err, "deleting non-existent flag should not return error")
		})
	})

	t.Run("delete one flag doesn't affect others", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			// Create multiple flags
			err := s.SetFeatureFlag(ctx, "flag_keep_1", true)
			require.NoError(t, err)
			err = s.SetFeatureFlag(ctx, "flag_to_delete", false)
			require.NoError(t, err)
			err = s.SetFeatureFlag(ctx, "flag_keep_2", true)
			require.NoError(t, err)

			// Delete one flag
			err = s.DeleteFeatureFlag(ctx, "flag_to_delete", "test_user")
			require.NoError(t, err)

			// Verify other flags still exist
			enabled1, err := s.GetFeatureFlag(ctx, "flag_keep_1")
			require.NoError(t, err)
			require.True(t, enabled1)

			enabled2, err := s.GetFeatureFlag(ctx, "flag_keep_2")
			require.NoError(t, err)
			require.True(t, enabled2)

			// Verify deleted flag returns false
			deletedFlag, err := s.GetFeatureFlag(ctx, "flag_to_delete")
			require.NoError(t, err)
			require.False(t, deletedFlag)
		})
	})

	t.Run("can recreate flag after deletion", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			// Create a flag
			flag1, _, err := s.SetFeatureFlagWithUser(ctx, "recreate_flag", true, "user1")
			require.NoError(t, err)
			require.NotNil(t, flag1)
			originalTime := flag1.UpdatedAt

			// Small delay to ensure timestamp difference
			time.Sleep(10 * time.Millisecond)

			// Disable the flag before deleting (required by CHECK constraint)
			_, _, err = s.SetFeatureFlagWithUser(ctx, "recreate_flag", false, "user1")
			require.NoError(t, err)

			// Delete the flag
			err = s.DeleteFeatureFlag(ctx, "recreate_flag", "test_user")
			require.NoError(t, err)

			// Small delay to ensure timestamp difference
			time.Sleep(10 * time.Millisecond)

			// Recreate the flag with different values
			flag2, _, err := s.SetFeatureFlagWithUser(ctx, "recreate_flag", false, "user2")
			require.NoError(t, err)
			require.NotNil(t, flag2)

			// Verify new flag has different values
			require.Equal(t, "recreate_flag", flag2.FlagName)
			require.False(t, flag2.FlagValue)
			require.Equal(t, "user2", flag2.UpdatedBy)
			require.True(t, flag2.UpdatedAt.After(originalTime), "recreated flag should have newer timestamp")
		})
	})

	t.Run("delete all flags leaves empty list", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			// Create multiple flags
			flags := []string{"flag_a", "flag_b", "flag_c"}
			for _, name := range flags {
				err := s.SetFeatureFlag(ctx, name, true)
				require.NoError(t, err)
			}

			// Verify all exist (pgxstore also has maintenance_mode, so filter to user flags)
			result, err := s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{})
			require.NoError(t, err)
			require.Len(t, nonSystemFlags(result.Flags), len(flags))

			// Disable and delete all flags
			for _, name := range flags {
				require.NoError(t, s.SetFeatureFlag(ctx, name, false))
				require.NoError(t, s.DeleteFeatureFlag(ctx, name, "test_user"))
			}

			// Verify no user-created flags remain
			result, err = s.GetAllFeatureFlagsWithDetails(ctx, &store.FeatureFlagsWithDetailsArgs{})
			require.NoError(t, err)
			require.Empty(t, nonSystemFlags(result.Flags))
		})
	})

	t.Run("deleting same flag twice is idempotent (no error)", func(t *testing.T) {
		runWithBothStores(t, func(t *testing.T, s store.Store) {
			// Create a flag
			err := s.SetFeatureFlag(ctx, "double_delete_flag", true)
			require.NoError(t, err)

			// Disable the flag before deleting (required by CHECK constraint)
			err = s.SetFeatureFlag(ctx, "double_delete_flag", false)
			require.NoError(t, err)

			// Delete it once
			err = s.DeleteFeatureFlag(ctx, "double_delete_flag", "test_user")
			require.NoError(t, err)

			// Delete it again - should succeed (idempotent)
			err = s.DeleteFeatureFlag(ctx, "double_delete_flag", "test_user")
			require.NoError(t, err, "deleting same flag twice should not return error")
		})
	})
}

func TestSetFlagOutsideWorkflow_ForceSignal(t *testing.T) {
	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	module := newTestModule(t, s)
	module.config.UseAmbientFeatureFlags = true

	ctx := context.Background()
	if _, _, err := s.SetFeatureFlagWithUser(ctx, "noop_flag", true, "seed"); err != nil {
		t.Fatalf("seed flag: %v", err)
	}

	startBatchCalls := 0
	tc := &mockTemporalClient{
		StartBatchOperationFunc: func(_ context.Context, _ *workflowservice.StartBatchOperationRequest) (*workflowservice.StartBatchOperationResponse, error) {
			startBatchCalls++
			return &workflowservice.StartBatchOperationResponse{}, nil
		},
	}
	ctx = temporalutil.WithClient(ctx, tc)

	// Without forceSignal, a store no-op must not start an ambient batch signal.
	flag, err := module.SetFlagOutsideWorkflow(ctx, "noop_flag", true, "retry-user", "", false)
	if err != nil {
		t.Fatalf("SetFlagOutsideWorkflow no-op without forceSignal: %v", err)
	}
	if flag == nil {
		t.Fatal("expected non-nil flag")
	}
	if flag.UpdatedBy != "seed" {
		t.Fatalf("UpdatedBy = %q, want seed (store no-op)", flag.UpdatedBy)
	}
	if startBatchCalls != 0 {
		t.Fatalf("StartBatchOperation calls = %d, want 0 without forceSignal", startBatchCalls)
	}

	// With forceSignal, the same no-op must still start the ambient batch signal.
	_, err = module.SetFlagOutsideWorkflow(ctx, "noop_flag", true, "retry-user", "", true)
	if err != nil {
		t.Fatalf("SetFlagOutsideWorkflow no-op with forceSignal: %v", err)
	}
	if startBatchCalls != 1 {
		t.Fatalf("StartBatchOperation calls = %d, want 1 with forceSignal", startBatchCalls)
	}
}
