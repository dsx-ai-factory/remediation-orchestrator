// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package testlink links the module list that tests build. A test that builds
// modules through the loader imports it in place of a list. //modules/testlink
// is a build setting, and this library, which links the public list, is its
// default.
package testlink

import _ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
