// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
)

// Groups currently share LaunchArgs, so multiple groups, sequential phases or
// sieve passes would reuse the same contract and invocation IDs. Before relaxing
// this guard, the child-launch path must supply group-specific targets and
// distinct message/invocation IDs for each new framework execution, and preserve
// result linkage to the original request; removing the check alone is unsafe.
func validateDispatchSingleGroupOptions(options ScreenTestOptions) error {
	if _, dispatch := options.LaunchArgs[sharedresultstore.DispatchContractLaunchArg]; !dispatch {
		return nil
	}
	if len(options.FixedPhaseConfigs) != 1 || options.FixedPhaseConfigs[0].PhaseType != fixedPhaseTypeSingle {
		return fmt.Errorf("dispatch_contract requires exactly one fixed phase with single grouping")
	}
	if options.SieveConfig != nil && options.SieveConfig.SieveEnabled {
		return fmt.Errorf("dispatch_contract does not support sieve regrouping")
	}
	return nil
}
