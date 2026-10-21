// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/docs/cmd/genstarlarkreference/app"

	// Links every public module that registers itself.
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
)

func main() {
	app.Run("")
}
