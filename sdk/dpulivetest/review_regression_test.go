// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"strings"
	"testing"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"github.com/jackc/pgx/v5"
)

func TestDatabaseTLSChecksEveryFallback(t *testing.T) {
	for _, tc := range []struct {
		dsn      string
		rejected bool
	}{
		{"host=127.0.0.1,db.example.test sslmode=disable", true},
		{"host=db.example.test sslmode=prefer", true},
		{"host=127.0.0.1 sslmode=disable", false},
		{"host=127.0.0.1,db.example.test sslmode=require", false},
	} {
		t.Run(tc.dsn, func(t *testing.T) {
			cfg, err := pgx.ParseConfig(tc.dsn)
			if err != nil {
				t.Fatal(err)
			}
			if got := validateDatabaseTLS(cfg) != nil; got != tc.rejected {
				t.Fatalf("rejected=%v, want %v", got, tc.rejected)
			}
		})
	}
}

func TestPendingFirmwareResponseExcludesForeignTargets(t *testing.T) {
	f, u, _, tc := newAdapterFixture(t, "firmware", "recovery")
	if _, err := f.operation(t.Context(), AdapterRequest{Operation: "prepare", Case: tc}); err != nil {
		t.Fatal(err)
	}
	u.pending = []*nicopb.DpuReprovisioningListResponse_DpuReprovisioningListItem{
		{Id: &nicopb.MachineId{Id: "foreign-dpu"}},
		{Id: &nicopb.MachineId{Id: tc.DpuIDs[0]}},
	}
	result, err := (&fixtureCore{f: f}).ListDpuWaitingForReprovisioning(t.Context(), &nicopb.DpuReprovisioningListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dpus) != 1 || result.Dpus[0].GetId().GetId() != tc.DpuIDs[0] {
		t.Fatalf("unexpected scoped response %v", result)
	}
}

func TestDisabledCleanupPreservesOperatorConfiguration(t *testing.T) {
	f, _, k, tc := newAdapterFixture(t, "restart", "disabled")
	if _, err := f.operation(t.Context(), AdapterRequest{Operation: "prepare", Case: tc}); err != nil {
		t.Fatal(err)
	}
	k.raw += "\n# operator update\n"
	changed := k.raw
	patches := k.patches
	if _, err := f.operation(t.Context(), AdapterRequest{Operation: "cleanup", Case: tc}); err == nil || !strings.Contains(err.Error(), "changed externally") {
		t.Fatalf("unexpected cleanup error %v", err)
	}
	if k.raw != changed || k.patches != patches {
		t.Fatal("cleanup overwrote operator configuration")
	}
	if f.originalConfig == "" {
		t.Fatal("cleanup discarded pending restoration journal")
	}
}

func TestInvalidTimingRejectedBeforeHistoryPolling(t *testing.T) {
	tc := fixtureCase("restart", "recovery")
	tc.StableFor = "invalid"
	if _, err := parseHistory(tc, "workflow", "run", nil); err == nil {
		t.Fatal("invalid timing accepted")
	}
	if _, err := waitHistory(t.Context(), Config{PollInterval: "invalid"}, tc, nil, "workflow", nil); err == nil {
		t.Fatal("invalid poll interval accepted")
	}
}
