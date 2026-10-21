// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package allowlisted

import "go.temporal.io/sdk/workflow"

func First(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, "ssh_use_teleport_ff", workflow.DefaultVersion, 2)
}

func Second(ctx workflow.Context) {
	_ = workflow.GetVersion(ctx, "ssh_use_teleport_ff", workflow.DefaultVersion, 2)
}
