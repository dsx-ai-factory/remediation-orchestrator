// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

// A module that registers itself reaches the loader only through a list. These
// tests run this binary as the script worker, so they link the public one, as
// cmd/maestroctl does.
import _ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
