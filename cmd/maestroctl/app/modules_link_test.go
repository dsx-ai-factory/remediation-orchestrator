// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

// A module that registers itself reaches the loader only through a list. These
// tests run this binary as the script worker, so they link the list that the
// build picks for tests. The default is the public one, which cmd/maestroctl
// links.
import _ "github.com/dsx-ai-factory/remediation-orchestrator/modules/testlink"
