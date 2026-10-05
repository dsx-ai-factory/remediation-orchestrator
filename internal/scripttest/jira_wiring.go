// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

// jiraSimulators starts a Jira simulator for each connection test.jira
// accepts and returns the module config that points at it. This file is on the
// projection's prune list: the public build has no Jira simulator, and the map
// comes out empty there.
var jiraSimulators = map[string]func(logf func(string, ...any)) (module, config string, stop func(), err error){}
