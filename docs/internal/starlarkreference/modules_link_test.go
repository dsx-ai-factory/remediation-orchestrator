// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package starlarkreference

// A module that registers itself reaches the loader only through a list, so
// these tests link the list that the build picks for tests. The default is the
// public one.
import _ "github.com/dsx-ai-factory/remediation-orchestrator/modules/testlink"
