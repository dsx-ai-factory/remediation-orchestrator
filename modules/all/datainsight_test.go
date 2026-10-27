// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package all_test

import (
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
)

func TestDatainsightAvailableThroughPublicModules(t *testing.T) {
	_, features, err := moduleloader.ConstructDocsRuntimeFromTOML(slogt.New(t), "[modules.datainsight]")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := features["datainsight"]; !ok {
		t.Fatal("datainsight missing from public module loader")
	}
}
