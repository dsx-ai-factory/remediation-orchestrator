// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package onboarding

import (
	"log"
	"os"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"

	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry/scriptnoderegistrypopulator"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry/syncnoderegistry"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/teleport"
)

func TestMain(m *testing.M) {
	code := m.Run()
	if err := dbtest.CleanupTestProcess(); err != nil {
		log.Printf("dbtest cleanup failed: %v", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
