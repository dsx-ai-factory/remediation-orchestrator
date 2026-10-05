// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package schema

import (
	"strings"
	"testing"
)

func TestMigrate_Duplicate_Sequence(t *testing.T) {
	entries, err := migrationFiles.ReadDir(".")
	if err != nil {
		t.Fatal(err.Error())
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") {
			// Safety check
			continue
		}
		before, _, ok := strings.Cut(name, "_")
		if !ok {
			t.Fatalf("SQL migration file '%s' missing sequence prefix", name)
		}
		if seen[before] {
			t.Fatalf("SQL migration file '%s' must use a unique sequence prefix", name)
		}
		seen[before] = true
	}
}
