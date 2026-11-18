// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

// A module that registers itself reaches the loader only through a list. The
// bundle runtime tests build tenant runtimes, so they link the list that the
// build picks for tests. The default is the public one, which cmd/maestro links.
import _ "github.com/dsx-ai-factory/remediation-orchestrator/modules/testlink"
