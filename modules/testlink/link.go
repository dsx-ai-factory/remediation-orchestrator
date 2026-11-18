// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package testlink links the module list that tests build. A test that builds
// modules through the loader imports it in place of a list. This library links
// the public list, and a build can point //modules/testlink at a library that
// links more modules.
package testlink

import _ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
