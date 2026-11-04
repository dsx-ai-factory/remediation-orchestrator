// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package childworkflows

import (
	"go.temporal.io/api/enums/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type parentClosePolicyConstants struct{}

func (*parentClosePolicyConstants) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"TERMINATE":      scriptrt.MakeStarValue("Terminate the child when its parent closes.", int64(enums.PARENT_CLOSE_POLICY_TERMINATE)),
		"ABANDON":        scriptrt.MakeStarValue("Leave the child running when its parent closes.", int64(enums.PARENT_CLOSE_POLICY_ABANDON)),
		"REQUEST_CANCEL": scriptrt.MakeStarValue("Request cancellation of the child when its parent closes.", int64(enums.PARENT_CLOSE_POLICY_REQUEST_CANCEL)),
	}
}
