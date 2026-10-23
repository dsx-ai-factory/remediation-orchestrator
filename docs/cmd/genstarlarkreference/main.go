// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/docs/cmd/genstarlarkreference/app"

	// Links every public module that registers itself.
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
)

func main() {
	app.Run("")
}
