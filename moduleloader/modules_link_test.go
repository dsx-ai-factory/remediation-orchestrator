// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

// A module that registers itself reaches the loader only through a list, so
// the loader's tests link the public one, as cmd/maestro does.
import _ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
