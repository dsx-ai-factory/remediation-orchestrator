// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package version

import "fmt"

var (
	// All vars filled by ldflags

	// CommitTimestamp is the timestamp of the git commit used to build program.
	CommitTimestamp = "unknown"

	// Date is the date the binary was built.
	Date = "unknown"

	// Module is the name of this project
	Module = "github.com/dsx-ai-factory/remediation-orchestrator"

	// Revision is the git revision used to build program.
	Revision = "0000000000000000000000000000000000000000"

	// Version holds the complete version number.
	Version = "0.0.0-alpha.0+unknown"
)

func String() string {
	return fmt.Sprintf("%s %s %s %s", Module, Date, Revision, Version)
}
