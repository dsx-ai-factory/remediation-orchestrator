// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package crosspkgdep

import "go.temporal.io/sdk/workflow"

const changeID = "cross-package"

func Use(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, changeID, workflow.DefaultVersion, 1)
}
