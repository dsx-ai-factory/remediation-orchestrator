// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package crosspkgmain

import (
	"crosspkgdep"

	"go.temporal.io/sdk/workflow"
)

func Use(ctx workflow.Context) {
	crosspkgdep.Use(ctx)
	_ = workflow.GetVersion(ctx, "cross-package", workflow.DefaultVersion, 1)
}
