// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package dynamic

import "go.temporal.io/sdk/workflow"

func Use(ctx workflow.Context, changeID string) {
	_ = workflow.GetVersion(ctx, changeID, workflow.DefaultVersion, 1)
	_ = workflow.GetVersion(ctx, changeID, workflow.DefaultVersion, 1)
}
