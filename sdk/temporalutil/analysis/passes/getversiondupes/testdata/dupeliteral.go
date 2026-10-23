// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package dupeliteral

import "go.temporal.io/sdk/workflow"

func First(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, "duplicate-literal", workflow.DefaultVersion, 1)
}

func Second(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, "duplicate-literal", workflow.DefaultVersion, 1)
}
