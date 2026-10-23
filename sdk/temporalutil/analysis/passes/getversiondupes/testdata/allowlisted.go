// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package allowlisted

import "go.temporal.io/sdk/workflow"

func First(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, "ssh_use_teleport_ff", workflow.DefaultVersion, 2)
}

func Second(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, "ssh_use_teleport_ff", workflow.DefaultVersion, 2)
}
