// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"fmt"
	"time"
)

func parseTaskWaitDurations(timeoutStr, pollIntervalStr string) (time.Duration, time.Duration, error) {
	timeout, err := time.ParseDuration(timeoutStr)
	if err != nil || timeout <= 0 {
		return 0, 0, fmt.Errorf("invalid timeout %q: must be a positive duration", timeoutStr)
	}
	pollInterval, err := time.ParseDuration(pollIntervalStr)
	if err != nil || pollInterval <= 0 {
		return 0, 0, fmt.Errorf("invalid poll_interval %q: must be a positive duration", pollIntervalStr)
	}
	if pollInterval > timeout {
		return 0, 0, fmt.Errorf("poll_interval %s exceeds timeout %s", pollInterval, timeout)
	}
	return timeout, pollInterval, nil
}
