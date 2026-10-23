// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package constkey

import "go.temporal.io/sdk/workflow"

const changeID = "duplicate-const"

func First(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, changeID, workflow.DefaultVersion, 1)
}

func Second(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, changeID, workflow.DefaultVersion, 1)
}
