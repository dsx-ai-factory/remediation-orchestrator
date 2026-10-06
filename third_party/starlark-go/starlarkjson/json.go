// Copyright 2020 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package starlarkjson is an alias for github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/lib/json to provide
// backwards compatibility
//
// Deprecated: use github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/lib/json instead
package starlarkjson // import "github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkjson"

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/lib/json"
)

// Module is an alias of json.Module for backwards import compatibility
var Module = json.Module
